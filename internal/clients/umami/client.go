// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package umami is a small client for the parts of the Umami 3.x HTTP API that
// the provider manages: teams, websites, users and team memberships.
package umami

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/devantler-tech/provider-umami/internal/version"
)

// DefaultTimeout bounds every HTTP request the client makes, including the
// time spent reading the response body.
const DefaultTimeout = 30 * time.Second

// maxResponseBytes bounds how much of a response body the client reads. A
// longer response is an error rather than silently cut short.
const maxResponseBytes = 4 << 20

// maxErrorDetailBytes bounds the validation details an error message carries.
const maxErrorDetailBytes = 500

// ErrNotFound reports that the requested Umami object does not exist.
var ErrNotFound = errors.New("not found in Umami")

// errRedirect refuses every redirect, with or without a Location. Following
// one would resend the login body, password included, to wherever Umami or a
// proxy points, and would turn the redirect's empty body into "not found".
var errRedirect = errors.New("umami answered with a redirect, which the provider never follows; set the credentials url to the address Umami serves directly")

func refuseRedirect(*http.Request, []*http.Request) error {
	return errRedirect
}

// ErrInvalidID reports an id that is not a UUID. Umami stores every id as a
// UUID and answers a malformed one with a server error, so the client refuses
// to send it.
var ErrInvalidID = errors.New("not a Umami id (UUID)")

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// IsUUID reports whether s has the form of a UUID, the form of every Umami id.
func IsUUID(s string) bool {
	return uuidPattern.MatchString(s)
}

// IsNotFound reports whether err means that the Umami object does not exist.
func IsNotFound(err error) bool {
	return errors.Is(err, ErrNotFound)
}

// An APIError is a response with an HTTP error status from Umami.
type APIError struct {
	StatusCode int
	Message    string
	// missing is whether Umami itself answered that the object does not exist.
	missing bool
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("umami API answered HTTP %d", e.StatusCode)
	}
	return fmt.Sprintf("umami API answered HTTP %d: %s", e.StatusCode, e.Message)
}

// Is lets errors.Is(err, ErrNotFound) match a 404 answer that Umami
// wrote. A 404 of a proxy in front of Umami says nothing about the object.
func (e *APIError) Is(target error) bool {
	return target == ErrNotFound && e.missing
}

// Credentials are the contents of the ProviderConfig credentials: the base URL
// of the Umami instance and the login the provider acts as. The login must be
// an Umami admin without two-factor authentication.
type Credentials struct {
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"`
}

// ParseCredentials parses and validates credentials in their JSON form,
// {"url": "...", "username": "...", "password": "..."}. Unknown keys are
// rejected so that a misspelt key fails loudly. The error never holds the
// username or password.
func ParseCredentials(data []byte) (Credentials, error) {
	var c Credentials
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		// The decoder's message can quote the input, so it is not wrapped.
		return Credentials{}, errors.New("credentials must be a JSON object with the keys url, username and password")
	}
	if _, err := parseURL(c.URL); err != nil {
		return Credentials{}, err
	}
	if c.Username == "" || c.Password == "" {
		return Credentials{}, errors.New("credentials username and password must not be empty")
	}
	return c, nil
}

// parseURL accepts an https URL, and a plain http one only for a host inside
// the cluster: a Service name, which is a single label or ends in .svc or
// .svc.cluster.local. Anywhere else the password and the login token would
// cross networks unencrypted.
func parseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("credentials url must be an absolute https URL, or http for a Service inside the cluster")
	}
	if u.Scheme == "http" && !clusterLocal(u.Hostname()) {
		return nil, fmt.Errorf("credentials url must use https: plain http is allowed only for a Service inside the cluster (a single-label host, or one ending in .svc or .svc.cluster.local), and %q is not one", u.Hostname())
	}
	return u, nil
}

// clusterLocal reports whether host is the name of a Service inside the
// cluster. An IP address never is: it can name any host.
func clusterLocal(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" || net.ParseIP(host) != nil {
		return false
	}
	return !strings.Contains(host, ".") || strings.HasSuffix(host, ".svc") || strings.HasSuffix(host, ".svc.cluster.local")
}

// A TokenCache keeps one login token per set of credentials, so that the
// provider does not log in to Umami on every reconcile. It is safe for
// concurrent use.
type TokenCache struct {
	mu     sync.Mutex
	tokens map[string]string
}

// NewTokenCache returns an empty TokenCache.
func NewTokenCache() *TokenCache {
	return &TokenCache{tokens: map[string]string{}}
}

func (t *TokenCache) get(key string) string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.tokens[key]
}

func (t *TokenCache) set(key, token string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.tokens[key] = token
}

// drop forgets token for key, unless another request has already replaced it.
func (t *TokenCache) drop(key, token string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.tokens[key] == token {
		delete(t.tokens, key)
	}
}

var defaultTokenCache = NewTokenCache()

// A Client talks to one Umami instance as one login.
type Client struct {
	base     *url.URL
	creds    Credentials
	http     *http.Client
	tokens   *TokenCache
	tokenKey string
}

// An Option configures a Client.
type Option func(*Client)

// WithHTTPClient replaces the HTTP client, for example to change the timeout.
// The client still refuses every redirect, whatever h's CheckRedirect says.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) { c.http = h }
}

// WithTokenCache replaces the process-wide token cache.
func WithTokenCache(t *TokenCache) Option {
	return func(c *Client) { c.tokens = t }
}

// New returns a Client for the supplied credentials. It does not contact
// Umami; the first request logs in.
func New(creds Credentials, opts ...Option) (*Client, error) {
	base, err := parseURL(creds.URL)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(creds.URL + "\x00" + creds.Username + "\x00" + creds.Password))
	c := &Client{
		base:     base,
		creds:    creds,
		http:     &http.Client{Timeout: DefaultTimeout},
		tokens:   defaultTokenCache,
		tokenKey: hex.EncodeToString(sum[:]),
	}
	for _, o := range opts {
		o(c)
	}
	h := *c.http
	h.CheckRedirect = refuseRedirect
	c.http = &h
	return c, nil
}

func (c *Client) endpoint(query url.Values, segments ...string) string {
	u := c.base.JoinPath("api")
	for _, s := range segments {
		u = u.JoinPath(url.PathEscape(s))
	}
	if len(query) > 0 {
		u.RawQuery = query.Encode()
	}
	return u.String()
}

type loginResponse struct {
	Token             string `json:"token"`
	RequiresTwoFactor bool   `json:"requiresTwoFactor"`
	User              struct {
		IsAdmin bool `json:"isAdmin"`
	} `json:"user"`
}

func (c *Client) login(ctx context.Context) (string, error) {
	body, err := json.Marshal(map[string]string{"username": c.creds.Username, "password": c.creds.Password})
	if err != nil {
		return "", err
	}
	status, data, err := c.send(ctx, http.MethodPost, c.endpoint(nil, "auth", "login"), body, "")
	if err != nil {
		return "", fmt.Errorf("cannot log in to Umami: %w", err)
	}
	if status == http.StatusUnauthorized {
		return "", errors.New("cannot log in to Umami: the username or password in the provider credentials was rejected")
	}
	// The status is reported, never wrapped: a 404 here means the URL does
	// not reach Umami's login, not that a managed object is missing.
	if status >= http.StatusBadRequest {
		return "", errors.New("cannot log in to Umami: " + apiError(status, data).Error())
	}
	var r loginResponse
	if err := json.Unmarshal(data, &r); err != nil {
		return "", fmt.Errorf("cannot log in to Umami: cannot decode the response: %w", err)
	}
	if r.RequiresTwoFactor {
		return "", errors.New("cannot log in to Umami: the provider login has two-factor authentication enabled, which the provider does not support")
	}
	if r.Token == "" {
		return "", errors.New("cannot log in to Umami: the response held no token")
	}
	// Umami answers a non-admin's requests for other users' objects with 401,
	// which would otherwise look like an expired token on every request.
	if !r.User.IsAdmin {
		return "", errors.New("cannot log in to Umami: the provider login is not an Umami admin; the provider needs an admin login")
	}
	c.tokens.set(c.tokenKey, r.Token)
	return r.Token, nil
}

func (c *Client) token(ctx context.Context) (string, error) {
	if t := c.tokens.get(c.tokenKey); t != "" {
		return t, nil
	}
	return c.login(ctx)
}

// send makes one HTTP request and returns the status and body.
func (c *Client) send(ctx context.Context, method, target string, body []byte, token string) (int, []byte, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "provider-umami/"+version.Version)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close() //nolint:errcheck // Nothing useful to do with a close error after a full read.
	// A redirect without a Location reaches here instead of CheckRedirect.
	if resp.StatusCode >= http.StatusMultipleChoices && resp.StatusCode < http.StatusBadRequest {
		return 0, nil, errRedirect
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return 0, nil, fmt.Errorf("cannot read the response: %w", err)
	}
	if len(data) > maxResponseBytes {
		return 0, nil, fmt.Errorf("the Umami response is larger than %d bytes", maxResponseBytes)
	}
	return resp.StatusCode, data, nil
}

// do makes an authenticated request. A 401 answer discards the cached token
// and repeats the request once with a fresh login: Umami refuses before it
// acts, so the repeat cannot apply a change twice. It returns the response
// body of a successful request.
func (c *Client) do(ctx context.Context, method, target string, in any) ([]byte, error) {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return nil, err
		}
	}
	token, err := c.token(ctx)
	if err != nil {
		return nil, err
	}
	status, data, err := c.send(ctx, method, target, body, token)
	if err != nil {
		return nil, err
	}
	if status == http.StatusUnauthorized {
		c.tokens.drop(c.tokenKey, token)
		if token, err = c.login(ctx); err != nil {
			return nil, err
		}
		if status, data, err = c.send(ctx, method, target, body, token); err != nil {
			return nil, err
		}
	}
	if status >= http.StatusBadRequest {
		return nil, apiError(status, data)
	}
	return data, nil
}

// decode decodes a successful response. Umami answers a lookup of a missing
// website, user or membership with HTTP 200 and the body null, which decode
// reports as ErrNotFound. Umami never answers with an empty body, so one is
// an error rather than proof that the object is gone.
func decode(data []byte, out any) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return errors.New("umami answered with an empty body where it always sends JSON; check that the credentials url points at Umami itself")
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return ErrNotFound
	}
	if err := json.Unmarshal(trimmed, out); err != nil {
		return fmt.Errorf("cannot decode the Umami response: %w", err)
	}
	return nil
}

// A validationTree is how Umami explains a rejected request body or query
// (zod's treeifyError): messages for the whole request and per field. The
// messages name what was expected and never echo the submitted values.
type validationTree struct {
	Errors     []string                  `json:"errors"`
	Properties map[string]validationTree `json:"properties"`
}

// details appends one "field: message" line per message in the tree.
func (t validationTree) details(path string, out []string) []string {
	for _, e := range t.Errors {
		if path == "" {
			out = append(out, e)
		} else {
			out = append(out, path+": "+e)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(t.Properties)) {
		p := k
		if path != "" {
			p = path + "." + k
		}
		out = t.Properties[k].details(p, out)
	}
	return out
}

type errorBody struct {
	Error struct {
		Message string `json:"message"`
		// Umami sends text; a gateway may send a number.
		Code       any                       `json:"code"`
		Errors     []string                  `json:"errors"`
		Properties map[string]validationTree `json:"properties"`
	} `json:"error"`
}

func apiError(status int, data []byte) *APIError {
	var b errorBody
	msg, missing := "", false
	if err := json.Unmarshal(data, &b); err == nil {
		// The code tells Umami's 404 from that of a gateway that sends JSON too.
		missing = status == http.StatusNotFound && b.Error.Code == "not-found"
		msg = b.Error.Message
		tree := validationTree{Errors: b.Error.Errors, Properties: b.Error.Properties}
		if d := tree.details("", nil); len(d) > 0 {
			msg = fmt.Sprintf("%s (%s)", msg, truncate(strings.Join(d, "; "), maxErrorDetailBytes))
		}
	}
	if msg == "" {
		msg = truncate(strings.TrimSpace(string(data)), 200)
	}
	return &APIError{StatusCode: status, Message: msg, missing: missing}
}

// truncate cuts s to at most n bytes without splitting a character.
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "")
}

func requireIDs(ids ...string) error {
	for _, id := range ids {
		if !IsUUID(id) {
			return fmt.Errorf("%q is %w", id, ErrInvalidID)
		}
	}
	return nil
}

// setID adds the id a create request asks Umami to use to body. An empty id
// leaves body alone, so Umami picks one; any other id must be a UUID.
func setID(body map[string]any, id string) error {
	if id == "" {
		return nil
	}
	if err := requireIDs(id); err != nil {
		return err
	}
	body["id"] = id
	return nil
}
