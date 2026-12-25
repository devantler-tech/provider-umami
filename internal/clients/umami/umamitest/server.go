// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package umamitest is an in-memory fake of the parts of the Umami 3.x HTTP
// API that the provider uses, for tests. It mirrors the behaviour of the
// route handlers in umami-software/umami src/app/api at v3.5.1, including
// their quirks: a missing website, user or membership is answered with HTTP
// 200 and the body null, a missing team with HTTP 404, and permission and
// login failures with HTTP 401. A website is saved before its share link, so
// a taken share slug answers HTTP 500 after the website exists. A rejected
// request body is HTTP 400 with zod's error tree.
package umamitest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// Login credentials the fake accepts. AdminID is the id of that admin user.
const (
	AdminUsername = "admin"
	AdminPassword = "fake-admin-password"
	AdminID       = "00000000-0000-4000-8000-000000000001"
)

// A Request is one request the fake received. Body holds the decoded JSON
// body, or nil.
type Request struct {
	Method string
	Path   string
	Query  string
	Body   map[string]any
}

// A Website is a website held by the fake, with its share link slugs in
// creation order.
type Website struct {
	ID     string
	Name   string
	Domain string
	TeamID string
	UserID string
	Shares []string
}

// A User is a user held by the fake.
type User struct {
	ID       string
	Username string
	Password string
	Role     string
}

// A Team is a team held by the fake.
type Team struct {
	ID         string
	Name       string
	AccessCode string
}

// A Member is a team membership held by the fake.
type Member struct {
	ID     string
	TeamID string
	UserID string
	Role   string
}

// A Server is the fake Umami. Its exported maps may be read and seeded by a
// test; take Lock while the server may be serving.
type Server struct {
	*httptest.Server

	sync.Mutex
	Teams    map[string]*Team
	Websites map[string]*Website
	Users    map[string]*User
	Members  map[string]*Member // keyed by teamID + "/" + userID
	Requests []Request
	Logins   int

	// FailNextCreateAfterSave makes the next website or user create save
	// the object and then answer HTTP 500, as a request that times out or
	// fails behind a proxy after Umami committed it does.
	FailNextCreateAfterSave bool

	tokens map[string]bool
	seq    int
}

// LocalURL returns the URL of a test server with the host localhost. The
// client accepts plain http only for a host inside the cluster, such as a
// single-label name, and refuses it for an IP address like 127.0.0.1.
func LocalURL(serverURL string) string {
	return strings.Replace(serverURL, "://127.0.0.1:", "://localhost:", 1)
}

// Handler serves a fake Umami holding only the admin user, for a process that
// runs longer than one test.
func Handler() http.Handler {
	return newServer().routes()
}

func newServer() *Server {
	return &Server{
		Teams:    map[string]*Team{},
		Websites: map[string]*Website{},
		Users:    map[string]*User{AdminID: {ID: AdminID, Username: AdminUsername, Password: AdminPassword, Role: "admin"}},
		Members:  map[string]*Member{},
		tokens:   map[string]bool{},
	}
}

// New starts a fake Umami holding only the admin user, at a localhost URL.
// It is closed when the test ends.
func New(t testing.TB) *Server {
	t.Helper()
	s := newServer()
	s.Server = httptest.NewServer(s.routes())
	s.URL = LocalURL(s.URL)
	t.Cleanup(s.Close)
	return s
}

// NewID returns a fresh, valid UUID.
func (s *Server) NewID() string {
	s.seq++
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", 1000+s.seq)
}

// ExpireTokens invalidates every issued login token, as a password change or
// a restart without a persistent secret does.
func (s *Server) ExpireTokens() {
	s.Lock()
	defer s.Unlock()
	s.tokens = map[string]bool{}
}

// RequestsMatching returns the recorded requests with the supplied method
// whose path has the supplied prefix.
func (s *Server) RequestsMatching(method, pathPrefix string) []Request {
	s.Lock()
	defer s.Unlock()
	var out []Request
	for _, r := range s.Requests {
		if r.Method == method && strings.HasPrefix(r.Path, pathPrefix) {
			out = append(out, r)
		}
	}
	return out
}

// ResetRequests forgets the recorded requests.
func (s *Server) ResetRequests() {
	s.Lock()
	defer s.Unlock()
	s.Requests = nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}

func writeError(w http.ResponseWriter, status int, message string) {
	body := map[string]any{"message": message, "status": status}
	if status == http.StatusNotFound {
		body["code"] = "not-found"
	}
	writeJSON(w, status, map[string]any{"error": body})
}

// writeInvalid answers a request body that failed validation the way Umami's
// parseRequest does: badRequest(z.treeifyError(error)). zod's messages say
// what was expected and never repeat the submitted value.
func writeInvalid(w http.ResponseWriter, field, message string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{"error": map[string]any{
		"message":    "Bad request",
		"code":       "bad-request",
		"status":     http.StatusBadRequest,
		"errors":     []string{},
		"properties": map[string]any{field: map[string]any{"errors": []string{message}}},
	}})
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("GET /api/teams/{teamId}", s.auth(s.getTeam))
	mux.HandleFunc("POST /api/teams", s.auth(s.createTeam))
	mux.HandleFunc("POST /api/teams/{teamId}", s.auth(s.updateTeam))
	mux.HandleFunc("DELETE /api/teams/{teamId}", s.auth(s.deleteTeam))
	mux.HandleFunc("GET /api/teams/{teamId}/users/{userId}", s.auth(s.getMember))
	mux.HandleFunc("POST /api/teams/{teamId}/users", s.auth(s.addMember))
	mux.HandleFunc("POST /api/teams/{teamId}/users/{userId}", s.auth(s.updateMember))
	mux.HandleFunc("DELETE /api/teams/{teamId}/users/{userId}", s.auth(s.removeMember))
	mux.HandleFunc("GET /api/websites/{websiteId}", s.auth(s.getWebsite))
	mux.HandleFunc("POST /api/websites", s.auth(s.createWebsite))
	mux.HandleFunc("POST /api/websites/{websiteId}", s.auth(s.updateWebsite))
	mux.HandleFunc("POST /api/websites/{websiteId}/transfer", s.auth(s.transferWebsite))
	mux.HandleFunc("GET /api/websites/{websiteId}/shares", s.auth(s.listShares))
	mux.HandleFunc("DELETE /api/websites/{websiteId}", s.auth(s.deleteWebsite))
	mux.HandleFunc("GET /api/users/{userId}", s.auth(s.getUser))
	mux.HandleFunc("POST /api/users", s.auth(s.createUser))
	mux.HandleFunc("POST /api/users/{userId}", s.auth(s.updateUser))
	mux.HandleFunc("DELETE /api/users/{userId}", s.auth(s.deleteUser))
	mux.HandleFunc("GET /api/admin/users", s.auth(s.listUsers))
	return s.record(mux)
}

// record logs every request, then serves it under the lock.
func (s *Server) record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.Body != nil {
			_ = json.NewDecoder(r.Body).Decode(&body)
		}
		s.Lock()
		defer s.Unlock()
		s.Requests = append(s.Requests, Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Body: body})
		next.ServeHTTP(w, r.WithContext(withBody(r.Context(), body)))
	})
}

func (s *Server) auth(next func(http.ResponseWriter, *http.Request, map[string]any)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !s.tokens[token] {
			writeError(w, http.StatusUnauthorized, "Unauthorized")
			return
		}
		next(w, r, bodyFrom(r.Context()))
	}
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	body := bodyFrom(r.Context())
	username, _ := body["username"].(string)
	p, _ := body["password"].(string)
	u := s.findUsername(username)
	if u == nil || p != u.Password {
		writeError(w, http.StatusUnauthorized, "Unauthorized")
		return
	}
	s.Logins++
	token := "token-" + strconv.Itoa(s.Logins)
	s.tokens[token] = true
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "user": map[string]any{"id": u.ID, "username": u.Username, "role": u.Role, "isAdmin": u.Role == "admin"}})
}

func (s *Server) teamJSON(t *Team) map[string]any {
	return map[string]any{"id": t.ID, "name": t.Name, "accessCode": t.AccessCode, "createdAt": "2026-01-01T00:00:00.000Z", "deletedAt": nil}
}

func (s *Server) getTeam(w http.ResponseWriter, r *http.Request, _ map[string]any) {
	t, ok := s.Teams[r.PathValue("teamId")]
	if !ok {
		writeError(w, http.StatusNotFound, "Team not found.")
		return
	}
	writeJSON(w, http.StatusOK, s.teamJSON(t))
}

func (s *Server) createTeam(w http.ResponseWriter, _ *http.Request, body map[string]any) {
	name, ok := body["name"].(string)
	if !ok || len(name) > 50 {
		writeError(w, http.StatusBadRequest, "Bad request")
		return
	}
	t := &Team{ID: s.NewID(), Name: name, AccessCode: "team_" + strconv.Itoa(s.seq)}
	s.Teams[t.ID] = t
	m := &Member{ID: s.NewID(), TeamID: t.ID, UserID: AdminID, Role: "team-owner"}
	s.Members[t.ID+"/"+AdminID] = m
	writeJSON(w, http.StatusOK, s.teamJSON(t))
}

func (s *Server) updateTeam(w http.ResponseWriter, r *http.Request, body map[string]any) {
	t, ok := s.Teams[r.PathValue("teamId")]
	if !ok {
		// Umami's updateTeam on a missing id is a Prisma error.
		writeError(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	if name, ok := body["name"].(string); ok {
		t.Name = name
	}
	writeJSON(w, http.StatusOK, s.teamJSON(t))
}

func (s *Server) deleteTeam(w http.ResponseWriter, r *http.Request, _ map[string]any) {
	id := r.PathValue("teamId")
	if _, ok := s.Teams[id]; !ok {
		writeError(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	delete(s.Teams, id)
	for wid, site := range s.Websites {
		if site.TeamID == id {
			delete(s.Websites, wid)
		}
	}
	for k, m := range s.Members {
		if m.TeamID == id {
			delete(s.Members, k)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func memberJSON(m *Member) map[string]any {
	return map[string]any{"id": m.ID, "teamId": m.TeamID, "userId": m.UserID, "role": m.Role, "createdAt": "2026-01-01T00:00:00.000Z"}
}

func validTeamRole(role any) bool {
	switch role {
	case "team-member", "team-view-only", "team-manager":
		return true
	}
	return false
}

func (s *Server) getMember(w http.ResponseWriter, r *http.Request, _ map[string]any) {
	m, ok := s.Members[r.PathValue("teamId")+"/"+r.PathValue("userId")]
	if !ok {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	writeJSON(w, http.StatusOK, memberJSON(m))
}

func (s *Server) addMember(w http.ResponseWriter, r *http.Request, body map[string]any) {
	teamID := r.PathValue("teamId")
	userID, _ := body["userId"].(string)
	if !validTeamRole(body["role"]) || userID == "" {
		writeError(w, http.StatusBadRequest, "Bad request")
		return
	}
	if _, ok := s.Members[teamID+"/"+userID]; ok {
		writeError(w, http.StatusBadRequest, "User is already a member of the Team.")
		return
	}
	if _, ok := s.Teams[teamID]; !ok {
		writeError(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	if _, ok := s.Users[userID]; !ok {
		writeError(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	m := &Member{ID: s.NewID(), TeamID: teamID, UserID: userID, Role: body["role"].(string)}
	s.Members[teamID+"/"+userID] = m
	writeJSON(w, http.StatusOK, memberJSON(m))
}

func (s *Server) updateMember(w http.ResponseWriter, r *http.Request, body map[string]any) {
	if !validTeamRole(body["role"]) {
		writeError(w, http.StatusBadRequest, "Bad request")
		return
	}
	m, ok := s.Members[r.PathValue("teamId")+"/"+r.PathValue("userId")]
	if !ok {
		writeError(w, http.StatusBadRequest, "The User does not exists on this team.")
		return
	}
	m.Role = body["role"].(string)
	writeJSON(w, http.StatusOK, memberJSON(m))
}

func (s *Server) removeMember(w http.ResponseWriter, r *http.Request, _ map[string]any) {
	key := r.PathValue("teamId") + "/" + r.PathValue("userId")
	if _, ok := s.Members[key]; !ok {
		writeError(w, http.StatusBadRequest, "The User does not exists on this team.")
		return
	}
	delete(s.Members, key)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func websiteJSON(site *Website) map[string]any {
	out := map[string]any{"id": site.ID, "name": site.Name, "domain": site.Domain, "teamId": nil, "userId": nil, "shareId": nil, "createdAt": "2026-01-01T00:00:00.000Z", "deletedAt": nil}
	if site.TeamID != "" {
		out["teamId"] = site.TeamID
	}
	if site.UserID != "" {
		out["userId"] = site.UserID
	}
	if n := len(site.Shares); n > 0 {
		out["shareId"] = site.Shares[n-1]
	}
	return out
}

func (s *Server) idInUse(id string) bool {
	_, website := s.Websites[id]
	_, user := s.Users[id]
	return website || user
}

func (s *Server) getWebsite(w http.ResponseWriter, r *http.Request, _ map[string]any) {
	site, ok := s.Websites[r.PathValue("websiteId")]
	if !ok {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	writeJSON(w, http.StatusOK, websiteJSON(site))
}

// domainPattern is Umami's DOMAIN_REGEX, as its validation message shows it.
const domainPattern = `/^(localhost(:[1-9]\d{0,4})?|[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?|((?=[a-z0-9-_]{1,63}\.)(xn--)?[a-z0-9-_]+(-[a-z0-9-_]+)*\.)+(xn--)?[a-z0-9-_]{2,63})$/`

// invalidWebsite approximates createWebsiteRequestSchema: a name and a
// lowercase domain (DOMAIN_REGEX has no uppercase letters). It writes the
// validation error and reports whether it did.
func invalidWebsite(w http.ResponseWriter, name, domain string) bool {
	switch {
	case strings.TrimSpace(name) == "":
		writeInvalid(w, "name", "Too small: expected string to have >=1 characters")
	case strings.TrimSpace(domain) == "" || domain != strings.ToLower(domain):
		writeInvalid(w, "domain", "Invalid string: must match pattern "+domainPattern)
	default:
		return false
	}
	return true
}

// shareTaken reports whether any website has a share link with the slug.
// Umami's share.slug is unique.
func (s *Server) shareTaken(slug string) bool {
	for _, site := range s.Websites {
		for _, share := range site.Shares {
			if share == slug {
				return true
			}
		}
	}
	return false
}

// createWebsite mirrors POST /api/websites: the website is saved first and
// its share link second, outside any transaction, so a taken share slug
// fails the request with HTTP 500 after the website exists.
func (s *Server) createWebsite(w http.ResponseWriter, _ *http.Request, body map[string]any) {
	site := s.saveWebsite(w, body)
	if site == nil || s.failAfterSave(w) {
		return
	}
	if shareID, ok := body["shareId"].(string); ok && shareID != "" {
		if s.shareTaken(shareID) {
			writeError(w, http.StatusInternalServerError, "Server error")
			return
		}
		site.Shares = append(site.Shares, shareID)
	}
	writeJSON(w, http.StatusOK, websiteJSON(site))
}

// saveWebsite validates and saves the website a create body describes. It
// writes the error and returns nil when the body is refused.
func (s *Server) saveWebsite(w http.ResponseWriter, body map[string]any) *Website {
	name, _ := body["name"].(string)
	domain, _ := body["domain"].(string)
	if invalidWebsite(w, name, domain) {
		return nil
	}
	id, _ := body["id"].(string)
	if id != "" && s.idInUse(id) {
		writeError(w, http.StatusBadRequest, "ID already in use.")
		return nil
	}
	if id == "" {
		id = s.NewID()
	}
	site := &Website{ID: id, Name: strings.TrimSpace(name), Domain: strings.TrimSpace(domain), UserID: AdminID}
	if teamID, ok := body["teamId"].(string); ok && teamID != "" {
		site.TeamID, site.UserID = teamID, ""
	}
	s.Websites[id] = site
	return site
}

// failAfterSave answers HTTP 500 once if FailNextCreateAfterSave is set.
func (s *Server) failAfterSave(w http.ResponseWriter) bool {
	if !s.FailNextCreateAfterSave {
		return false
	}
	s.FailNextCreateAfterSave = false
	writeError(w, http.StatusInternalServerError, "Server error")
	return true
}

// updateWebsite mirrors POST /api/websites/:websiteId, which saves the name
// and domain before it touches the share links.
func (s *Server) updateWebsite(w http.ResponseWriter, r *http.Request, body map[string]any) {
	site, ok := s.Websites[r.PathValue("websiteId")]
	if !ok {
		writeError(w, http.StatusBadRequest, "Website not found.")
		return
	}
	if name, ok := body["name"].(string); ok {
		site.Name = strings.TrimSpace(name)
	}
	if domain, ok := body["domain"].(string); ok {
		site.Domain = strings.TrimSpace(domain)
	}
	if shareID, present := body["shareId"]; present {
		switch v := shareID.(type) {
		case nil:
			site.Shares = nil
		case string:
			if v != "" {
				if s.shareTaken(v) {
					writeError(w, http.StatusBadRequest, "That share ID is already taken.")
					return
				}
				site.Shares = append(site.Shares, v)
			}
		}
	}
	writeJSON(w, http.StatusOK, websiteJSON(site))
}

// paging reads the page and pageSize query parameters, which default to 1
// and 20 (DEFAULT_PAGE_SIZE) as in Umami.
func paging(r *http.Request) (page, size int) {
	page, size = 1, 20
	if p, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && p > 0 {
		page = p
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("pageSize")); err == nil && n > 0 {
		size = n
	}
	return page, size
}

// pageOf returns the requested page of items.
func pageOf[T any](items []T, page, size int) []T {
	start := min((page-1)*size, len(items))
	return items[start:min(start+size, len(items))]
}

// listShares mirrors GET /api/websites/:websiteId/shares: a page of the
// website's share links, newest first.
func (s *Server) listShares(w http.ResponseWriter, r *http.Request, _ map[string]any) {
	data := []map[string]any{}
	if site, ok := s.Websites[r.PathValue("websiteId")]; ok {
		for _, slug := range slices.Backward(site.Shares) {
			data = append(data, map[string]any{"entityId": site.ID, "shareType": 1, "slug": slug})
		}
	}
	page, size := paging(r)
	writeJSON(w, http.StatusOK, map[string]any{"data": pageOf(data, page, size), "count": len(data), "page": page, "pageSize": size})
}

func (s *Server) transferWebsite(w http.ResponseWriter, r *http.Request, body map[string]any) {
	site, ok := s.Websites[r.PathValue("websiteId")]
	if !ok {
		writeError(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	switch {
	case body["userId"] != nil:
		site.UserID, site.TeamID = body["userId"].(string), ""
	case body["teamId"] != nil:
		site.TeamID, site.UserID = body["teamId"].(string), ""
	default:
		writeError(w, http.StatusBadRequest, "Bad request")
		return
	}
	writeJSON(w, http.StatusOK, websiteJSON(site))
}

func (s *Server) deleteWebsite(w http.ResponseWriter, r *http.Request, _ map[string]any) {
	id := r.PathValue("websiteId")
	if _, ok := s.Websites[id]; !ok {
		writeError(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	delete(s.Websites, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func userJSON(u *User) map[string]any {
	return map[string]any{"id": u.ID, "username": u.Username, "role": u.Role, "createdAt": "2026-01-01T00:00:00.000Z"}
}

func validUserRole(role any) bool {
	switch role {
	case "admin", "user", "view-only":
		return true
	}
	return false
}

func (s *Server) getUser(w http.ResponseWriter, r *http.Request, _ map[string]any) {
	u, ok := s.Users[r.PathValue("userId")]
	if !ok {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	writeJSON(w, http.StatusOK, userJSON(u))
}

func (s *Server) findUsername(username string) *User {
	for _, u := range s.Users {
		if strings.EqualFold(u.Username, username) {
			return u
		}
	}
	return nil
}

func (s *Server) createUser(w http.ResponseWriter, _ *http.Request, body map[string]any) {
	username, _ := body["username"].(string)
	password, _ := body["password"].(string)
	switch {
	case username == "":
		writeError(w, http.StatusBadRequest, "Bad request")
		return
	case len(password) < 8:
		writeInvalid(w, "password", "Too small: expected string to have >=8 characters")
		return
	case !validUserRole(body["role"]):
		// role is required: Umami validates it with userRoleParam, which is not optional.
		writeInvalid(w, "role", `Invalid option: expected one of "admin"|"user"|"view-only"`)
		return
	}
	if s.findUsername(username) != nil {
		writeError(w, http.StatusBadRequest, "User already exists")
		return
	}
	id, _ := body["id"].(string)
	if _, taken := s.Users[id]; taken {
		// POST /api/users does not check the id; the database refuses it.
		writeError(w, http.StatusInternalServerError, "Server error")
		return
	}
	if id == "" {
		id = s.NewID()
	}
	role, _ := body["role"].(string)
	u := &User{ID: id, Username: lower(username), Password: password, Role: role}
	s.Users[id] = u
	if s.failAfterSave(w) {
		return
	}
	writeJSON(w, http.StatusOK, userJSON(u))
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request, body map[string]any) {
	u, ok := s.Users[r.PathValue("userId")]
	if !ok {
		writeError(w, http.StatusNotFound, "Not found")
		return
	}
	if p, ok := body["password"].(string); ok && p != "" {
		u.Password = p
	}
	if role, ok := body["role"].(string); ok && role != "" {
		u.Role = role
	}
	if username, ok := body["username"].(string); ok && username != "" {
		u.Username = lower(username)
	}
	writeJSON(w, http.StatusOK, userJSON(u))
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request, _ map[string]any) {
	id := r.PathValue("userId")
	if id == AdminID {
		writeError(w, http.StatusBadRequest, "You cannot delete yourself.")
		return
	}
	if _, ok := s.Users[id]; !ok {
		writeError(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	delete(s.Users, id)
	for k, m := range s.Members {
		if m.UserID == id {
			delete(s.Members, k)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// lower lowercases a username as Umami does, with JavaScript's
// toLowerCase: the full Unicode mapping.
func lower(username string) string {
	return cases.Lower(language.Und).String(username)
}

// listUsers mirrors GET /api/admin/users: a page of the users whose username
// contains the search, in a fixed order, with the count of all matches.
func (s *Server) listUsers(w http.ResponseWriter, r *http.Request, _ map[string]any) {
	search := r.URL.Query().Get("search")
	var matches []*User
	for _, u := range s.Users {
		if strings.Contains(u.Username, search) {
			matches = append(matches, u)
		}
	}
	slices.SortFunc(matches, func(a, b *User) int { return strings.Compare(a.ID, b.ID) })
	page, size := paging(r)
	paged := pageOf(matches, page, size)
	data := make([]map[string]any, 0, len(paged))
	for _, u := range paged {
		data = append(data, userJSON(u))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "count": len(matches), "page": page, "pageSize": size})
}

type bodyKey struct{}

func withBody(ctx context.Context, body map[string]any) context.Context {
	return context.WithValue(ctx, bodyKey{}, body)
}

func bodyFrom(ctx context.Context) map[string]any {
	b, _ := ctx.Value(bodyKey{}).(map[string]any)
	return b
}
