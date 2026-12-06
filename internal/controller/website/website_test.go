// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package website

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/devantler-tech/provider-umami/apis/v1alpha1"
	"github.com/devantler-tech/provider-umami/internal/clients/umami"
	"github.com/devantler-tech/provider-umami/internal/clients/umami/umamitest"
)

const (
	teamA     = "00000000-0000-4000-8000-0000000000aa"
	teamB     = "00000000-0000-4000-8000-0000000000bb"
	websiteID = "00000000-0000-4000-8000-0000000000cc"
)

func newExternal(t *testing.T) (*umamitest.Server, managed.TypedExternalClient[*v1alpha1.Website]) {
	t.Helper()
	s := umamitest.New(t)
	s.Teams[teamA] = &umamitest.Team{ID: teamA, Name: "A"}
	s.Teams[teamB] = &umamitest.Team{ID: teamB, Name: "B"}
	c, err := umami.New(umami.Credentials{URL: s.URL, Username: umamitest.AdminUsername, Password: umamitest.AdminPassword}, umami.WithTokenCache(umami.NewTokenCache()))
	if err != nil {
		t.Fatalf("umami.New: %v", err)
	}
	return s, NewExternal(c, nil)
}

func seed(s *umamitest.Server, shares ...string) {
	s.Websites[websiteID] = &umamitest.Website{ID: websiteID, Name: "Example", Domain: "example.com", TeamID: teamA, Shares: shares}
}

type params func(*v1alpha1.WebsiteParameters)

func website(externalName string, opts ...params) *v1alpha1.Website {
	cr := &v1alpha1.Website{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "default"}}
	cr.Spec.ForProvider = v1alpha1.WebsiteParameters{Name: "Example", Domain: "example.com", TeamID: ptr.To(teamA)}
	for _, o := range opts {
		o(&cr.Spec.ForProvider)
	}
	if externalName != "" {
		meta.SetExternalName(cr, externalName)
	}
	return cr
}

// reconcile runs Observe and, when the website exists but differs, Update,
// as the managed reconciler does. It returns the first observation.
func reconcile(t *testing.T, e managed.TypedExternalClient[*v1alpha1.Website], cr *v1alpha1.Website) managed.ExternalObservation {
	t.Helper()
	obs, err := e.Observe(context.Background(), cr)
	if err != nil {
		t.Fatalf("Observe: %v", err)
	}
	if obs.ResourceExists && !obs.ResourceUpToDate {
		if _, err := e.Update(context.Background(), cr); err != nil {
			t.Fatalf("Update: %v", err)
		}
		again, err := e.Observe(context.Background(), cr)
		if err != nil || !again.ResourceUpToDate {
			t.Fatalf("Observe after Update = %+v, %v, want up to date", again, err)
		}
	}
	return obs
}

func TestObserve(t *testing.T) {
	cases := map[string]struct {
		cr      *v1alpha1.Website
		shares  []string
		want    managed.ExternalObservation
		wantErr bool
	}{
		"NoExternalName": {
			cr:   website(""),
			want: managed.ExternalObservation{},
		},
		"ExternalNameNotUUID": {
			cr:      website("example"),
			wantErr: true,
		},
		"NotFound": {
			cr:   website("00000000-0000-4000-8000-0000000000ff"),
			want: managed.ExternalObservation{},
		},
		"UpToDate": {
			cr:   website(websiteID),
			want: managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
		},
		"UpToDateDespiteSpaceAndCase": {
			cr: website(websiteID, func(p *v1alpha1.WebsiteParameters) {
				p.Name, p.Domain, p.TeamID = " Example ", " example.com", ptr.To("00000000-0000-4000-8000-0000000000AA")
			}),
			want: managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
		},
		"NameDrift": {
			cr:   website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.Name = "Renamed" }),
			want: managed.ExternalObservation{ResourceExists: true},
		},
		"DomainDrift": {
			cr:   website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.Domain = "example.org" }),
			want: managed.ExternalObservation{ResourceExists: true},
		},
		"TeamDrift": {
			cr:   website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.TeamID = ptr.To(teamB) }),
			want: managed.ExternalObservation{ResourceExists: true},
		},
		"ShareDrift": {
			cr:     website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.ShareID = ptr.To("new-share") }),
			shares: []string{"old-share"},
			want:   managed.ExternalObservation{ResourceExists: true},
		},
		"ShareLeftAloneWhenUnset": {
			cr:     website(websiteID),
			shares: []string{"old-share"},
			want:   managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
		},
		// Umami reports only the newest share link, so an older one is found
		// only by listing them all.
		"StrayOlderShare": {
			cr:     website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.ShareID = ptr.To("current") }),
			shares: []string{"legacy", "current"},
			want:   managed.ExternalObservation{ResourceExists: true},
		},
		"StrayOlderShareLeftAloneWhenUnset": {
			cr:     website(websiteID),
			shares: []string{"legacy", "current"},
			want:   managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
		},
		"ObserveOnlyWithoutSpec": {
			cr:   website(websiteID, func(p *v1alpha1.WebsiteParameters) { *p = v1alpha1.WebsiteParameters{} }),
			want: managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s, e := newExternal(t)
			seed(s, tc.shares...)

			got, err := e.Observe(context.Background(), tc.cr)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Observe error = %v, wantErr %v", err, tc.wantErr)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Observe (-want +got):\n%s", diff)
			}
			if got.ResourceExists && tc.cr.Status.AtProvider.ID != websiteID {
				t.Errorf("status.atProvider.id = %q, want %q", tc.cr.Status.AtProvider.ID, websiteID)
			}
		})
	}
}

func TestCreateWithExternalName(t *testing.T) {
	s, e := newExternal(t)
	// The tracking snippet already uses this id, so the website must be
	// created with exactly this id.
	cr := website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.ShareID = ptr.To("share") })

	obs, err := e.Observe(context.Background(), cr)
	if err != nil || obs.ResourceExists {
		t.Fatalf("Observe before Create = %+v, %v, want not existing", obs, err)
	}
	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := meta.GetExternalName(cr); got != websiteID {
		t.Errorf("external name = %q, want %q", got, websiteID)
	}
	// The share link is not part of the create: the next reconcile adds it.
	if body := s.RequestsMatching(http.MethodPost, "/api/websites")[0].Body; body["shareId"] != nil {
		t.Errorf("create body sent shareId %v, want it left to Update", body["shareId"])
	}
	reconcile(t, e, cr)
	w, ok := s.Websites[websiteID]
	if !ok {
		t.Fatalf("no website with id %s in Umami", websiteID)
	}
	want := umamitest.Website{ID: websiteID, Name: "Example", Domain: "example.com", TeamID: teamA, Shares: []string{"share"}}
	if diff := cmp.Diff(want, *w); diff != "" {
		t.Errorf("website (-want +got):\n%s", diff)
	}
}

func TestCreateWithoutExternalName(t *testing.T) {
	s, e := newExternal(t)
	cr := website("")

	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	id := meta.GetExternalName(cr)
	if !umami.IsUUID(id) {
		t.Fatalf("external name = %q, want the id the provider picked", id)
	}
	if _, ok := s.Websites[id]; !ok {
		t.Fatalf("external name %q is not the id of a website in Umami", id)
	}
	if body := s.RequestsMatching(http.MethodPost, "/api/websites")[0].Body; body["id"] != id {
		t.Errorf("create body sent id %v, want the external name %s", body["id"], id)
	}
}

// converge runs up to n reconciles the way the managed reconciler does:
// Observe, then Create or Update. A failed Create keeps the external name it
// recorded, because the reconciler saves it even when Create fails. It
// returns the last error, or nil once the website is up to date.
func converge(e managed.TypedExternalClient[*v1alpha1.Website], cr *v1alpha1.Website, n int) error {
	ctx := context.Background()
	var last error
	for range n {
		obs, err := e.Observe(ctx, cr)
		switch {
		case err != nil:
			last = err
		case !obs.ResourceExists:
			_, last = e.Create(ctx, cr)
		case !obs.ResourceUpToDate:
			_, last = e.Update(ctx, cr)
		default:
			return nil
		}
	}
	return last
}

// TestCreateFailureAfterSaveIsFoundOnRetry proves that a create which fails
// after Umami saved the website, such as a timeout, is found on the retry
// instead of creating a second website.
func TestCreateFailureAfterSaveIsFoundOnRetry(t *testing.T) {
	s, e := newExternal(t)
	s.FailNextCreateAfterSave = true
	cr := website("")

	if err := converge(e, cr, 3); err != nil {
		t.Fatalf("reconciles did not converge: %v", err)
	}
	if len(s.Websites) != 1 {
		t.Fatalf("websites = %d, want 1: the retry created a duplicate", len(s.Websites))
	}
	if _, ok := s.Websites[meta.GetExternalName(cr)]; !ok {
		t.Errorf("external name %q is not the website's id", meta.GetExternalName(cr))
	}
}

// TestCreateWithTakenShareMakesOneWebsite covers Umami saving a website
// before its share link: a taken share slug must surface as an error on the
// website, not as a new website on every retry.
func TestCreateWithTakenShareMakesOneWebsite(t *testing.T) {
	s, e := newExternal(t)
	seed(s, "taken")
	cr := website("", func(p *v1alpha1.WebsiteParameters) { p.ShareID = ptr.To("taken") })

	err := converge(e, cr, 3)
	if err == nil || !strings.Contains(err.Error(), "That share ID is already taken.") {
		t.Errorf("reconciles error = %v, want the taken share slug", err)
	}
	if len(s.Websites) != 2 {
		t.Fatalf("websites = %d, want 2 (the seeded one and this one)", len(s.Websites))
	}
	if w, ok := s.Websites[meta.GetExternalName(cr)]; !ok || len(w.Shares) != 0 {
		t.Errorf("website = %+v, want it created once without a share", w)
	}
}

func TestCreateWithoutTeam(t *testing.T) {
	s, e := newExternal(t)
	cr := website("", func(p *v1alpha1.WebsiteParameters) { p.TeamID = nil })

	if _, err := e.Create(context.Background(), cr); err == nil {
		t.Fatal("Create without a team succeeded, want an error")
	}
	if len(s.RequestsMatching(http.MethodPost, "/api/websites")) != 0 {
		t.Error("Create without a team sent a request")
	}
}

func TestUpdateNameAndDomain(t *testing.T) {
	s, e := newExternal(t)
	seed(s)
	cr := website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.Name, p.Domain = "Renamed", "example.org" })

	reconcile(t, e, cr)
	if w := s.Websites[websiteID]; w.Name != "Renamed" || w.Domain != "example.org" {
		t.Errorf("website = %+v, want Renamed at example.org", w)
	}
	if got := len(s.RequestsMatching(http.MethodPost, "/api/websites/"+websiteID+"/transfer")); got != 0 {
		t.Errorf("transfers = %d, want none", got)
	}
}

func TestUpdateTransfersToTeam(t *testing.T) {
	s, e := newExternal(t)
	seed(s, "share")
	cr := website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.TeamID = ptr.To(teamB) })

	reconcile(t, e, cr)
	transfers := s.RequestsMatching(http.MethodPost, "/api/websites/"+websiteID+"/transfer")
	if len(transfers) != 1 || transfers[0].Body["teamId"] != teamB {
		t.Fatalf("transfers = %+v, want one to %s", transfers, teamB)
	}
	if w := s.Websites[websiteID]; w.TeamID != teamB || w.UserID != "" {
		t.Errorf("website owner = team %q user %q, want team %s", w.TeamID, w.UserID, teamB)
	}
	if got := s.Websites[websiteID].Shares; len(got) != 1 {
		t.Errorf("shares = %v, want the share left alone", got)
	}
}

func TestUpdateReplacesShare(t *testing.T) {
	s, e := newExternal(t)
	seed(s, "first", "second")
	cr := website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.ShareID = ptr.To("third") })

	reconcile(t, e, cr)
	// The old share links are removed rather than left working.
	if diff := cmp.Diff([]string{"third"}, s.Websites[websiteID].Shares); diff != "" {
		t.Errorf("shares (-want +got):\n%s", diff)
	}
}

// TestUpdateRemovesStrayShares proves that an adopted website whose newest
// share link matches the spec loses its older links, which Umami does not
// report on the website itself.
func TestUpdateRemovesStrayShares(t *testing.T) {
	s, e := newExternal(t)
	seed(s, "legacy", "current")
	cr := website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.ShareID = ptr.To("current") })

	if obs := reconcile(t, e, cr); obs.ResourceUpToDate {
		t.Fatalf("Observe = %+v, want the older share link reported as drift", obs)
	}
	if diff := cmp.Diff([]string{"current"}, s.Websites[websiteID].Shares); diff != "" {
		t.Errorf("shares (-want +got):\n%s", diff)
	}
}

func TestUpdateRemovesShare(t *testing.T) {
	s, e := newExternal(t)
	seed(s, "first")
	cr := website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.ShareID = ptr.To("") })

	reconcile(t, e, cr)
	if got := s.Websites[websiteID].Shares; len(got) != 0 {
		t.Errorf("shares = %v, want none", got)
	}
}

func TestUpToDateMakesNoChanges(t *testing.T) {
	s, e := newExternal(t)
	seed(s, "share")
	s.ResetRequests()

	obs := reconcile(t, e, website(websiteID, func(p *v1alpha1.WebsiteParameters) { p.ShareID = ptr.To("share") }))
	if !obs.ResourceUpToDate {
		t.Errorf("Observe = %+v, want up to date", obs)
	}
	for _, r := range s.Requests {
		if r.Method != http.MethodGet && r.Path != "/api/auth/login" {
			t.Errorf("unexpected request %s %s", r.Method, r.Path)
		}
	}
}

func TestDelete(t *testing.T) {
	s, e := newExternal(t)
	seed(s)

	if _, err := e.Delete(context.Background(), website(websiteID)); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := s.Websites[websiteID]; ok {
		t.Error("website still exists after Delete")
	}
}
