// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package umami

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

// ErrUserExists reports that a user with the requested username already
// exists. Umami usernames are unique, deleted users included.
var ErrUserExists = errors.New("a user with this username already exists in Umami")

// A Team is an Umami team. Umami also answers with the team's access code,
// which lets anyone who knows it join the team; the client does not keep it.
type Team struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	CreatedAt string  `json:"createdAt"`
	DeletedAt *string `json:"deletedAt"`
}

// A Website is an Umami website. TeamID or UserID names its owner.
type Website struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	Domain    string  `json:"domain"`
	ShareID   *string `json:"shareId"`
	TeamID    *string `json:"teamId"`
	UserID    *string `json:"userId"`
	CreatedAt string  `json:"createdAt"`
	DeletedAt *string `json:"deletedAt"`
}

// NormalizeUsername returns a username the way Umami stores it. Umami
// lowercases usernames with JavaScript's toLowerCase, the full Unicode
// mapping, where strings.ToLower differs: "İ" becomes "i̇" and a word-final
// "Σ" becomes "ς".
func NormalizeUsername(username string) string {
	return cases.Lower(language.Und).String(username)
}

// A User is an Umami login.
type User struct {
	ID        string `json:"id"`
	Username  string `json:"username"`
	Role      string `json:"role"`
	CreatedAt string `json:"createdAt"`
}

// A TeamUser is a user's membership of a team.
type TeamUser struct {
	ID        string `json:"id"`
	TeamID    string `json:"teamId"`
	UserID    string `json:"userId"`
	Role      string `json:"role"`
	CreatedAt string `json:"createdAt"`
}

// GetTeam returns the team with the supplied id (GET /api/teams/:teamId).
func (c *Client) GetTeam(ctx context.Context, id string) (*Team, error) {
	if err := requireIDs(id); err != nil {
		return nil, err
	}
	data, err := c.do(ctx, http.MethodGet, c.endpoint(nil, "teams", id), nil)
	if err != nil {
		return nil, err
	}
	t := &Team{}
	if err := decode(data, t); err != nil {
		return nil, err
	}
	if t.DeletedAt != nil {
		return nil, ErrNotFound
	}
	return t, nil
}

// CreateTeam creates a team owned by the provider's login (POST /api/teams).
// Umami assigns the id; it cannot be chosen.
func (c *Client) CreateTeam(ctx context.Context, name string) (*Team, error) {
	data, err := c.do(ctx, http.MethodPost, c.endpoint(nil, "teams"), map[string]any{"name": name})
	if err != nil {
		return nil, err
	}
	t := &Team{}
	return t, decode(data, t)
}

// UpdateTeam renames a team (POST /api/teams/:teamId).
func (c *Client) UpdateTeam(ctx context.Context, id, name string) error {
	if err := requireIDs(id); err != nil {
		return err
	}
	_, err := c.do(ctx, http.MethodPost, c.endpoint(nil, "teams", id), map[string]any{"name": name})
	return err
}

// DeleteTeam deletes a team and, in Umami, every website it owns
// (DELETE /api/teams/:teamId).
func (c *Client) DeleteTeam(ctx context.Context, id string) error {
	if err := requireIDs(id); err != nil {
		return err
	}
	_, err := c.do(ctx, http.MethodDelete, c.endpoint(nil, "teams", id), nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// GetWebsite returns the website with the supplied id
// (GET /api/websites/:websiteId).
func (c *Client) GetWebsite(ctx context.Context, id string) (*Website, error) {
	if err := requireIDs(id); err != nil {
		return nil, err
	}
	data, err := c.do(ctx, http.MethodGet, c.endpoint(nil, "websites", id), nil)
	if err != nil {
		return nil, err
	}
	w := &Website{}
	if err := decode(data, w); err != nil {
		return nil, err
	}
	if w.DeletedAt != nil {
		return nil, ErrNotFound
	}
	return w, nil
}

// CreateWebsiteInput describes a website to create. ID is optional; Umami
// assigns an id when it is empty. There is deliberately no share link: Umami
// saves the website before the share link, so a taken share slug fails the
// request after the website exists. Set the share link with UpdateWebsite.
type CreateWebsiteInput struct {
	ID     string
	Name   string
	Domain string
	TeamID string
}

// CreateWebsite creates a website owned by a team (POST /api/websites).
func (c *Client) CreateWebsite(ctx context.Context, in CreateWebsiteInput) (*Website, error) {
	if err := requireIDs(in.TeamID); err != nil {
		return nil, err
	}
	body := map[string]any{"name": in.Name, "domain": in.Domain, "teamId": in.TeamID}
	if in.ID != "" {
		if err := requireIDs(in.ID); err != nil {
			return nil, err
		}
		body["id"] = in.ID
	}
	data, err := c.do(ctx, http.MethodPost, c.endpoint(nil, "websites"), body)
	if err != nil {
		return nil, err
	}
	w := &Website{}
	return w, decode(data, w)
}

// UpdateWebsiteInput describes changes to a website. Nil fields are left
// alone. ClearShares removes every share link of the website; ShareID adds a
// share link with that slug, which becomes the website's shareId.
type UpdateWebsiteInput struct {
	Name        *string
	Domain      *string
	ShareID     *string
	ClearShares bool
}

// UpdateWebsite changes a website (POST /api/websites/:websiteId).
func (c *Client) UpdateWebsite(ctx context.Context, id string, in UpdateWebsiteInput) error {
	if err := requireIDs(id); err != nil {
		return err
	}
	body := map[string]any{}
	if in.Name != nil {
		body["name"] = *in.Name
	}
	if in.Domain != nil {
		body["domain"] = *in.Domain
	}
	switch {
	case in.ClearShares && in.ShareID != nil:
		return errors.New("cannot clear and set a share link in one website update")
	case in.ClearShares:
		body["shareId"] = nil
	case in.ShareID != nil:
		body["shareId"] = *in.ShareID
	}
	_, err := c.do(ctx, http.MethodPost, c.endpoint(nil, "websites", id), body)
	return err
}

type sharePage struct {
	Data []struct {
		Slug string `json:"slug"`
	} `json:"data"`
	Count int `json:"count"`
}

// ListWebsiteShares returns the slug of every share link of a website
// (GET /api/websites/:websiteId/shares). GetWebsite reports only the newest.
func (c *Client) ListWebsiteShares(ctx context.Context, id string) ([]string, error) {
	if err := requireIDs(id); err != nil {
		return nil, err
	}
	const pageSize = 100
	var slugs []string
	for page := 1; ; page++ {
		q := url.Values{"page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}
		data, err := c.do(ctx, http.MethodGet, c.endpoint(q, "websites", id, "shares"), nil)
		if err != nil {
			return nil, err
		}
		p := &sharePage{}
		if err := decode(data, p); err != nil {
			return nil, err
		}
		for _, s := range p.Data {
			slugs = append(slugs, s.Slug)
		}
		if len(p.Data) < pageSize || page*pageSize >= p.Count {
			return slugs, nil
		}
	}
}

// TransferWebsite moves a website to a team
// (POST /api/websites/:websiteId/transfer).
func (c *Client) TransferWebsite(ctx context.Context, id, teamID string) error {
	if err := requireIDs(id, teamID); err != nil {
		return err
	}
	_, err := c.do(ctx, http.MethodPost, c.endpoint(nil, "websites", id, "transfer"), map[string]any{"teamId": teamID})
	return err
}

// DeleteWebsite deletes a website and all of its analytics data
// (DELETE /api/websites/:websiteId).
func (c *Client) DeleteWebsite(ctx context.Context, id string) error {
	if err := requireIDs(id); err != nil {
		return err
	}
	_, err := c.do(ctx, http.MethodDelete, c.endpoint(nil, "websites", id), nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// GetUser returns the user with the supplied id (GET /api/users/:userId).
func (c *Client) GetUser(ctx context.Context, id string) (*User, error) {
	if err := requireIDs(id); err != nil {
		return nil, err
	}
	data, err := c.do(ctx, http.MethodGet, c.endpoint(nil, "users", id), nil)
	if err != nil {
		return nil, err
	}
	u := &User{}
	return u, decode(data, u)
}

type userPage struct {
	Data  []User `json:"data"`
	Count int    `json:"count"`
}

// FindUserByUsername returns the user with the supplied username. Umami 3.x
// has no GET /api/users; admins list users at GET /api/admin/users.
func (c *Client) FindUserByUsername(ctx context.Context, username string) (*User, error) {
	want := NormalizeUsername(username)
	const pageSize = 100
	for page := 1; ; page++ {
		q := url.Values{"search": {want}, "page": {strconv.Itoa(page)}, "pageSize": {strconv.Itoa(pageSize)}}
		data, err := c.do(ctx, http.MethodGet, c.endpoint(q, "admin", "users"), nil)
		if err != nil {
			return nil, err
		}
		p := &userPage{}
		if err := decode(data, p); err != nil {
			return nil, err
		}
		for i := range p.Data {
			if p.Data[i].Username == want {
				return &p.Data[i], nil
			}
		}
		if len(p.Data) < pageSize || page*pageSize >= p.Count {
			return nil, ErrNotFound
		}
	}
}

// CreateUserInput describes a user to create. ID is optional; Umami assigns
// an id when it is empty.
type CreateUserInput struct {
	ID       string
	Username string
	Password string
	Role     string
}

// CreateUser creates a user (POST /api/users). Umami requires the role. It
// returns an error wrapping ErrUserExists when the username is taken, deleted
// users included.
func (c *Client) CreateUser(ctx context.Context, in CreateUserInput) (*User, error) {
	body := map[string]any{"username": in.Username, "password": in.Password, "role": in.Role}
	if in.ID != "" {
		if err := requireIDs(in.ID); err != nil {
			return nil, err
		}
		body["id"] = in.ID
	}
	data, err := c.do(ctx, http.MethodPost, c.endpoint(nil, "users"), body)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(apiErr.Message), "already exists") {
		return nil, fmt.Errorf("%w: %s", ErrUserExists, in.Username)
	}
	if err != nil {
		return nil, err
	}
	u := &User{}
	return u, decode(data, u)
}

// UpdateUserInput describes changes to a user. Nil fields are left alone.
// It deliberately has no password: the provider never changes the password
// of an existing user.
type UpdateUserInput struct {
	Username *string
	Role     *string
}

// UpdateUser changes a user's username or role (POST /api/users/:userId).
func (c *Client) UpdateUser(ctx context.Context, id string, in UpdateUserInput) error {
	if err := requireIDs(id); err != nil {
		return err
	}
	body := map[string]any{}
	if in.Username != nil {
		body["username"] = *in.Username
	}
	if in.Role != nil {
		body["role"] = *in.Role
	}
	_, err := c.do(ctx, http.MethodPost, c.endpoint(nil, "users", id), body)
	return err
}

// DeleteUser deletes a user (DELETE /api/users/:userId).
func (c *Client) DeleteUser(ctx context.Context, id string) error {
	if err := requireIDs(id); err != nil {
		return err
	}
	_, err := c.do(ctx, http.MethodDelete, c.endpoint(nil, "users", id), nil)
	if IsNotFound(err) {
		return nil
	}
	return err
}

// GetTeamUser returns a user's membership of a team
// (GET /api/teams/:teamId/users/:userId).
func (c *Client) GetTeamUser(ctx context.Context, teamID, userID string) (*TeamUser, error) {
	if err := requireIDs(teamID, userID); err != nil {
		return nil, err
	}
	data, err := c.do(ctx, http.MethodGet, c.endpoint(nil, "teams", teamID, "users", userID), nil)
	if err != nil {
		return nil, err
	}
	m := &TeamUser{}
	return m, decode(data, m)
}

// AddTeamUser adds a user to a team (POST /api/teams/:teamId/users).
func (c *Client) AddTeamUser(ctx context.Context, teamID, userID, role string) (*TeamUser, error) {
	if err := requireIDs(teamID, userID); err != nil {
		return nil, err
	}
	data, err := c.do(ctx, http.MethodPost, c.endpoint(nil, "teams", teamID, "users"), map[string]any{"userId": userID, "role": role})
	if err != nil {
		return nil, err
	}
	m := &TeamUser{}
	return m, decode(data, m)
}

// UpdateTeamUser changes a user's role in a team
// (POST /api/teams/:teamId/users/:userId).
func (c *Client) UpdateTeamUser(ctx context.Context, teamID, userID, role string) error {
	if err := requireIDs(teamID, userID); err != nil {
		return err
	}
	_, err := c.do(ctx, http.MethodPost, c.endpoint(nil, "teams", teamID, "users", userID), map[string]any{"role": role})
	return err
}

// RemoveTeamUser removes a user from a team
// (DELETE /api/teams/:teamId/users/:userId). Removing a membership that does
// not exist succeeds: Umami answers it with HTTP 400 "The User does not
// exists on this team.", which is treated as already removed.
func (c *Client) RemoveTeamUser(ctx context.Context, teamID, userID string) error {
	if err := requireIDs(teamID, userID); err != nil {
		return err
	}
	_, err := c.do(ctx, http.MethodDelete, c.endpoint(nil, "teams", teamID, "users", userID), nil)
	var apiErr *APIError
	if IsNotFound(err) || (errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(apiErr.Message), "does not exist")) {
		return nil
	}
	return err
}
