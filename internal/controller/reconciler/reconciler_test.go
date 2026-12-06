// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package reconciler

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/devantler-tech/provider-umami/apis/v1alpha1"
	"github.com/devantler-tech/provider-umami/internal/clients/umami"
	"github.com/devantler-tech/provider-umami/internal/clients/umami/umamitest"
)

const (
	mrNamespace = "analytics"
	pcName      = "default"
)

type tracker struct{ tracked int }

func (t *tracker) Track(context.Context, resource.ModernManaged) error {
	t.tracked++
	return nil
}

func credentialsSecret(ns, name, url string) *corev1.Secret {
	data := fmt.Sprintf(`{"url":%q,"username":%q,"password":%q}`, url, umamitest.AdminUsername, umamitest.AdminPassword)
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: name},
		Data:       map[string][]byte{"credentials": []byte(data)},
	}
}

func secretSource(ns, name string) v1alpha1.ProviderCredentials {
	return v1alpha1.ProviderCredentials{
		Source: xpv2.CredentialsSourceSecret,
		CommonCredentialSelectors: xpv2.CommonCredentialSelectors{SecretRef: &xpv2.SecretKeySelector{
			SecretReference: xpv2.SecretReference{Namespace: ns, Name: name},
			Key:             "credentials",
		}},
	}
}

func team(kind string) *v1alpha1.Team {
	cr := &v1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Namespace: mrNamespace, Name: "example"}}
	cr.SetProviderConfigReference(&xpv2.ProviderConfigReference{Kind: kind, Name: pcName})
	return cr
}

func TestNewClient(t *testing.T) {
	s := umamitest.New(t)
	scheme := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := v1alpha1.SchemeBuilder.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}

	cases := map[string]struct {
		objs    []client.Object
		mg      *v1alpha1.Team
		wantErr string
	}{
		"ProviderConfig": {
			objs: []client.Object{
				credentialsSecret(mrNamespace, "umami", s.URL),
				&v1alpha1.ProviderConfig{ObjectMeta: metav1.ObjectMeta{Namespace: mrNamespace, Name: pcName}, Spec: v1alpha1.ProviderConfigSpec{Credentials: secretSource("", "umami")}},
			},
			mg: team(v1alpha1.ProviderConfigKind),
		},
		"ProviderConfigCannotReadAnotherNamespace": {
			objs: []client.Object{
				credentialsSecret("crossplane-system", "umami", s.URL),
				&v1alpha1.ProviderConfig{ObjectMeta: metav1.ObjectMeta{Namespace: mrNamespace, Name: pcName}, Spec: v1alpha1.ProviderConfigSpec{Credentials: secretSource("crossplane-system", "umami")}},
			},
			mg:      team(v1alpha1.ProviderConfigKind),
			wantErr: "cannot get credentials",
		},
		"ProviderConfigCannotReadEnvironment": {
			objs: []client.Object{
				&v1alpha1.ProviderConfig{ObjectMeta: metav1.ObjectMeta{Namespace: mrNamespace, Name: pcName}, Spec: v1alpha1.ProviderConfigSpec{Credentials: v1alpha1.ProviderCredentials{
					Source:                    xpv2.CredentialsSourceEnvironment,
					CommonCredentialSelectors: xpv2.CommonCredentialSelectors{Env: &xpv2.EnvSelector{Name: "HOME"}},
				}}},
			},
			mg:      team(v1alpha1.ProviderConfigKind),
			wantErr: "must read its credentials from a Secret",
		},
		"ClusterProviderConfig": {
			objs: []client.Object{
				credentialsSecret("crossplane-system", "umami", s.URL),
				&v1alpha1.ClusterProviderConfig{ObjectMeta: metav1.ObjectMeta{Name: pcName}, Spec: v1alpha1.ProviderConfigSpec{Credentials: secretSource("crossplane-system", "umami")}},
			},
			mg: team(v1alpha1.ClusterProviderConfigKind),
		},
		"MissingProviderConfig": {
			mg:      team(v1alpha1.ProviderConfigKind),
			wantErr: "cannot get ProviderConfig",
		},
		"UnknownKind": {
			mg:      team("SomethingElse"),
			wantErr: "unsupported provider config kind",
		},
		"MalformedCredentials": {
			objs: []client.Object{
				&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: mrNamespace, Name: "umami"}, Data: map[string][]byte{"credentials": []byte(`{"url":"https://umami.example.com"}`)}},
				&v1alpha1.ProviderConfig{ObjectMeta: metav1.ObjectMeta{Namespace: mrNamespace, Name: pcName}, Spec: v1alpha1.ProviderConfigSpec{Credentials: secretSource("", "umami")}},
			},
			mg:      team(v1alpha1.ProviderConfigKind),
			wantErr: "cannot parse credentials",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			kube := fake.NewClientBuilder().WithScheme(scheme).WithObjects(tc.objs...).Build()
			tr := &tracker{}
			c, err := NewClient(context.Background(), kube, tr, tc.mg, umami.WithTokenCache(umami.NewTokenCache()))
			if tr.tracked != 1 {
				t.Errorf("usage tracked %d times, want 1", tr.tracked)
			}
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("NewClient error = %v, want one containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("NewClient: %v", err)
			}
			// The client logs in with the credentials it was given.
			if _, err := c.GetUser(context.Background(), umamitest.AdminID); err != nil {
				t.Errorf("GetUser with the resolved client: %v", err)
			}
		})
	}
}
