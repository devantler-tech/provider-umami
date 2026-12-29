// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package team

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devantler-tech/provider-umami/apis/v1alpha1"
	"github.com/devantler-tech/provider-umami/internal/clients/umami/umamitest"
	"github.com/devantler-tech/provider-umami/internal/controller/fixtures"
)

const (
	teamID   = "00000000-0000-4000-8000-0000000000aa"
	teamName = "Example"
)

func newExternal(t *testing.T) (*umamitest.Server, managed.TypedExternalClient[*v1alpha1.Team]) {
	t.Helper()
	s := umamitest.New(t)
	c := fixtures.AdminClient(t, s)
	return s, NewExternal(c, nil)
}

func team(externalName, name string) *v1alpha1.Team {
	cr := &v1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "example", Namespace: "default"}}
	cr.Spec.ForProvider.Name = name
	if externalName != "" {
		meta.SetExternalName(cr, externalName)
	}
	return cr
}

func TestObserve(t *testing.T) {
	current := managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true}
	cases := map[string]struct {
		cr      *v1alpha1.Team
		want    managed.ExternalObservation
		wantErr bool
	}{
		"NoExternalName": {
			cr:   team("", teamName),
			want: managed.ExternalObservation{},
		},
		"ExternalNameNotUUID": {
			cr:      team("example", teamName),
			wantErr: true,
		},
		"NotFound": {
			cr:   team("00000000-0000-4000-8000-0000000000ff", teamName),
			want: managed.ExternalObservation{},
		},
		"UpToDate": {
			cr:   team(teamID, teamName),
			want: current,
		},
		"NameDrift": {
			cr:   team(teamID, "Renamed"),
			want: managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: false},
		},
		"ObserveOnlyWithoutSpec": {
			cr:   team(teamID, ""),
			want: current,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s, e := newExternal(t)
			s.Teams[teamID] = &umamitest.Team{ID: teamID, Name: teamName, AccessCode: "team_code"}

			got, err := e.Observe(context.Background(), tc.cr)
			fixtures.CheckObservation(t, tc.want, got, err, tc.wantErr)
			if got.ResourceExists {
				want := v1alpha1.TeamObservation{ID: teamID, Name: teamName, CreatedAt: "2026-01-01T00:00:00.000Z"}
				if diff := cmp.Diff(want, tc.cr.Status.AtProvider); diff != "" {
					t.Errorf("status.atProvider (-want +got):\n%s", diff)
				}
				// The access code lets anyone who knows it join the team, so
				// it must not reach anything a reader of the resource sees.
				data, err := json.Marshal(tc.cr)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(data), "team_code") {
					t.Errorf("the resource holds the team access code: %s", data)
				}
			}
			if name == "NoExternalName" || name == "ExternalNameNotUUID" {
				if len(s.Requests) != 0 {
					t.Errorf("requests = %v, want none", s.Requests)
				}
			}
		})
	}
}

func TestCreate(t *testing.T) {
	s, e := newExternal(t)
	cr := team("", teamName)

	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	id := meta.GetExternalName(cr)
	created, ok := s.Teams[id]
	if !ok {
		t.Fatalf("external name %q is not the id of a team in Umami", id)
	}
	if created.Name != teamName {
		t.Errorf("team name = %q, want Example", created.Name)
	}

	obs, err := e.Observe(context.Background(), cr)
	if err != nil || !obs.ResourceExists || !obs.ResourceUpToDate {
		t.Errorf("Observe after Create = %+v, %v, want existing and up to date", obs, err)
	}
}

func TestUpdate(t *testing.T) {
	s, e := newExternal(t)
	s.Teams[teamID] = &umamitest.Team{ID: teamID, Name: teamName}
	cr := team(teamID, "Renamed")

	if _, err := e.Update(context.Background(), cr); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := s.Teams[teamID].Name; got != "Renamed" {
		t.Errorf("team name = %q, want Renamed", got)
	}
	obs, err := e.Observe(context.Background(), cr)
	if err != nil || !obs.ResourceUpToDate {
		t.Errorf("Observe after Update = %+v, %v, want up to date", obs, err)
	}
}

func TestDelete(t *testing.T) {
	s, e := newExternal(t)
	s.Teams[teamID] = &umamitest.Team{ID: teamID, Name: teamName}

	if _, err := e.Delete(context.Background(), team(teamID, teamName)); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := s.Teams[teamID]; ok {
		t.Error("team still exists after Delete")
	}
	if got := len(s.RequestsMatching(http.MethodDelete, "/api/teams/"+teamID)); got != 1 {
		t.Errorf("delete requests = %d, want 1", got)
	}
}

func TestObserveOnlyTeamDisappears(t *testing.T) {
	s, e := newExternal(t)
	cr := team(teamID, teamName)
	cr.SetManagementPolicies(xpv2.ManagementPolicies{xpv2.ManagementActionObserve})
	for _, present := range []bool{true, false, true} {
		if present {
			s.Teams[teamID] = &umamitest.Team{ID: teamID, Name: teamName}
		} else {
			delete(s.Teams, teamID)
		}
		obs, err := e.Observe(t.Context(), cr)
		if err != nil || obs.ResourceExists != present {
			t.Fatalf("present=%t: Observe returned %+v, %v", present, obs, err)
		}
		ready := cr.GetCondition(xpv2.TypeReady)
		if present && ready.Status != xpv2.Available().Status ||
			!present && (ready.Status != xpv2.Unavailable().Status || ready.Message == "") {
			t.Errorf("present=%t: Ready = %+v", present, ready)
		}
	}
}
