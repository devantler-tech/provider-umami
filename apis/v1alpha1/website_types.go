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
	_ resource.ModernManaged = &Website{}
	_ resource.ManagedList   = &WebsiteList{}
)

// WebsiteParameters are the configurable fields of a Website.
type WebsiteParameters struct {
	// Name of the website as shown in Umami. Required unless the
	// managementPolicies only observe.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=100
	// +optional
	Name string `json:"name,omitempty"`

	// Domain of the website, for example example.com. Umami accepts lowercase
	// host names only. Required unless the managementPolicies only observe.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=500
	// +kubebuilder:validation:Pattern=`^[^A-Z]*$`
	// +optional
	Domain string `json:"domain,omitempty"`

	// ShareID is the slug of the website's public share link. Leave it unset
	// to leave sharing alone. Set it to an empty string to remove every share
	// link of the website, or to a slug to make that the share link; changing
	// it removes the website's other share links first.
	// +kubebuilder:validation:MaxLength=50
	// +optional
	ShareID *string `json:"shareId,omitempty"`

	// TeamID is the id of the Umami team that owns the website. A website
	// owned by another team or user is transferred to this team.
	// +crossplane:generate:reference:type=Team
	// +optional
	TeamID *string `json:"teamId,omitempty"`

	// TeamIDRef references a Team to retrieve its id.
	// +optional
	TeamIDRef *xpv2.NamespacedReference `json:"teamIdRef,omitempty"`

	// TeamIDSelector selects a Team to retrieve its id.
	// +optional
	TeamIDSelector *xpv2.NamespacedSelector `json:"teamIdSelector,omitempty"`
}

// WebsiteObservation are the observable fields of a Website.
type WebsiteObservation struct {
	// ID of the website in Umami. It is also the external name and the id in
	// the website's tracking snippet.
	ID string `json:"id,omitempty"`

	// Name of the website in Umami.
	Name string `json:"name,omitempty"`

	// Domain of the website in Umami.
	Domain string `json:"domain,omitempty"`

	// ShareID is the slug of the website's newest share link, if any.
	ShareID string `json:"shareId,omitempty"`

	// TeamID is the team that owns the website, if a team owns it.
	TeamID string `json:"teamId,omitempty"`

	// UserID is the user that owns the website, if a user owns it.
	UserID string `json:"userId,omitempty"`

	// CreatedAt is when Umami created the website.
	CreatedAt string `json:"createdAt,omitempty"`
}

// A WebsiteSpec defines the desired state of a Website.
type WebsiteSpec struct {
	xpv2.ManagedResourceSpec `json:",inline"`
	ForProvider              WebsiteParameters `json:"forProvider"`
}

// A WebsiteStatus represents the observed state of a Website.
type WebsiteStatus struct {
	xpv2.ManagedResourceStatus `json:",inline"`
	AtProvider                 WebsiteObservation `json:"atProvider,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:printcolumn:name="READY",type="string",JSONPath=".status.conditions[?(@.type=='Ready')].status"
// +kubebuilder:printcolumn:name="SYNCED",type="string",JSONPath=".status.conditions[?(@.type=='Synced')].status"
// +kubebuilder:printcolumn:name="DOMAIN",type="string",JSONPath=".spec.forProvider.domain"
// +kubebuilder:printcolumn:name="EXTERNAL-NAME",type="string",JSONPath=".metadata.annotations.crossplane\\.io/external-name"
// +kubebuilder:printcolumn:name="AGE",type="date",JSONPath=".metadata.creationTimestamp"
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,categories={crossplane,managed,umami}

// A Website is an Umami website. Its external name is the website id, which
// tracking snippets on live sites embed. Set the crossplane.io/external-name
// annotation to a website id to adopt that website, or to create it with
// exactly that id when it does not exist. Without the annotation the provider
// picks a random id and records it before creating the website. Deleting a
// Website in Umami also deletes all of its analytics data.
type Website struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// +kubebuilder:validation:XValidation:rule="!('*' in self.managementPolicies || 'Create' in self.managementPolicies || 'Update' in self.managementPolicies) || has(self.forProvider.name)",message="spec.forProvider.name is a required parameter"
	// +kubebuilder:validation:XValidation:rule="!('*' in self.managementPolicies || 'Create' in self.managementPolicies || 'Update' in self.managementPolicies) || has(self.forProvider.domain)",message="spec.forProvider.domain is a required parameter"
	// +kubebuilder:validation:XValidation:rule="!('*' in self.managementPolicies || 'Create' in self.managementPolicies || 'Update' in self.managementPolicies) || has(self.forProvider.teamId) || has(self.forProvider.teamIdRef) || has(self.forProvider.teamIdSelector)",message="one of spec.forProvider.teamId, teamIdRef or teamIdSelector is required"
	Spec   WebsiteSpec   `json:"spec"`
	Status WebsiteStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// WebsiteList contains a list of Website.
type WebsiteList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Website `json:"items"`
}
