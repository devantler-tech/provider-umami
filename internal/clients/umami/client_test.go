// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package umami

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/devantler-tech/provider-umami/internal/clients/umami/umamitest"
)

func newTestClient(t *testing.T, s *umamitest.Server) *Client {
	t.Helper()
	c, err := New(Credentials{URL: s.URL, Username: umamitest.AdminUsername, Password: umamitest.AdminPassword}, WithTokenCache(NewTokenCache()))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func newHTTPTestClient(t *testing.T, password string, handler http.HandlerFunc, opts ...Option) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	creds := Credentials{URL: umamitest.LocalURL(srv.URL), Username: "a", Password: password}
	c, err := New(creds, append(opts, WithTokenCache(NewTokenCache()))...)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return c
}

func serveFixtureLogin(w http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path != loginPath {
		return false
	}
	_, _ = w.Write([]byte(adminLogin))
	return true
}

const fixtureWebsiteID = "00000000-0000-4000-8000-000000000001"

func fixtureRequestPaths() map[string]string {
	return map[string]string{"Login": loginPath, "Resource": "/api/websites/" + fixtureWebsiteID}
}

// TestParseCredentialsNeverQuotesTheInput: the JSON decoder's own message
// would repeat part of the password after a bad escape.
func TestParseCredentialsNeverQuotesTheInput(t *testing.T) {
	_, err := ParseCredentials([]byte(`{"url":"https://umami.example.com","username":"admin","password":"\uSECRET"}`))
	if want := "credentials must be a JSON object with the keys url, username and password"; err == nil || err.Error() != want {
		t.Fatalf("ParseCredentials error = %v, want exactly %q", err, want)
	}
}

func TestParseCredentials(t *testing.T) {
	cases := map[string]struct {
		in      string
		want    Credentials
		wantErr string
	}{
		"Valid": {
			in:   `{"url":"https://umami.example.com","username":"admin","password":"placeholder"}`,
			want: Credentials{URL: "https://umami.example.com", Username: "admin", Password: "placeholder"},
		},
		"UnknownKey": {
			in:      `{"url":"https://umami.example.com","user":"admin","password":"placeholder"}`,
			wantErr: "keys url, username and password",
		},
		"NotJSON": {
			in:      `url=https://umami.example.com`,
			wantErr: "JSON object",
		},
		"RelativeURL": {
			in:      `{"url":"umami.example.com","username":"admin","password":"placeholder"}`,
			wantErr: "absolute https URL",
		},
		"WrongScheme": {
			in:      `{"url":"ftp://umami.example.com","username":"admin","password":"placeholder"}`,
			wantErr: "absolute https URL",
		},
		"PlainHTTPOutsideTheCluster": {
			in:      `{"url":"http://umami.example.com","username":"admin","password":"placeholder"}`,
			wantErr: "must use https",
		},
		"PlainHTTPToAnIPAddress": {
			in:      `{"url":"http://10.96.0.10:3000","username":"admin","password":"placeholder"}`,
			wantErr: "must use https",
		},
		"PlainHTTPToAService": {
			in:   `{"url":"http://umami.analytics.svc.cluster.local:3000","username":"admin","password":"placeholder"}`,
			want: Credentials{URL: "http://umami.analytics.svc.cluster.local:3000", Username: "admin", Password: "placeholder"},
		},
		"EmptyPassword": {
			in:      `{"url":"https://umami.example.com","username":"admin","password":""}`,
			wantErr: "must not be empty",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := ParseCredentials([]byte(tc.in))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ParseCredentials error = %v, want one containing %q", err, tc.wantErr)
				}
				if strings.Contains(err.Error(), "placeholder") {
					t.Fatalf("ParseCredentials error %q leaks the password", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseCredentials: %v", err)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("ParseCredentials (-want +got):\n%s", diff)
			}
		})
	}
}

// TestPlainHTTPOnlyInsideTheCluster proves that the client sends the
// password and token unencrypted only to a Service inside the cluster, also
// when Credentials are built directly rather than parsed.
func TestPlainHTTPOnlyInsideTheCluster(t *testing.T) {
	cases := map[string]bool{
		"https://umami.example.com":                     true,
		"https://10.96.0.10":                            true,
		"http://umami:3000":                             true,
		"http://umami.analytics.svc":                    true,
		"http://umami.analytics.svc.cluster.local:3000": true,
		"http://UMAMI.Analytics.SVC.cluster.local.":     true,
		"http://umami.example.com":                      false,
		"http://umami.analytics":                        false,
		"http://umami.analytics.svc.example.com":        false,
		"http://127.0.0.1:3000":                         false,
		"http://10.96.0.10":                             false,
		"http://[::1]:3000":                             false,
	}
	for raw, allowed := range cases {
		t.Run(raw, func(t *testing.T) {
			_, err := New(Credentials{URL: raw, Username: "a", Password: "b"})
			if allowed && err != nil {
				t.Errorf("New(%s): %v, want it accepted", raw, err)
			}
			if !allowed && (err == nil || !strings.Contains(err.Error(), "must use https")) {
				t.Errorf("New(%s) error = %v, want https required", raw, err)
			}
		})
	}
}

// TestHTTPS proves the client works against an https Umami.
func TestHTTPS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if serveFixtureLogin(w, r) {
			return
		}
		_, _ = w.Write([]byte("null"))
	}))
	t.Cleanup(srv.Close)
	c, err := New(Credentials{URL: srv.URL, Username: "a", Password: "b"}, WithTokenCache(NewTokenCache()), WithHTTPClient(srv.Client()))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c.GetWebsite(context.Background(), fixtureWebsiteID); !IsNotFound(err) {
		t.Errorf("GetWebsite over https: error = %v, want not found", err)
	}
}

func TestNewDefaultTimeout(t *testing.T) {
	c, err := New(Credentials{URL: "https://umami.example.com", Username: "a", Password: "b"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if c.http.Timeout != DefaultTimeout {
		t.Errorf("default HTTP timeout = %v, want %v", c.http.Timeout, DefaultTimeout)
	}
}

// adminLogin is a login response for an admin.
const adminLogin = `{"token":"raw-token","user":{"isAdmin":true}}`

const (
	loginPath    = "/api/auth/login"
	roleViewOnly = "view-only"
	userPassword = "initial-placeholder"
)

// hangTransport answers every request at once with an admin login, except
// requests for one path, which it holds until the request is cancelled. It
// never touches the network, so no request can miss the client's deadline
// before it starts.
type hangTransport struct {
	path    string
	reached *atomic.Bool
}

func (h hangTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Path != h.path {
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(adminLogin)), Request: r}, nil
	}
	h.reached.Store(true)
	<-r.Context().Done()
	return nil, r.Context().Err()
}

func TestTimeout(t *testing.T) {
	const teamID = "00000000-0000-4000-8000-000000000999"
	for name, hang := range map[string]string{
		"Login":    loginPath,
		"Resource": "/api/teams/" + teamID,
	} {
		t.Run(name, func(t *testing.T) {
			var reached atomic.Bool
			h := &http.Client{Timeout: 50 * time.Millisecond, Transport: hangTransport{path: hang, reached: &reached}}
			c, err := New(Credentials{URL: "https://umami.example.com", Username: "a", Password: "b"}, WithTokenCache(NewTokenCache()), WithHTTPClient(h))
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			if hang != loginPath {
				// Log in first, so the only request under test is the hanging one.
				c.tokens.set(c.creds, "raw-token")
			}
			start := time.Now()
			_, err = c.GetTeam(context.Background(), teamID)
			var netErr net.Error
			if !errors.As(err, &netErr) || !netErr.Timeout() {
				t.Fatalf("GetTeam with %s hanging: error = %v, want a timeout", hang, err)
			}
			if !reached.Load() {
				t.Fatalf("the client never requested %s", hang)
			}
			if elapsed := time.Since(start); elapsed > 5*time.Second {
				t.Errorf("GetTeam took %v, want it bounded by the client timeout", elapsed)
			}
		})
	}
}

func TestResponseSizeLimit(t *testing.T) {
	// website returns a valid website of exactly n bytes.
	website := func(n int) []byte {
		prefix, suffix := `{"id":"`+fixtureWebsiteID+`","name":"`, `"}`
		return []byte(prefix + strings.Repeat("x", n-len(prefix)-len(suffix)) + suffix)
	}
	var size atomic.Int64
	c := newHTTPTestClient(t, "b", func(w http.ResponseWriter, r *http.Request) {
		if serveFixtureLogin(w, r) {
			return
		}
		_, _ = w.Write(website(int(size.Load())))
	})
	ctx := context.Background()

	size.Store(maxResponseBytes)
	if w, err := c.GetWebsite(ctx, fixtureWebsiteID); err != nil || w.ID != fixtureWebsiteID {
		t.Errorf("a response of exactly %d bytes: website = %v, error = %v, want it read whole", maxResponseBytes, w, err)
	}
	size.Store(maxResponseBytes + 1)
	if _, err := c.GetWebsite(ctx, fixtureWebsiteID); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a response of %d bytes: error = %v, want one saying it is too large", maxResponseBytes+1, err)
	}
}

// TestRedirectsAreRefused proves the client follows no redirect, not even
// with a caller's HTTP client: following one would resend the login body to
// another host, and a redirect's empty body would read as "not found".
func TestRedirectsAreRefused(t *testing.T) {
	const password = "redirect-placeholder-password"
	var followed atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		followed.Store(true)
	}))
	t.Cleanup(elsewhere.Close)

	for name, redirect := range fixtureRequestPaths() {
		for client, opts := range map[string][]Option{
			"DefaultClient": nil,
			"CallerClient":  {WithHTTPClient(&http.Client{})},
		} {
			t.Run(name+"/"+client, func(t *testing.T) {
				followed.Store(false)
				c := newHTTPTestClient(t, password, func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == redirect {
						http.Redirect(w, r, elsewhere.URL+r.URL.Path, http.StatusTemporaryRedirect)
						return
					}
					_, _ = w.Write([]byte(adminLogin))
				}, opts...)

				_, err := c.GetWebsite(context.Background(), fixtureWebsiteID)
				if !errors.Is(err, errRedirect) {
					t.Errorf("error = %v, want the redirect refused", err)
				}
				if followed.Load() {
					t.Error("the client followed the redirect to another host")
				}
				if err != nil && strings.Contains(err.Error(), password) {
					t.Errorf("error %q leaks the password", err)
				}
			})
		}
	}
}

// TestRedirectWithoutLocationIsRefused proves that a redirect Go's client
// does not follow, because it has no Location, is refused too rather than
// read as an empty body.
func TestRedirectWithoutLocationIsRefused(t *testing.T) {
	for name, path := range fixtureRequestPaths() {
		t.Run(name, func(t *testing.T) {
			c := newHTTPTestClient(t, "b", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == path {
					w.WriteHeader(http.StatusFound)
					return
				}
				_, _ = w.Write([]byte(adminLogin))
			})

			_, err := c.GetWebsite(context.Background(), fixtureWebsiteID)
			if !errors.Is(err, errRedirect) || IsNotFound(err) {
				t.Errorf("error = %v, want the redirect refused and not read as not found", err)
			}
		})
	}
}

// TestLoginNotFoundIsNotMissingObject proves that a 404 from the login route,
// such as a proxy answering for a wrong URL, never reads as a missing managed
// object: on deletion that would release the resource without deleting it.
func TestLoginNotFoundIsNotMissingObject(t *testing.T) {
	for name, tokenExpired := range map[string]bool{
		"FirstLogin":         false,
		"LoginAfterRejected": true,
	} {
		t.Run(name, func(t *testing.T) {
			var logins atomic.Int32
			c := newHTTPTestClient(t, "b", func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == loginPath {
					if tokenExpired && logins.Add(1) == 1 {
						_, _ = w.Write([]byte(adminLogin))
						return
					}
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(`{"error":{"message":"Not found","status":404}}`))
					return
				}
				// The token is always refused, so the client logs in again.
				w.WriteHeader(http.StatusUnauthorized)
			})

			_, err := c.GetWebsite(context.Background(), fixtureWebsiteID)
			if err == nil || IsNotFound(err) || !strings.Contains(err.Error(), "cannot log in") {
				t.Errorf("error = %v, want a login error that is not \"not found\"", err)
			}
		})
	}
}

// newAnswerClient returns a client that can log in and gets one answer to
// every other request.
func newAnswerClient(t *testing.T, status int, body string) *Client {
	t.Helper()
	return newHTTPTestClient(t, "b", func(w http.ResponseWriter, r *http.Request) {
		if serveFixtureLogin(w, r) {
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	})
}

// TestProxyNotFoundIsNotMissingObject proves that only a 404 that Umami wrote
// means a missing object. A proxy answers 404 too while Umami restarts or its
// route is missing: reading that as a missing team would create a second one.
func TestProxyNotFoundIsNotMissingObject(t *testing.T) {
	for name, tc := range map[string]struct {
		body    string
		missing bool
	}{
		"Umami":     {`{"error":{"message":"Team not found.","code":"not-found","status":404}}`, true},
		"Empty":     {"", false},
		"Page":      {"<html><body>404 Not Found</body></html>", false},
		"Text":      {"404 page not found", false},
		"OtherJSON": {`{"error":"Not Found","status":404}`, false},
		"Gateway":   {`{"error":{"code":404,"message":"no route","status":"NOT_FOUND"}}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			c := newAnswerClient(t, http.StatusNotFound, tc.body)
			if _, err := c.GetTeam(context.Background(), fixtureWebsiteID); err == nil || IsNotFound(err) != tc.missing {
				t.Errorf("GetTeam() error = %v, want missing %t", err, tc.missing)
			}
			if err := c.DeleteTeam(context.Background(), fixtureWebsiteID); (err == nil) != tc.missing {
				t.Errorf("DeleteTeam() error = %v, want success %t", err, tc.missing)
			}
		})
	}
}

// TestEmptyBodyIsNotMissingObject proves that only Umami's JSON null means a
// missing object: an empty 200 from something in between is an error.
func TestEmptyBodyIsNotMissingObject(t *testing.T) {
	for name, body := range map[string]string{"Empty": "", "Whitespace": " \n"} {
		t.Run(name, func(t *testing.T) {
			c := newAnswerClient(t, http.StatusOK, body)
			_, err := c.GetWebsite(context.Background(), fixtureWebsiteID)
			if err == nil || IsNotFound(err) {
				t.Errorf("error = %v, want an error that is not \"not found\"", err)
			}
		})
	}
}

func TestNormalizeUsername(t *testing.T) {
	// The wanted values are JavaScript's "...".toLowerCase(), which Umami uses.
	for in, want := range map[string]string{
		"Customer": "customer",
		"İ":        "i̇",
		"ΟΣ":       "ος",
		"ΣΑ":       "σα",
	} {
		if got := NormalizeUsername(in); got != want {
			t.Errorf("NormalizeUsername(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLoginNotAdmin(t *testing.T) {
	s := umamitest.New(t)
	const viewerID = "00000000-0000-4000-8000-0000000000ee"
	s.Users[viewerID] = &umamitest.User{ID: viewerID, Username: "viewer", Password: "viewer-placeholder", Role: roleViewOnly}
	c, _ := New(Credentials{URL: s.URL, Username: "viewer", Password: "viewer-placeholder"}, WithTokenCache(NewTokenCache()))

	_, err := c.GetTeam(context.Background(), umamitest.AdminID)
	if err == nil || !strings.Contains(err.Error(), "not an Umami admin") {
		t.Fatalf("GetTeam as a non-admin: error = %v, want one saying the login is not an admin", err)
	}
	if got := s.RequestsMatching(http.MethodGet, "/api/teams/"); len(got) != 0 {
		t.Errorf("requests after a non-admin login = %+v, want none", got)
	}
}

// TestValidationErrorDetails proves that Umami's reasons for a rejected
// request reach the error, without the values that were sent.
func TestValidationErrorDetails(t *testing.T) {
	s := umamitest.New(t)
	c := newTestClient(t, s)
	ctx := context.Background()
	team, _ := c.CreateTeam(ctx, "Example")

	const password = "seven77"
	_, err := c.CreateUser(ctx, CreateUserInput{Username: "customer", Password: password, Role: roleViewOnly})
	if err == nil || !strings.Contains(err.Error(), "password: Too small: expected string to have >=8 characters") {
		t.Errorf("CreateUser with a short password: error = %v, want the password rule", err)
	}
	if err != nil && strings.Contains(err.Error(), password) {
		t.Errorf("error %q leaks the password", err)
	}

	_, err = c.CreateWebsite(ctx, CreateWebsiteInput{Name: "Site", Domain: "Example.COM", TeamID: team.ID})
	if err == nil || !strings.Contains(err.Error(), "domain: Invalid string: must match pattern") {
		t.Errorf("CreateWebsite with an uppercase domain: error = %v, want the domain rule", err)
	}
	if err != nil && strings.Contains(err.Error(), "Example.COM") {
		t.Errorf("error %q repeats the submitted domain", err)
	}
}

func TestAPIErrorDetails(t *testing.T) {
	cases := map[string]struct {
		body string
		want string
	}{
		"Message": {
			body: `{"error":{"message":"ID already in use."}}`,
			want: "ID already in use.",
		},
		"NestedFields": {
			body: `{"error":{"message":"Bad request","errors":["Unrecognized key: \"x\""],"properties":{"b":{"errors":["two"]},"a":{"properties":{"c":{"errors":["one"]}}}}}}`,
			want: `Bad request (Unrecognized key: "x"; a.c: one; b: two)`,
		},
		"DetailsCapped": {
			body: `{"error":{"message":"Bad request","properties":{"f":{"errors":["` + strings.Repeat("é", 400) + `"]}}}}`,
			want: "Bad request (f: " + strings.Repeat("é", (maxErrorDetailBytes-len("f: "))/2) + ")",
		},
		"NotJSON": {
			body: strings.Repeat("x", 300),
			want: strings.Repeat("x", 200),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if got := apiError(http.StatusBadRequest, []byte(tc.body)).Message; got != tc.want {
				t.Errorf("message = %q, want %q", got, tc.want)
			}
		})
	}
}

func createFixtureTeam(ctx context.Context, t *testing.T, c *Client) *Team {
	t.Helper()
	team, err := c.CreateTeam(ctx, "Example")
	if err != nil {
		t.Fatalf("CreateTeam: %v", err)
	}
	return team
}

func TestLoginCachesToken(t *testing.T) {
	s := umamitest.New(t)
	c := newTestClient(t, s)
	ctx := context.Background()
	team := createFixtureTeam(ctx, t, c)
	if _, err := c.GetTeam(ctx, team.ID); err != nil {
		t.Fatalf("GetTeam: %v", err)
	}
	if s.Logins != 1 {
		t.Errorf("logins = %d, want 1: the token should be reused", s.Logins)
	}

	// A second client with the same credentials and cache shares the token.
	c2, _ := New(Credentials{URL: s.URL, Username: umamitest.AdminUsername, Password: umamitest.AdminPassword}, WithTokenCache(c.tokens))
	if _, err := c2.GetTeam(ctx, team.ID); err != nil {
		t.Fatalf("GetTeam with second client: %v", err)
	}
	if s.Logins != 1 {
		t.Errorf("logins = %d, want 1: clients with the same credentials share a token", s.Logins)
	}

	// Another password must log in by itself, so a token never outlives a changed password.
	c3, _ := New(Credentials{URL: s.URL, Username: umamitest.AdminUsername, Password: "wrong-placeholder"}, WithTokenCache(c.tokens))
	if _, err := c3.GetTeam(ctx, team.ID); err == nil {
		t.Error("GetTeam with a wrong password succeeded: it used the token of other credentials")
	}
}

func TestExpiredTokenLogsInAgainOnce(t *testing.T) {
	s := umamitest.New(t)
	c := newTestClient(t, s)
	ctx := context.Background()
	team := createFixtureTeam(ctx, t, c)
	s.ExpireTokens()
	s.ResetRequests()

	if err := c.UpdateTeam(ctx, team.ID, "Renamed"); err != nil {
		t.Fatalf("UpdateTeam after the token expired: %v", err)
	}
	if s.Logins != 2 {
		t.Errorf("logins = %d, want 2", s.Logins)
	}
	if got := len(s.RequestsMatching(http.MethodPost, "/api/teams/")); got != 2 {
		t.Errorf("update requests = %d, want 2: one refused, one repeated after logging in", got)
	}
	if s.Teams[team.ID].Name != "Renamed" {
		t.Errorf("team name = %q, want Renamed", s.Teams[team.ID].Name)
	}
}

func TestLoginRejected(t *testing.T) {
	s := umamitest.New(t)
	c, _ := New(Credentials{URL: s.URL, Username: umamitest.AdminUsername, Password: "wrong-placeholder"}, WithTokenCache(NewTokenCache()))
	_, err := c.GetTeam(context.Background(), umamitest.AdminID)
	if err == nil || !strings.Contains(err.Error(), "was rejected") {
		t.Fatalf("GetTeam with a wrong password: error = %v, want a rejected login", err)
	}
	if strings.Contains(err.Error(), "wrong-placeholder") {
		t.Errorf("error %q leaks the password", err)
	}
}

func TestNotFound(t *testing.T) {
	s := umamitest.New(t)
	c := newTestClient(t, s)
	ctx := context.Background()
	missing := "00000000-0000-4000-8000-000000000999"

	// A missing team is HTTP 404; a missing website, user or membership is
	// HTTP 200 with the body null.
	if _, err := c.GetTeam(ctx, missing); !IsNotFound(err) {
		t.Errorf("GetTeam(missing) error = %v, want not found", err)
	}
	if _, err := c.GetWebsite(ctx, missing); !IsNotFound(err) {
		t.Errorf("GetWebsite(missing) error = %v, want not found", err)
	}
	if _, err := c.GetUser(ctx, missing); !IsNotFound(err) {
		t.Errorf("GetUser(missing) error = %v, want not found", err)
	}
	if _, err := c.GetTeamUser(ctx, missing, umamitest.AdminID); !IsNotFound(err) {
		t.Errorf("GetTeamUser(missing) error = %v, want not found", err)
	}
	if _, err := c.FindUserByUsername(ctx, "nobody"); !IsNotFound(err) {
		t.Errorf("FindUserByUsername(nobody) error = %v, want not found", err)
	}
}

func TestInvalidIDIsNotSent(t *testing.T) {
	s := umamitest.New(t)
	c := newTestClient(t, s)
	ctx := context.Background()

	for name, call := range map[string]func() error{
		"GetTeam":     func() error { _, err := c.GetTeam(ctx, "../admin/users"); return err },
		"GetWebsite":  func() error { _, err := c.GetWebsite(ctx, "my-site"); return err },
		"DeleteUser":  func() error { return c.DeleteUser(ctx, "") },
		"GetTeamUser": func() error { _, err := c.GetTeamUser(ctx, umamitest.AdminID, "x"); return err },
		"CreateWebsite": func() error {
			_, err := c.CreateWebsite(ctx, CreateWebsiteInput{ID: "abc", TeamID: umamitest.AdminID})
			return err
		},
		"TransferTeamID": func() error { return c.TransferWebsite(ctx, umamitest.AdminID, "team") },
	} {
		if err := call(); !errors.Is(err, ErrInvalidID) {
			t.Errorf("%s error = %v, want ErrInvalidID", name, err)
		}
	}
	if len(s.Requests) != 0 {
		t.Errorf("requests = %v, want none for invalid ids", s.Requests)
	}
}

func TestAPIErrorMessage(t *testing.T) {
	s := umamitest.New(t)
	c := newTestClient(t, s)
	ctx := context.Background()
	team, _ := c.CreateTeam(ctx, "Example")

	_, err := c.CreateWebsite(ctx, CreateWebsiteInput{ID: umamitest.AdminID, Name: "Site", Domain: "example.com", TeamID: team.ID})
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("CreateWebsite with an id in use: error = %v, want an APIError", err)
	}
	if apiErr.StatusCode != http.StatusBadRequest || apiErr.Message != "ID already in use." {
		t.Errorf("APIError = %+v, want 400 ID already in use.", apiErr)
	}
	if IsNotFound(err) {
		t.Error("a 400 must not count as not found")
	}
}

func TestRawResponses(t *testing.T) {
	long := strings.Repeat("x", 500)
	var gotAuth, gotAgent, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/umami/api/auth/login" {
			_, _ = w.Write([]byte(adminLogin))
			return
		}
		gotAuth, gotAgent, gotPath = r.Header.Get("Authorization"), r.Header.Get("User-Agent"), r.URL.Path
		switch r.URL.Path {
		case "/umami/api/websites/00000000-0000-4000-8000-000000000001":
			_, _ = w.Write([]byte("  null\n"))
		case "/umami/api/websites/00000000-0000-4000-8000-000000000002":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(long))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)

	// A base URL with a path prefix, as behind a reverse proxy.
	c, _ := New(Credentials{URL: umamitest.LocalURL(srv.URL) + "/umami/", Username: "a", Password: "b"}, WithTokenCache(NewTokenCache()))
	ctx := context.Background()

	if _, err := c.GetWebsite(ctx, "00000000-0000-4000-8000-000000000001"); !IsNotFound(err) {
		t.Errorf("a null body: error = %v, want not found", err)
	}
	if gotAuth != "Bearer raw-token" || !strings.HasPrefix(gotAgent, "provider-umami/") {
		t.Errorf("headers Authorization=%q User-Agent=%q", gotAuth, gotAgent)
	}
	if gotPath != "/umami/api/websites/00000000-0000-4000-8000-000000000001" {
		t.Errorf("path = %q", gotPath)
	}

	_, err := c.GetWebsite(ctx, "00000000-0000-4000-8000-000000000002")
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadGateway || len(apiErr.Message) != 200 {
		t.Errorf("a long non-JSON error body: error = %v, want a 502 with a 200 character message", err)
	}
}

func TestWebsiteRequests(t *testing.T) {
	s := umamitest.New(t)
	c := newTestClient(t, s)
	ctx := context.Background()
	team, _ := c.CreateTeam(ctx, "Example")
	id := "00000000-0000-4000-8000-00000000abcd"

	w, err := c.CreateWebsite(ctx, CreateWebsiteInput{ID: id, Name: "Site", Domain: "example.com", TeamID: team.ID})
	if err != nil {
		t.Fatalf("CreateWebsite: %v", err)
	}
	if w.ID != id {
		t.Errorf("website id = %q, want the requested %q", w.ID, id)
	}
	if w.TeamID == nil || *w.TeamID != team.ID {
		t.Errorf("website team = %v, want %q", w.TeamID, team.ID)
	}
	create := s.RequestsMatching(http.MethodPost, "/api/websites")[0]
	if diff := cmp.Diff(map[string]any{"id": id, "name": "Site", "domain": "example.com", "teamId": team.ID}, create.Body); diff != "" {
		t.Errorf("create body (-want +got):\n%s", diff)
	}

	one := "share-one"
	if err := c.UpdateWebsite(ctx, id, UpdateWebsiteInput{ShareID: &one}); err != nil {
		t.Fatalf("UpdateWebsite(share): %v", err)
	}
	if got := s.Websites[id].Shares; len(got) != 1 || got[0] != one {
		t.Errorf("shares = %v, want [%s]", got, one)
	}
	two := "share-two"
	if err := c.UpdateWebsite(ctx, id, UpdateWebsiteInput{ShareID: &two}); err != nil {
		t.Fatalf("UpdateWebsite(second share): %v", err)
	}
	if got, err := c.ListWebsiteShares(ctx, id); err != nil || !cmp.Equal(got, []string{two, one}) {
		t.Errorf("ListWebsiteShares = %v, %v, want [%s %s], newest first", got, err, two, one)
	}

	if err := c.UpdateWebsite(ctx, id, UpdateWebsiteInput{ClearShares: true}); err != nil {
		t.Fatalf("UpdateWebsite(clear shares): %v", err)
	}
	if got := s.Websites[id].Shares; len(got) != 0 {
		t.Errorf("shares after clearing = %v, want none", got)
	}
	share := "share-three"
	if err := c.UpdateWebsite(ctx, id, UpdateWebsiteInput{ClearShares: true, ShareID: &share}); err == nil {
		t.Error("UpdateWebsite with ClearShares and ShareID succeeded, want an error")
	}

	other, _ := c.CreateTeam(ctx, "Other")
	s.ResetRequests()
	if err := c.TransferWebsite(ctx, id, other.ID); err != nil {
		t.Fatalf("TransferWebsite: %v", err)
	}
	transfer := s.RequestsMatching(http.MethodPost, "/api/websites/"+id+"/transfer")
	if len(transfer) != 1 || transfer[0].Body["teamId"] != other.ID {
		t.Errorf("transfer requests = %+v, want one with teamId %s", transfer, other.ID)
	}
}

func TestUsers(t *testing.T) {
	s := umamitest.New(t)
	c := newTestClient(t, s)
	ctx := context.Background()
	id := "00000000-0000-4000-8000-00000000beef"

	u, err := c.CreateUser(ctx, CreateUserInput{ID: id, Username: "Customer", Password: userPassword, Role: roleViewOnly})
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	if u.ID != id || u.Username != "customer" {
		t.Errorf("user = %+v, want id %s and a lowercase username", u, id)
	}

	if _, err := c.CreateUser(ctx, CreateUserInput{Username: "CUSTOMER", Password: "another-placeholder", Role: "user"}); !errors.Is(err, ErrUserExists) {
		t.Errorf("CreateUser with a taken username: error = %v, want ErrUserExists", err)
	}

	found, err := c.FindUserByUsername(ctx, "Customer")
	if err != nil || found.ID != id {
		t.Errorf("FindUserByUsername = %+v, %v, want id %s", found, err, id)
	}
	// Umami lowercases with JavaScript's full Unicode mapping.
	greek, err := c.CreateUser(ctx, CreateUserInput{Username: "ΟΔΥΣΣΕΥΣ", Password: userPassword, Role: roleViewOnly})
	if err != nil || greek.Username != "οδυσσευς" {
		t.Fatalf("CreateUser(ΟΔΥΣΣΕΥΣ) = %+v, %v, want username οδυσσευς", greek, err)
	}
	if found, err := c.FindUserByUsername(ctx, "ΟΔΥΣΣΕΥΣ"); err != nil || found.ID != greek.ID {
		t.Errorf("FindUserByUsername(ΟΔΥΣΣΕΥΣ) = %+v, %v, want id %s", found, err, greek.ID)
	}
	// "admin" contains "min", but only an exact username matches.
	if _, err := c.FindUserByUsername(ctx, "min"); !IsNotFound(err) {
		t.Errorf("FindUserByUsername(min) error = %v, want not found", err)
	}

	role := "user"
	s.ResetRequests()
	if err := c.UpdateUser(ctx, id, UpdateUserInput{Role: &role}); err != nil {
		t.Fatalf("UpdateUser: %v", err)
	}
	update := s.RequestsMatching(http.MethodPost, "/api/users/"+id)
	if len(update) != 1 {
		t.Fatalf("update requests = %d, want 1", len(update))
	}
	if diff := cmp.Diff(map[string]any{"role": "user"}, update[0].Body); diff != "" {
		t.Errorf("update body (-want +got):\n%s", diff)
	}
	if s.Users[id].Password != userPassword {
		t.Error("UpdateUser changed the password")
	}

	if err := c.DeleteUser(ctx, id); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}
	if _, ok := s.Users[id]; ok {
		t.Error("user still exists after DeleteUser")
	}
}

func TestTeamUsers(t *testing.T) {
	s := umamitest.New(t)
	c := newTestClient(t, s)
	ctx := context.Background()
	team, _ := c.CreateTeam(ctx, "Example")
	user, _ := c.CreateUser(ctx, CreateUserInput{Username: "member", Password: userPassword, Role: "user"})

	m, err := c.AddTeamUser(ctx, team.ID, user.ID, "team-view-only")
	if err != nil {
		t.Fatalf("AddTeamUser: %v", err)
	}
	if m.Role != "team-view-only" || m.TeamID != team.ID || m.UserID != user.ID {
		t.Errorf("membership = %+v", m)
	}
	if err := c.UpdateTeamUser(ctx, team.ID, user.ID, "team-member"); err != nil {
		t.Fatalf("UpdateTeamUser: %v", err)
	}
	got, err := c.GetTeamUser(ctx, team.ID, user.ID)
	if err != nil || got.Role != "team-member" {
		t.Errorf("GetTeamUser = %+v, %v, want role team-member", got, err)
	}
	if err := c.RemoveTeamUser(ctx, team.ID, user.ID); err != nil {
		t.Fatalf("RemoveTeamUser: %v", err)
	}
	if _, err := c.GetTeamUser(ctx, team.ID, user.ID); !IsNotFound(err) {
		t.Fatalf("GetTeamUser after RemoveTeamUser: error = %v, want not found", err)
	}
	// Umami answers removing a missing membership with HTTP 400.
	if err := c.RemoveTeamUser(ctx, team.ID, user.ID); err != nil {
		t.Errorf("RemoveTeamUser of a removed membership: %v, want success", err)
	}
}

// TestFindUserByUsernameReadsEveryPage proves the lookup follows Umami's
// pages: the exact username sorts after a full first page of other matches.
func TestFindUserByUsernameReadsEveryPage(t *testing.T) {
	s := umamitest.New(t)
	c := newTestClient(t, s)
	for i := range 100 {
		id := fmt.Sprintf("00000000-0000-4000-8000-0000000a%04d", i)
		s.Users[id] = &umamitest.User{ID: id, Username: fmt.Sprintf("customer-%03d", i), Password: userPassword, Role: roleViewOnly}
	}
	const id = "00000000-0000-4000-8000-0000000fffff"
	s.Users[id] = &umamitest.User{ID: id, Username: "customer", Password: userPassword, Role: roleViewOnly}

	found, err := c.FindUserByUsername(context.Background(), "customer")
	if err != nil || found.ID != id {
		t.Fatalf("FindUserByUsername(customer) = %+v, %v, want id %s from page 2", found, err, id)
	}
	if got := len(s.RequestsMatching(http.MethodGet, "/api/admin/users")); got != 2 {
		t.Errorf("user list requests = %d, want 2 pages", got)
	}
}
