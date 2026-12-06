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
	_ resource.ModernManaged = &TeamUser{}
	_ resource.ManagedList   = &TeamUserList{}
)

// TeamUserParameters are the configurable fields of a TeamUser.
type TeamUserParameters struct {
	// TeamID is the id of the Umami team. It cannot change after creation.
	// +crossplane:generate:reference:type=Team
	// +optional
	TeamID *string `json:"teamId,omitempty"`

	// TeamIDRef references a Team to retrieve its id.
	// +optional
	TeamIDRef *xpv2.NamespacedReference `json:"teamIdRef,omitempty"`

	// TeamIDSelector selects a Team to retrieve its id.
	// +optional
	TeamIDSelector *xpv2.NamespacedSelector `json:"teamIdSelector,omitempty"`

	// UserID is the id of the Umami user. It cannot change after creation.
	// +crossplane:generate:reference:type=User
	// +optional
	UserID *string `json:"userId,omitempty"`

	// UserIDRef references a User to retrieve its id.
	// +optional
	UserIDRef *xpv2.NamespacedReference `json:"userIdRef,omitempty"`

	// UserIDSelector selects a User to retrieve its id.
	// +optional
	UserIDSelector *xpv2.NamespacedSelector `json:"userIdSelector,omitempty"`

	// Role of the user in the team: team-manager, team-member or
	// team-view-only. Umami's API does not assign team-owner. Required unless
	// the managementPolicies only observe.
	// +kubebuilder:validation:Enum=team-manager;team-member;team-view-only
	// +optional
	Role string `json:"role,omitempty"`
}

// TeamUserObservation are the observable fields of a TeamUser.
type TeamUserObservation struct {
	// ID of the membership in Umami.
	ID string `json:"id,omitempty"`

	// TeamID of the membership in Umami.
	TeamID string `json:"teamId,omitempty"`

	// UserID of the membership in Umami.
	UserID string `json:"userId,omitempty"`

	// Role of the user in the team.
	Role string `json:"role,omitempty"`

	// CreatedAt is when Umami created the membership.
	CreatedAt string `json:"createdAt,omitempty"`
}

// A TeamUserSpec defines the desired state of a TeamUser.
type TeamUserSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              TeamUserParameters `json:"forProvider"`
}

// A TeamUserStatus represents the observed state of a TeamUser.
type TeamUserStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 TeamUserObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="ROLE",type="string",JSONPath=".spec.forProvider.role"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,umami}

// A TeamUser is a user's membership of an Umami team. Its external name is
// <teamId>/<userId>. A membership is identified by its team and user, so an
// existing membership of that user in that team is adopted, and the external
// name is filled in when it is found or created. A team-owner membership is
// never adopted, changed or removed: the resource reports an error instead.
type TeamUser struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +kubebuilder:validation:XValidation:rule="!('*' in self.managementPolicies || 'Create' in self.managementPolicies || 'Update' in self.managementPolicies) || has(self.forProvider.teamId) || has(self.forProvider.teamIdRef) || has(self.forProvider.teamIdSelector)",message="one of spec.forProvider.teamId, teamIdRef or teamIdSelector is required"
	// +kubebuilder:validation:XValidation:rule="!('*' in self.managementPolicies || 'Create' in self.managementPolicies || 'Update' in self.managementPolicies) || has(self.forProvider.userId) || has(self.forProvider.userIdRef) || has(self.forProvider.userIdSelector)",message="one of spec.forProvider.userId, userIdRef or userIdSelector is required"
	// +kubebuilder:validation:XValidation:rule="!('*' in self.managementPolicies || 'Create' in self.managementPolicies || 'Update' in self.managementPolicies) || has(self.forProvider.role)",message="spec.forProvider.role is a required parameter"
	Spec   TeamUserSpec   `json:"spec"`
	Status TeamUserStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TeamUserList contains a list of TeamUser.
type TeamUserList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TeamUser `json:"items"`
}
