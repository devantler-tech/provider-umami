// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package user

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/go-cmp/cmp"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/devantler-tech/provider-umami/apis/v1alpha1"
	"github.com/devantler-tech/provider-umami/internal/clients/umami"
	"github.com/devantler-tech/provider-umami/internal/clients/umami/umamitest"
)

const (
	namespace     = "analytics"
	userID        = "00000000-0000-4000-8000-0000000000dd"
	password      = "initial-placeholder"
	testUsername  = "customer"
	testSecretKey = "password"
)

func newExternal(t *testing.T, objs ...client.Object) (*umamitest.Server, client.Client, managed.TypedExternalClient[*v1alpha1.User]) {
	t.Helper()
	s := umamitest.New(t)
	c, err := umami.New(umami.Credentials{URL: s.URL, Username: umamitest.AdminUsername, Password: umamitest.AdminPassword}, umami.WithTokenCache(umami.NewTokenCache()))
	if err != nil {
		t.Fatalf("umami.New: %v", err)
	}
	kube := fake.NewClientBuilder().WithObjects(objs...).Build()
	return s, kube, NewExternal(c, kube)
}

func secret(ns string, data map[string]string) *corev1.Secret {
	s := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "customer-password", Namespace: ns}, Data: map[string][]byte{}}
	for k, v := range data {
		s.Data[k] = []byte(v)
	}
	return s
}

func user(externalName string, opts ...func(*v1alpha1.UserParameters)) *v1alpha1.User {
	cr := &v1alpha1.User{ObjectMeta: metav1.ObjectMeta{Name: testUsername, Namespace: namespace}}
	cr.Spec.ForProvider = v1alpha1.UserParameters{
		Username: testUsername,
		Role:     "view-only",
		PasswordSecretRef: &xpv2.LocalSecretKeySelector{
			LocalSecretReference: xpv2.LocalSecretReference{Name: "customer-password"},
			Key:                  testSecretKey,
		},
	}
	for _, o := range opts {
		o(&cr.Spec.ForProvider)
	}
	if externalName != "" {
		meta.SetExternalName(cr, externalName)
	}
	return cr
}

func seed(s *umamitest.Server) {
	s.Users[userID] = &umamitest.User{ID: userID, Username: testUsername, Password: password, Role: "view-only"}
}

func TestObserve(t *testing.T) {
	cases := map[string]struct {
		cr      *v1alpha1.User
		want    managed.ExternalObservation
		wantErr bool
	}{
		"NoExternalName": {
			cr:   user(""),
			want: managed.ExternalObservation{},
		},
		"ExternalNameNotUUID": {
			cr:      user(testUsername),
			wantErr: true,
		},
		"NotFound": {
			cr:   user("00000000-0000-4000-8000-0000000000ff"),
			want: managed.ExternalObservation{},
		},
		"UpToDate": {
			cr:   user(userID),
			want: managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
		},
		"UpToDateDespiteCase": {
			cr:   user(userID, func(p *v1alpha1.UserParameters) { p.Username = "Customer" }),
			want: managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
		},
		"RoleDrift": {
			cr:   user(userID, func(p *v1alpha1.UserParameters) { p.Role = "user" }),
			want: managed.ExternalObservation{ResourceExists: true},
		},
		"UsernameDrift": {
			cr:   user(userID, func(p *v1alpha1.UserParameters) { p.Username = "client" }),
			want: managed.ExternalObservation{ResourceExists: true},
		},
		"ObserveOnlyWithoutSpec": {
			cr:   user(userID, func(p *v1alpha1.UserParameters) { *p = v1alpha1.UserParameters{} }),
			want: managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: true},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s, _, e := newExternal(t)
			seed(s)

			got, err := e.Observe(context.Background(), tc.cr)
			if (err != nil) != tc.wantErr {
				t.Fatalf("Observe error = %v, wantErr %v", err, tc.wantErr)
			}
			if diff := cmp.Diff(tc.want, got); diff != "" {
				t.Errorf("Observe (-want +got):\n%s", diff)
			}
			if got.ResourceExists {
				want := v1alpha1.UserObservation{ID: userID, Username: testUsername, Role: "view-only", CreatedAt: "2026-01-01T00:00:00.000Z"}
				if diff := cmp.Diff(want, tc.cr.Status.AtProvider); diff != "" {
					t.Errorf("status.atProvider (-want +got):\n%s", diff)
				}
			}
		})
	}
}

func TestCreateWithExternalName(t *testing.T) {
	s, _, e := newExternal(t, secret(namespace, map[string]string{testSecretKey: password}))
	cr := user(userID)

	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if got := meta.GetExternalName(cr); got != userID {
		t.Errorf("external name = %q, want %q", got, userID)
	}
	want := umamitest.User{ID: userID, Username: testUsername, Password: password, Role: "view-only"}
	if diff := cmp.Diff(want, *s.Users[userID]); diff != "" {
		t.Errorf("user (-want +got):\n%s", diff)
	}
}

func TestCreateWithoutExternalName(t *testing.T) {
	s, _, e := newExternal(t, secret(namespace, map[string]string{testSecretKey: password}))
	cr := user("")

	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}
	id := meta.GetExternalName(cr)
	if !umami.IsUUID(id) {
		t.Fatalf("external name = %q, want the id the provider picked", id)
	}
	if _, ok := s.Users[id]; !ok {
		t.Errorf("external name %q is not the id of a user in Umami", id)
	}
	if body := s.RequestsMatching(http.MethodPost, "/api/users")[0].Body; body["id"] != id {
		t.Errorf("create body sent id %v, want the external name %s", body["id"], id)
	}
}

// TestCreateFailureAfterSaveIsFoundOnRetry proves that a create which fails
// after Umami saved the user, such as a timeout, is found by Observe on the
// retry rather than failing forever on the now-taken username.
func TestCreateFailureAfterSaveIsFoundOnRetry(t *testing.T) {
	s, _, e := newExternal(t, secret(namespace, map[string]string{testSecretKey: password}))
	s.FailNextCreateAfterSave = true
	cr := user("")
	ctx := context.Background()

	if _, err := e.Create(ctx, cr); err == nil {
		t.Fatal("Create succeeded, want the injected failure")
	}
	// The managed reconciler saves the external name a failed Create set.
	obs, err := e.Observe(ctx, cr)
	if err != nil || !obs.ResourceExists || !obs.ResourceUpToDate {
		t.Fatalf("Observe on the retry = %+v, %v, want the saved user found", obs, err)
	}
	if u, ok := s.Users[meta.GetExternalName(cr)]; !ok || u.Username != testUsername {
		t.Errorf("external name %q is not the saved user's id", meta.GetExternalName(cr))
	}
}

func TestCreateFailures(t *testing.T) {
	cases := map[string]struct {
		objs    []client.Object
		cr      *v1alpha1.User
		wantErr string
	}{
		"NoPasswordRef": {
			cr:      user("", func(p *v1alpha1.UserParameters) { p.PasswordSecretRef = nil }),
			wantErr: "passwordSecretRef is required",
		},
		"SecretMissing": {
			cr:      user(""),
			wantErr: "cannot get the password Secret",
		},
		"SecretInOtherNamespace": {
			objs:    []client.Object{secret("default", map[string]string{testSecretKey: password})},
			cr:      user(""),
			wantErr: "cannot get the password Secret",
		},
		"KeyMissing": {
			objs:    []client.Object{secret(namespace, map[string]string{"other": password})},
			cr:      user(""),
			wantErr: `no value for key "password"`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			s, _, e := newExternal(t, tc.objs...)
			_, err := e.Create(context.Background(), tc.cr)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("Create error = %v, want one containing %q", err, tc.wantErr)
			}
			if len(s.RequestsMatching(http.MethodPost, "/api/users")) != 0 {
				t.Error("Create sent a request to Umami")
			}
		})
	}
}

func TestCreateUsernameTaken(t *testing.T) {
	s, _, e := newExternal(t, secret(namespace, map[string]string{testSecretKey: password}))
	seed(s)

	_, err := e.Create(context.Background(), user(""))
	if err == nil || !strings.Contains(err.Error(), userID) || !strings.Contains(err.Error(), "external-name") {
		t.Fatalf("Create of a taken username: error = %v, want one naming id %s and the external-name annotation", err, userID)
	}
	if strings.Contains(err.Error(), password) {
		t.Errorf("error %q leaks the password", err)
	}
}

// TestPasswordNeverReset proves that once a user exists, the provider neither
// compares nor changes its password, even when the Secret changes.
func TestPasswordNeverReset(t *testing.T) {
	s, kube, e := newExternal(t, secret(namespace, map[string]string{testSecretKey: password}))
	cr := user(userID)
	if _, err := e.Create(context.Background(), cr); err != nil {
		t.Fatalf("Create: %v", err)
	}

	// The customer changes their password in Umami, and the Secret changes.
	s.Users[userID].Password = "changed-by-customer"
	sec := &corev1.Secret{}
	if err := kube.Get(context.Background(), client.ObjectKey{Namespace: namespace, Name: "customer-password"}, sec); err != nil {
		t.Fatalf("get Secret: %v", err)
	}
	sec.Data[testSecretKey] = []byte("rotated-placeholder")
	if err := kube.Update(context.Background(), sec); err != nil {
		t.Fatalf("update Secret: %v", err)
	}
	// The role also drifts, so that Update runs.
	cr.Spec.ForProvider.Role = "user"

	obs, err := e.Observe(context.Background(), cr)
	if err != nil || obs.ResourceUpToDate {
		t.Fatalf("Observe = %+v, %v, want role drift", obs, err)
	}
	if _, err := e.Update(context.Background(), cr); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := s.Users[userID]; got.Password != "changed-by-customer" || got.Role != "user" {
		t.Errorf("user = %+v, want the customer's password kept and role user", got)
	}
	for _, r := range s.RequestsMatching(http.MethodPost, "/api/users/") {
		if _, ok := r.Body["password"]; ok {
			t.Errorf("request %s %s sent a password", r.Method, r.Path)
		}
	}
	obs, err = e.Observe(context.Background(), cr)
	if err != nil || !obs.ResourceUpToDate {
		t.Errorf("Observe after Update = %+v, %v, want up to date", obs, err)
	}
}

func TestDelete(t *testing.T) {
	s, _, e := newExternal(t)
	seed(s)

	if _, err := e.Delete(context.Background(), user(userID)); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, ok := s.Users[userID]; ok {
		t.Error("user still exists after Delete")
	}
}

// TestUnicodeUsernameHasNoDrift proves that a username Umami lowercases the
// way JavaScript does (a final sigma, a dotted capital I) is up to date right
// after Create, rather than reported as drift on every poll.
func TestUnicodeUsernameHasNoDrift(t *testing.T) {
	for _, username := range []string{"ΟΔΥΣΣΕΥΣ", "İSTANBUL"} {
		t.Run(username, func(t *testing.T) {
			_, _, e := newExternal(t, secret(namespace, map[string]string{testSecretKey: password}))
			cr := user("", func(p *v1alpha1.UserParameters) { p.Username = username })
			if _, err := e.Create(context.Background(), cr); err != nil {
				t.Fatalf("Create: %v", err)
			}
			obs, err := e.Observe(context.Background(), cr)
			if err != nil || !obs.ResourceExists || !obs.ResourceUpToDate {
				t.Errorf("Observe after Create = %+v, %v, want up to date (stored %q)", obs, err, cr.Status.AtProvider.Username)
			}
		})
	}
}
