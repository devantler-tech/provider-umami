// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package team reconciles Team managed resources with Umami teams.
package team

import (
	"context"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devantler-tech/provider-umami/apis/v1alpha1"
	"github.com/devantler-tech/provider-umami/internal/clients/umami"
	"github.com/devantler-tech/provider-umami/internal/controller/reconciler"
)

const (
	errNotUUID = "external name %q is not an Umami team id (UUID)"
	errGet     = "cannot get Umami team"
	errCreate  = "cannot create Umami team"
	errUpdate  = "cannot update Umami team"
	errDelete  = "cannot delete Umami team"
)

// SetupGated adds a controller that reconciles Teams once their CRD exists.
func SetupGated(mgr ctrl.Manager, o controller.Options) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.TeamGroupKind,
		GVK:       v1alpha1.TeamGroupVersionKind,
		Object:    &v1alpha1.Team{},
		List:      &v1alpha1.TeamList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.Team](&reconciler.Connector[*v1alpha1.Team]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				External: NewExternal,
			}),
		},
	})
}

// NewExternal returns the external client of Teams.
func NewExternal(c *umami.Client, _ client.Client) managed.TypedExternalClient[*v1alpha1.Team] {
	return &external{client: c}
}

type external struct {
	client *umami.Client
}

func (e *external) Observe(ctx context.Context, cr *v1alpha1.Team) (managed.ExternalObservation, error) {
	id := meta.GetExternalName(cr)
	if id == "" {
		return managed.ExternalObservation{}, nil
	}
	if !umami.IsUUID(id) {
		return managed.ExternalObservation{}, errors.Errorf(errNotUUID, id)
	}

	t, err := e.client.GetTeam(ctx, id)
	if umami.IsNotFound(err) {
		return managed.ExternalObservation{}, nil
	}
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrap(err, errGet)
	}

	cr.Status.AtProvider = v1alpha1.TeamObservation{
		ID:        t.ID,
		Name:      t.Name,
		CreatedAt: t.CreatedAt,
	}
	cr.SetConditions(xpv2.Available())

	return managed.ExternalObservation{
		ResourceExists:   true,
		ResourceUpToDate: upToDate(cr.Spec.ForProvider, t),
	}, nil
}

// upToDate compares only the fields the spec sets.
func upToDate(p v1alpha1.TeamParameters, t *umami.Team) bool {
	return p.Name == "" || p.Name == t.Name
}

func (e *external) Create(ctx context.Context, cr *v1alpha1.Team) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	t, err := e.client.CreateTeam(ctx, cr.Spec.ForProvider.Name)
	if err != nil {
		return managed.ExternalCreation{}, errors.Wrap(err, errCreate)
	}
	meta.SetExternalName(cr, t.ID)
	return managed.ExternalCreation{}, nil
}

func (e *external) Update(ctx context.Context, cr *v1alpha1.Team) (managed.ExternalUpdate, error) {
	err := e.client.UpdateTeam(ctx, meta.GetExternalName(cr), cr.Spec.ForProvider.Name)
	return managed.ExternalUpdate{}, errors.Wrap(err, errUpdate)
}

func (e *external) Delete(ctx context.Context, cr *v1alpha1.Team) (managed.ExternalDelete, error) {
	cr.SetConditions(xpv2.Deleting())
	err := e.client.DeleteTeam(ctx, meta.GetExternalName(cr))
	return managed.ExternalDelete{}, errors.Wrap(err, errDelete)
}

func (e *external) Disconnect(_ context.Context) error {
	return nil
}
