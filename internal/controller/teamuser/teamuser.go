// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package teamuser reconciles TeamUser managed resources with Umami team
// memberships.
package teamuser

import (
	"context"
	"strings"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devantler-tech/provider-umami/apis/v1alpha1"
	"github.com/devantler-tech/provider-umami/internal/clients/umami"
	"github.com/devantler-tech/provider-umami/internal/controller/reconciler"
)

const (
	errBadExternalName = "external name %q is not of the form <teamId>/<userId>"
	errImmutable       = "the membership is %s, but the spec names team %q and user %q; teamId and userId cannot change, so create a new TeamUser instead"
	errNoIdentity      = "cannot identify the membership: set spec.forProvider.teamId and userId (or their references), or the external name <teamId>/<userId>"
	errOwner           = "user %s is the team-owner of Umami team %s; the provider never adopts, changes or removes a team owner, so it leaves this membership alone. Point the TeamUser at another user, or set spec.managementPolicies to [Observe] and then delete the TeamUser"
	errGet             = "cannot get Umami team membership"
	errAdopt           = "cannot record the adopted membership in the external-name annotation"
	errCreate          = "cannot add the user to the Umami team"
	errUpdate          = "cannot update the user's Umami team role"
	errDelete          = "cannot remove the user from the Umami team"
)

// teamOwner is the Umami team role the provider never manages.
const teamOwner = "team-owner"

// SetupGated adds a controller that reconciles TeamUsers once their CRD
// exists.
func SetupGated(mgr ctrl.Manager, o controller.Options) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.TeamUserGroupKind,
		GVK:       v1alpha1.TeamUserGroupVersionKind,
		Object:    &v1alpha1.TeamUser{},
		List:      &v1alpha1.TeamUserList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.TeamUser](&reconciler.Connector[*v1alpha1.TeamUser]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				External: NewExternal,
			}),
			// A membership is identified by its team and user, which Observe
			// reads from the spec when the external name is missing, so a
			// create whose external name was not saved is found again
			// rather than lost.
			managed.WithDeterministicExternalName(true),
		},
	})
}

// NewExternal returns the external client of TeamUsers. kube records the
// external name of an adopted membership.
func NewExternal(c *umami.Client, kube client.Client) managed.TypedExternalClient[*v1alpha1.TeamUser] {
	return &external{client: c, kube: kube}
}

type external struct {
	client *umami.Client
	kube   client.Client
}

// ExternalName returns the external name of a membership.
func ExternalName(teamID, userID string) string {
	return teamID + "/" + userID
}

// identity returns the team and user of the membership: from the external
// name when it is set, otherwise from the spec.
func identity(cr *v1alpha1.TeamUser) (teamID, userID string, err error) {
	specTeam, specUser := ptr.Deref(cr.Spec.ForProvider.TeamID, ""), ptr.Deref(cr.Spec.ForProvider.UserID, "")
	name := meta.GetExternalName(cr)
	if name == "" {
		if specTeam == "" || specUser == "" {
			return "", "", errors.New(errNoIdentity)
		}
		return specTeam, specUser, nil
	}
	teamID, userID, ok := strings.Cut(name, "/")
	if !ok || teamID == "" || userID == "" || strings.Contains(userID, "/") {
		return "", "", errors.Errorf(errBadExternalName, name)
	}
	if !matches(specTeam, teamID) || !matches(specUser, userID) {
		return "", "", errors.Errorf(errImmutable, name, specTeam, specUser)
	}
	return teamID, userID, nil
}

// matches reports whether an id from the spec, if set, names the same object
// as an id from the external name. Umami ids are UUIDs, which ignore case.
func matches(spec, external string) bool {
	return spec == "" || strings.EqualFold(spec, external)
}

func (e *external) Observe(ctx context.Context, cr *v1alpha1.TeamUser) (managed.ExternalObservation, error) {
	teamID, userID, err := identity(cr)
	if err != nil {
		return managed.ExternalObservation{}, err
	}

	m, err := e.client.GetTeamUser(ctx, teamID, userID)
	if umami.IsNotFound(err) {
		cr.SetConditions(xpv2.Unavailable().WithMessage("Umami team membership not found"))
		return managed.ExternalObservation{}, nil
	}
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrap(err, errGet)
	}
	// Umami's API cannot assign team-owner, so changing or removing an owner
	// could leave the team without one. An error here stops the reconciler
	// before Update or Delete.
	if m.Role == teamOwner {
		return managed.ExternalObservation{}, errors.Errorf(errOwner, userID, teamID)
	}

	// An existing membership found through the spec is adopted. Its
	// external name is saved here, before the status is set because the
	// write refreshes the object: the reconciler saves a late
	// initialization only when the management policies include
	// LateInitialize, and would otherwise never record the adoption. The
	// patch carries the resource version read with the spec, so a
	// concurrent spec change makes it fail instead of saving a stale name;
	// the next reconcile reads the new spec.
	if meta.GetExternalName(cr) == "" {
		patch := client.MergeFromWithOptions(cr.DeepCopy(), client.MergeFromWithOptimisticLock{})
		meta.SetExternalName(cr, ExternalName(teamID, userID))
		if err := e.kube.Patch(ctx, cr, patch); err != nil {
			return managed.ExternalObservation{}, errors.Wrap(err, errAdopt)
		}
	}

	cr.Status.AtProvider = v1alpha1.TeamUserObservation{
		ID:        m.ID,
		TeamID:    m.TeamID,
		UserID:    m.UserID,
		Role:      m.Role,
		CreatedAt: m.CreatedAt,
	}
	cr.SetConditions(xpv2.Available())

	return managed.ExternalObservation{
		ResourceExists:   true,
		ResourceUpToDate: cr.Spec.ForProvider.Role == "" || cr.Spec.ForProvider.Role == m.Role,
	}, nil
}

func (e *external) Create(ctx context.Context, cr *v1alpha1.TeamUser) (managed.ExternalCreation, error) {
	teamID, userID, err := identity(cr)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	cr.SetConditions(xpv2.Creating())
	if _, err := e.client.AddTeamUser(ctx, teamID, userID, cr.Spec.ForProvider.Role); err != nil {
		return managed.ExternalCreation{}, errors.Wrap(err, errCreate)
	}
	meta.SetExternalName(cr, ExternalName(teamID, userID))
	return managed.ExternalCreation{}, nil
}

func (e *external) Update(ctx context.Context, cr *v1alpha1.TeamUser) (managed.ExternalUpdate, error) {
	teamID, userID, err := identity(cr)
	if err != nil {
		return managed.ExternalUpdate{}, err
	}
	err = e.client.UpdateTeamUser(ctx, teamID, userID, cr.Spec.ForProvider.Role)
	return managed.ExternalUpdate{}, errors.Wrap(err, errUpdate)
}

func (e *external) Delete(ctx context.Context, cr *v1alpha1.TeamUser) (managed.ExternalDelete, error) {
	teamID, userID, err := identity(cr)
	if err != nil {
		return managed.ExternalDelete{}, err
	}
	cr.SetConditions(xpv2.Deleting())
	err = e.client.RemoveTeamUser(ctx, teamID, userID)
	return managed.ExternalDelete{}, errors.Wrap(err, errDelete)
}

func (e *external) Disconnect(_ context.Context) error {
	return nil
}
