// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package controllertest contains fixtures shared by the Umami controller tests.
package controllertest

import (
	"context"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	"github.com/google/go-cmp/cmp"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/devantler-tech/provider-umami/internal/clients/umami"
	"github.com/devantler-tech/provider-umami/internal/clients/umami/umamitest"
)

// AdminClient connects to the fake Umami server with its isolated token cache.
func AdminClient(t *testing.T, server *umamitest.Server) *umami.Client {
	t.Helper()
	creds := umami.Credentials{URL: server.URL, Username: umamitest.AdminUsername, Password: umamitest.AdminPassword}
	c, err := umami.New(creds, umami.WithTokenCache(umami.NewTokenCache()))
	if err != nil {
		t.Fatalf("umami.New: %v", err)
	}
	return c
}

// CheckObservation checks the error and result of observing a resource.
func CheckObservation(t *testing.T, want, got managed.ExternalObservation, err error, wantErr bool) {
	t.Helper()
	if (err != nil) != wantErr {
		t.Fatalf("Observe error = %v, wantErr %v", err, wantErr)
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("Observe (-want +got):\n%s", diff)
	}
}

// Create requires successful creation of a managed resource.
func Create[T resource.Managed](t *testing.T, external managed.TypedExternalClient[T], cr T) {
	t.Helper()
	if _, err := external.Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
}

// GeneratedID requires a provider-chosen UUID and returns it for further checks.
func GeneratedID(t *testing.T, cr metav1.Object) string {
	t.Helper()
	id := meta.GetExternalName(cr)
	if !umami.IsUUID(id) {
		t.Fatalf("external name = %q, want the id the provider picked", id)
	}
	return id
}
