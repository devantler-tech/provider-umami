// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package user reconciles User managed resources with Umami logins.
package user

import (
	"context"
	"errors"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	xperrors "github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/uuid"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devantler-tech/provider-umami/apis/v1alpha1"
	"github.com/devantler-tech/provider-umami/internal/clients/umami"
	"github.com/devantler-tech/provider-umami/internal/controller/reconciler"
)

const (
	errNotUUID       = "external name %q is not an Umami user id (UUID)"
	errNoPasswordRef = "spec.forProvider.passwordSecretRef is required to create a user"
	errGetSecret     = "cannot get the password Secret"
	errEmptyPassword = "the password Secret %s has no value for key %q"
	errUserExists    = "Umami already has a user named %q with id %s; set the crossplane.io/external-name annotation to that id to adopt it"
	errGet           = "cannot get Umami user"
	errCreate        = "cannot create Umami user"
	errUpdate        = "cannot update Umami user"
	errDelete        = "cannot delete Umami user"
)

// SetupGated adds a controller that reconciles Users once their CRD exists.
func SetupGated(mgr ctrl.Manager, o controller.Options) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.UserGroupKind,
		GVK:       v1alpha1.UserGroupVersionKind,
		Object:    &v1alpha1.User{},
		List:      &v1alpha1.UserList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.User](&reconciler.Connector[*v1alpha1.User]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				External: NewExternal,
			}),
		},
	})
}

// NewExternal returns the external client of Users. It reads the initial
// password from the cluster through kube.
func NewExternal(c *umami.Client, kube client.Client) managed.TypedExternalClient[*v1alpha1.User] {
	return &external{client: c, kube: kube}
}

type external struct {
	client *umami.Client
	kube   client.Client
}

func (e *external) Observe(ctx context.Context, cr *v1alpha1.User) (managed.ExternalObservation, error) {
	id := meta.GetExternalName(cr)
	if id == "" {
		return managed.ExternalObservation{}, nil
	}
	if !umami.IsUUID(id) {
		return managed.ExternalObservation{}, xperrors.Errorf(errNotUUID, id)
	}

	u, err := e.client.GetUser(ctx, id)
	if umami.IsNotFound(err) {
		return managed.ExternalObservation{}, nil
	}
	if err != nil {
		return managed.ExternalObservation{}, xperrors.Wrap(err, errGet)
	}

	cr.Status.AtProvider = v1alpha1.UserObservation{
		ID:        u.ID,
		Username:  u.Username,
		Role:      u.Role,
		CreatedAt: u.CreatedAt,
	}
	cr.SetConditions(xpv2.Available())

	// The password is never compared: it belongs to the person who owns the
	// login once the user exists.
	return managed.ExternalObservation{
		ResourceExists:   true,
		ResourceUpToDate: diff(cr.Spec.ForProvider, u) == (umami.UpdateUserInput{}),
	}, nil
}

// diff returns the changes Update must make, comparing only the fields the
// spec sets. Umami stores usernames lowercased the way JavaScript does it.
func diff(p v1alpha1.UserParameters, u *umami.User) umami.UpdateUserInput {
	var in umami.UpdateUserInput
	if username := umami.NormalizeUsername(p.Username); username != "" && username != u.Username {
		in.Username = &username
	}
	if p.Role != "" && p.Role != u.Role {
		role := p.Role
		in.Role = &role
	}
	return in
}

func (e *external) password(ctx context.Context, cr *v1alpha1.User) (string, error) {
	ref := cr.Spec.ForProvider.PasswordSecretRef
	if ref == nil {
		return "", errors.New(errNoPasswordRef)
	}
	s := &corev1.Secret{}
	if err := e.kube.Get(ctx, types.NamespacedName{Namespace: cr.GetNamespace(), Name: ref.Name}, s); err != nil {
		return "", xperrors.Wrap(err, errGetSecret)
	}
	pw := s.Data[ref.Key]
	if len(pw) == 0 {
		return "", xperrors.Errorf(errEmptyPassword, ref.Name, ref.Key)
	}
	return string(pw), nil
}

// Create is the only place the password is read and sent to Umami.
func (e *external) Create(ctx context.Context, cr *v1alpha1.User) (managed.ExternalCreation, error) {
	pw, err := e.password(ctx, cr)
	if err != nil {
		return managed.ExternalCreation{}, err
	}
	cr.SetConditions(xpv2.Creating())

	// Without an external name the provider picks the id and records it
	// before the request: the managed reconciler saves the external name even
	// when Create fails, so a request that failed after Umami saved the user
	// is found by Observe on the retry.
	id := meta.GetExternalName(cr)
	if id == "" {
		id = uuid.NewString()
		meta.SetExternalName(cr, id)
	}

	p := cr.Spec.ForProvider
	_, err = e.client.CreateUser(ctx, umami.CreateUserInput{
		ID:       id,
		Username: p.Username,
		Password: pw,
		Role:     p.Role,
	})
	if errors.Is(err, umami.ErrUserExists) {
		if existing, ferr := e.client.FindUserByUsername(ctx, p.Username); ferr == nil {
			return managed.ExternalCreation{}, xperrors.Errorf(errUserExists, existing.Username, existing.ID)
		}
	}
	return managed.ExternalCreation{}, xperrors.Wrap(err, errCreate)
}

// Update changes the username and role only. umami.UpdateUserInput has no
// password field, so an existing user's password cannot be reset here.
func (e *external) Update(ctx context.Context, cr *v1alpha1.User) (managed.ExternalUpdate, error) {
	in := umami.UpdateUserInput{}
	if cr.Spec.ForProvider.Username != "" {
		username := umami.NormalizeUsername(cr.Spec.ForProvider.Username)
		in.Username = &username
	}
	if cr.Spec.ForProvider.Role != "" {
		role := cr.Spec.ForProvider.Role
		in.Role = &role
	}
	err := e.client.UpdateUser(ctx, meta.GetExternalName(cr), in)
	return managed.ExternalUpdate{}, xperrors.Wrap(err, errUpdate)
}

// Delete deletes the login in Umami, which is how a user is offboarded.
func (e *external) Delete(ctx context.Context, cr *v1alpha1.User) (managed.ExternalDelete, error) {
	cr.SetConditions(xpv2.Deleting())
	err := e.client.DeleteUser(ctx, meta.GetExternalName(cr))
	return managed.ExternalDelete{}, xperrors.Wrap(err, errDelete)
}

func (e *external) Disconnect(_ context.Context) error {
	return nil
}
