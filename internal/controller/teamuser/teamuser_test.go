// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package teamuser

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/devantler-tech/provider-umami/apis/v1alpha1"
	"github.com/devantler-tech/provider-umami/internal/clients/umami/umamitest"
	"github.com/devantler-tech/provider-umami/internal/controller/fixtures"
)

const (
	teamID   = "00000000-0000-4000-8000-0000000000aa"
	userID   = "00000000-0000-4000-8000-0000000000dd"
	memberID = "00000000-0000-4000-8000-0000000000ee"
)

var externalName = teamID + "/" + userID

// newExternal starts a fake Umami and returns an external client whose
// Kubernetes client holds objs.
func newExternal(t *testing.T, objs ...client.Object) (*umamitest.Server, managed.TypedExternalClient[*v1alpha1.TeamUser]) {
	t.Helper()
	_, s, e := newExternalWithKube(t, objs...)
	return s, e
}

func newExternalWithKube(t *testing.T, objs ...client.Object) (client.Client, *umamitest.Server, managed.TypedExternalClient[*v1alpha1.TeamUser]) {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
	s := umamitest.New(t)
	s.Teams[teamID] = &umamitest.Team{ID: teamID, Name: "Example"}
	s.Users[userID] = &umamitest.User{ID: userID, Username: "customer", Password: "initial-placeholder", Role: "view-only"}
	c := fixtures.AdminClient(t, s)
	return kube, s, NewExternal(c, kube)
}

func seed(s *umamitest.Server, role string) {
	s.Members[teamID+"/"+userID] = &umamitest.Member{ID: memberID, TeamID: teamID, UserID: userID, Role: role}
}

func teamUser(externalName string, opts ...func(*v1alpha1.TeamUserParameters)) *v1alpha1.TeamUser {
	cr := &v1alpha1.TeamUser{ObjectMeta: metav1.ObjectMeta{Name: "customer", Namespace: "default"}}
	cr.Spec.ForProvider = v1alpha1.TeamUserParameters{TeamID: ptr.To(teamID), UserID: ptr.To(userID), Role: "team-view-only"}
	for _, o := range opts {
		o(&cr.Spec.ForProvider)
	}
	if externalName != "" {
		meta.SetExternalName(cr, externalName)
	}
	return cr
}

func TestObserve(t *testing.T) {
	other := "00000000-0000-4000-8000-0000000000ff"
	cases := map[string]struct {
		cr           *v1alpha1.TeamUser
		member       bool
		want         managed.ExternalObservation
		wantErr      bool
		wantExternal string
	}{
		"NoIdentity": {
			cr:      teamUser("", func(p *v1alpha1.TeamUserParameters) { p.UserID = nil }),
			wantErr: true,
		},
		"BadExternalName": {
			cr:      teamUser(teamID),
			wantErr: true,
		},
		"ExternalNameDisagreesWithSpec": {
			cr:      teamUser(teamID + "/" + other),
			member:  true,
			wantErr: true,
		},
		"NotFound": {
			cr:   teamUser(""),
			want: managed.ExternalObservation{},
		},
		"AdoptsExistingMembership": {
			cr:           teamUser(""),
			member:       true,
			want:         managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
			wantExternal: externalName,
		},
		"UpToDate": {
			cr:           teamUser(externalName),
			member:       true,
			want:         managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
			wantExternal: externalName,
		},
		"RoleDrift": {
			cr:           teamUser(externalName, func(p *v1alpha1.TeamUserParameters) { p.Role = "team-member" }),
			member:       true,
			want:         managed.ExternalObservation{ResourceExists: true},
			wantExternal: externalName,
		},
		"ObserveOnlyWithoutSpec": {
			cr:           teamUser(externalName, func(p *v1alpha1.TeamUserParameters) { *p = v1alpha1.TeamUserParameters{} }),
			member:       true,
			want:         managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
			wantExternal: externalName,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s, e := newExternal(t, tc.cr)
			if tc.member {
				seed(s, "team-view-only")
			}

			got, err := e.Observe(context.Background(), tc.cr)
			fixtures.CheckObservation(t, tc.want, got, err, tc.wantErr)
			if tc.wantExternal != "" && meta.GetExternalName(tc.cr) != tc.wantExternal {
				t.Errorf("external name = %q, want %q", meta.GetExternalName(tc.cr), tc.wantExternal)
			}
			if got.ResourceExists {
				want := v1alpha1.TeamUserObservation{ID: memberID, TeamID: teamID, UserID: userID, Role: "team-view-only", CreatedAt: "2026-01-01T00:00:00.000Z"}
				if diff := cmp.Diff(want, tc.cr.Status.AtProvider); diff != "" {
					t.Errorf("status.atProvider (-want +got):\n%s", diff)
				}
			}
		})
	}
}

func TestCreate(t *testing.T) {
	s, e := newExternal(t)
	cr := teamUser("")

	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := meta.GetExternalName(cr); got != externalName {
		t.Errorf("external name = %q, want %q", got, externalName)
	}
	m, ok := s.Members[teamID+"/"+userID]
	if !ok || m.Role != "team-view-only" {
		t.Fatalf("membership = %+v, want team-view-only", m)
	}
	obs, err := e.Observe(context.Background(), cr)
	if err != nil || !obs.ResourceUpToDate || obs.ResourceLateInitialized {
		t.Errorf("Observe after Create = %+v, %v, want up to date", obs, err)
	}
}

func TestUpdate(t *testing.T) {
	s, e := newExternal(t)
	seed(s, "team-view-only")
	cr := teamUser(externalName, func(p *v1alpha1.TeamUserParameters) { p.Role = "team-manager" })

	if _, err := e.Update(context.Background(), cr); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := s.Members[teamID+"/"+userID].Role; got != "team-manager" {
		t.Errorf("role = %q, want team-manager", got)
	}
}

func TestDelete(t *testing.T) {
	s, e := newExternal(t)
	seed(s, "team-view-only")

	if _, err := e.Delete(context.Background(), teamUser(externalName)); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := s.Members[teamID+"/"+userID]; ok {
		t.Error("membership still exists after Delete")
	}
	if _, ok := s.Users[userID]; !ok {
		t.Error("Delete removed the user, want only the membership removed")
	}
	if got := len(s.RequestsMatching(http.MethodDelete, "/api/teams/"+teamID+"/users/"+userID)); got != 1 {
		t.Errorf("delete requests = %d, want 1", got)
	}
}

// TestOwnerIsNeverManaged proves that Observe refuses a team-owner
// membership, which stops the reconciler before it could adopt, demote or
// remove the team's owner.
func TestOwnerIsNeverManaged(t *testing.T) {
	cases := map[string]*v1alpha1.TeamUser{
		"AdoptedThroughSpec": teamUser(""),
		"ExternalName":       teamUser(externalName),
		"RoleDiffers":        teamUser(externalName, func(p *v1alpha1.TeamUserParameters) { p.Role = "team-manager" }),
		"ObserveOnly":        teamUser(externalName, func(p *v1alpha1.TeamUserParameters) { *p = v1alpha1.TeamUserParameters{} }),
	}
	for name, cr := range cases {
		t.Run(name, func(t *testing.T) {
			s, e := newExternal(t, cr)
			seed(s, "team-owner")
			before := meta.GetExternalName(cr)

			obs, err := e.Observe(context.Background(), cr)
			if err == nil || !strings.Contains(err.Error(), "team-owner") {
				t.Fatalf("Observe of a team owner = %+v, %v, want an error naming team-owner", obs, err)
			}
			// Namespaced managed resources have no deletionPolicy, so the way
			// out must name the field they do have.
			if !strings.Contains(err.Error(), "spec.managementPolicies") || strings.Contains(err.Error(), "deletionPolicy") {
				t.Errorf("Observe error = %q, want it to point at spec.managementPolicies", err)
			}
			if got := meta.GetExternalName(cr); got != before {
				t.Errorf("external name = %q, want it left at %q: an owner must not be adopted", got, before)
			}
			if m := s.Members[teamID+"/"+userID]; m.Role != "team-owner" {
				t.Errorf("owner membership changed to %+v", m)
			}
		})
	}
}

// TestAdoptionIsSaved proves that Observe saves the external name of a
// membership it adopts through the spec. The managed reconciler saves a late
// initialization only when the management policies include LateInitialize,
// so under [Observe, Delete] the adoption would otherwise never be recorded.
func TestAdoptionIsSaved(t *testing.T) {
	cr := teamUser("")
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve, xpv2.ManagementActionDelete})
	kube, s, e := newExternalWithKube(t, cr)
	seed(s, "team-view-only")

	obs, err := e.Observe(context.Background(), cr)
	if err != nil || !obs.ResourceExists {
		t.Fatalf("Observe = %+v, %v, want the membership found", obs, err)
	}
	checkSavedExternalName(t, kube, cr, externalName)
	if cr.Status.AtProvider.ID != memberID {
		t.Errorf("status.atProvider = %+v, want it set after the save", cr.Status.AtProvider)
	}
}

// A spec changed after Observe read the object must not be saved with the
// external name derived from the old spec: the adoption patch carries the
// resource version it read, so it conflicts and the next reconcile re-reads.
func TestAdoptionConflictsWithAConcurrentChange(t *testing.T) {
	cr := teamUser("")
	kube, s, e := newExternalWithKube(t, cr)
	seed(s, "team-view-only")

	// Someone else updates the stored object after cr was read.
	stored := &v1alpha1.TeamUser{}
	if err := kube.Get(context.Background(), client.ObjectKeyFromObject(cr), stored); err != nil {
		t.Fatal(err)
	}
	meta.AddAnnotations(stored, map[string]string{"example.com/touched": "true"})
	if err := kube.Update(context.Background(), stored); err != nil {
		t.Fatal(err)
	}

	if _, err := e.Observe(context.Background(), cr); err == nil {
		t.Fatal("Observe saved an external name over a newer object, want a conflict")
	}
	checkSavedExternalName(t, kube, cr, "")
}

func checkSavedExternalName(t *testing.T, kube client.Client, cr *v1alpha1.TeamUser, want string) {
	t.Helper()
	saved := &v1alpha1.TeamUser{}
	if err := kube.Get(context.Background(), client.ObjectKeyFromObject(cr), saved); err != nil {
		t.Fatal(err)
	}
	if got := meta.GetExternalName(saved); got != want {
		t.Errorf("saved external name = %q, want %q", got, want)
	}
}

func TestObserveOnlyMembershipDisappears(t *testing.T) {
	s, e := newExternal(t)
	cr := teamUser(externalName)
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve})
	seed(s, cr.Spec.ForProvider.Role)
	if _, err := e.Observe(t.Context(), cr); err != nil {
		t.Fatal(err)
	}
	delete(s.Members, externalName)
	obs, err := e.Observe(t.Context(), cr)
	if err != nil || obs.ResourceExists {
		t.Fatalf("missing membership: Observe returned %+v, %v", obs, err)
	}
	if ready := cr.GetCondition(xpv2.TypeReady); ready.Status != xpv2.Unavailable().Status || ready.Message == "" {
		t.Errorf("missing membership: Ready = %+v", ready)
	}
}
