// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

package v1alpha1

import (
	resource "github.com/crossplane/crossplane-runtime/v2/pkg/resource"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// interface checks to ensure our types conform to the crossplane-runtime interfaces
var (
	_ resource.ModernManaged = &User{}
	_ resource.ManagedList   = &UserList{}
)

// UserParameters are the configurable fields of a User.
type UserParameters struct {
	// Username of the Umami login. Umami stores usernames in lowercase.
	// Required unless the managementPolicies only observe.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=255
	// +optional
	Username string `json:"username,omitempty"`

	// Role is the account role: admin, user or view-only. Required unless the
	// managementPolicies only observe.
	// +kubebuilder:validation:Enum=admin;user;view-only
	// +optional
	Role string `json:"role,omitempty"`

	// PasswordSecretRef selects the key of a Secret in this namespace that
	// holds the user's initial password, at least 8 characters long. It is
	// read only when the user is created. The provider never sets the password
	// of an existing user, so the person who owns the login can change it.
	// Required when the managementPolicies allow creation.
	// +optional
	PasswordSecretRef *xpv2.LocalSecretKeySelector `json:"passwordSecretRef,omitempty"`
}

// UserObservation are the observable fields of a User.
type UserObservation struct {
	// ID of the user in Umami. It is also the external name.
	ID string `json:"id,omitempty"`

	// Username of the user in Umami.
	Username string `json:"username,omitempty"`

	// Role of the user in Umami.
	Role string `json:"role,omitempty"`

	// CreatedAt is when Umami created the user.
	CreatedAt string `json:"createdAt,omitempty"`
}

// A UserSpec defines the desired state of a User.
type UserSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              UserParameters `json:"forProvider"`
}

// A UserStatus represents the observed state of a User.
type UserStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 UserObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="USERNAME",type="string",JSONPath=".spec.forProvider.username"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,umami}

// A User is an Umami login. Its external name is the user id. Set the
// crossplane.io/external-name annotation to an existing user's id to adopt
// that user, or to create the user with exactly that id when it does not
// exist. Without the annotation the provider picks a random id and records it
// before creating the user. Deleting a User deletes the login in Umami, and
// Umami also deletes every team that login owns, such as teams the person
// created themselves, with those teams' memberships, and every website the
// login owns itself, with its analytics data.
type User struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +kubebuilder:validation:XValidation:rule="!('*' in self.managementPolicies || 'Create' in self.managementPolicies || 'Update' in self.managementPolicies) || has(self.forProvider.username)",message="spec.forProvider.username is a required parameter"
	// +kubebuilder:validation:XValidation:rule="!('*' in self.managementPolicies || 'Create' in self.managementPolicies || 'Update' in self.managementPolicies) || has(self.forProvider.role)",message="spec.forProvider.role is a required parameter"
	// +kubebuilder:validation:XValidation:rule="!('*' in self.managementPolicies || 'Create' in self.managementPolicies) || has(self.forProvider.passwordSecretRef)",message="spec.forProvider.passwordSecretRef is a required parameter"
	Spec   UserSpec   `json:"spec"`
	Status UserStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// UserList contains a list of User.
type UserList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []User `json:"items"`
}
