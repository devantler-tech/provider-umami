// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package website reconciles Website managed resources with Umami websites.
package website

import (
	"context"
	"strings"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"github.com/google/uuid"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/devantler-tech/provider-umami/apis/v1alpha1"
	"github.com/devantler-tech/provider-umami/internal/clients/umami"
	"github.com/devantler-tech/provider-umami/internal/controller/reconciler"
)

const (
	errNotUUID    = "external name %q is not an Umami website id (UUID)"
	errNoTeam     = "spec.forProvider.teamId is not set; set it or resolve teamIdRef or teamIdSelector"
	errGet        = "cannot get Umami website"
	errCreate     = "cannot create Umami website"
	errTransfer   = "cannot transfer Umami website to its team"
	errClearShare = "cannot remove the share links of the Umami website"
	errShares     = "cannot list the share links of the Umami website"
	errUpdate     = "cannot update Umami website"
	errDelete     = "cannot delete Umami website"
)

// SetupGated adds a controller that reconciles Websites once their CRD exists.
func SetupGated(mgr ctrl.Manager, o controller.Options) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.WebsiteGroupKind,
		GVK:       v1alpha1.WebsiteGroupVersionKind,
		Object:    &v1alpha1.Website{},
		List:      &v1alpha1.WebsiteList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.Website](&reconciler.Connector[*v1alpha1.Website]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				External: NewExternal,
			}),
		},
	})
}

// NewExternal returns the external client of Websites.
func NewExternal(c *umami.Client, _ client.Client) managed.TypedExternalClient[*v1alpha1.Website] {
	return &external{client: c}
}

type external struct {
	client *umami.Client
}

func (e *external) Observe(ctx context.Context, cr *v1alpha1.Website) (managed.ExternalObservation, error) {
	id := meta.GetExternalName(cr)
	if id == "" {
		return managed.ExternalObservation{}, nil
	}
	if !umami.IsUUID(id) {
		return managed.ExternalObservation{}, errors.Errorf(errNotUUID, id)
	}

	w, err := e.client.GetWebsite(ctx, id)
	if umami.IsNotFound(err) {
		return managed.ExternalObservation{}, nil
	}
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrap(err, errGet)
	}

	cr.Status.AtProvider = v1alpha1.WebsiteObservation{
		ID:        w.ID,
		Name:      w.Name,
		Domain:    w.Domain,
		ShareID:   deref(w.ShareID),
		TeamID:    deref(w.TeamID),
		UserID:    deref(w.UserID),
		CreatedAt: w.CreatedAt,
	}
	cr.SetConditions(xpv2.Available())

	c := diff(cr.Spec.ForProvider, cr.Status.AtProvider)
	if c.none() {
		if c, err = e.strayShares(ctx, id, cr.Spec.ForProvider.ShareID, c); err != nil {
			return managed.ExternalObservation{}, err
		}
	}
	return managed.ExternalObservation{
		ResourceExists:   true,
		ResourceUpToDate: c.none(),
	}, nil
}

// strayShares adds the removal of stray share links to c. Umami reports only
// a website's newest share link, so when the spec sets a share link and the
// reported one already matches, every link is listed: any other link would
// still work publicly.
func (e *external) strayShares(ctx context.Context, id string, want *string, c changes) (changes, error) {
	if want == nil || *want == "" || c.clearShares || c.shareID != nil {
		return c, nil
	}
	slugs, err := e.client.ListWebsiteShares(ctx, id)
	if err != nil {
		return c, errors.Wrap(err, errShares)
	}
	if len(slugs) == 1 && slugs[0] == *want {
		return c, nil
	}
	c.clearShares, c.shareID = true, want
	return c, nil
}

// changes are what Update must do to make the website match the spec.
type changes struct {
	transfer    bool
	name        *string
	domain      *string
	clearShares bool
	shareID     *string
}

func (c changes) none() bool {
	return !c.transfer && c.name == nil && c.domain == nil && !c.clearShares && c.shareID == nil
}

// diff compares only the fields the spec sets. Umami trims names and domains,
// so the spec is trimmed before it is compared, and ids compare without case.
func diff(p v1alpha1.WebsiteParameters, o v1alpha1.WebsiteObservation) changes {
	var c changes
	if p.TeamID != nil && !strings.EqualFold(*p.TeamID, o.TeamID) {
		c.transfer = true
	}
	if name := strings.TrimSpace(p.Name); name != "" && name != o.Name {
		c.name = &name
	}
	if domain := strings.TrimSpace(p.Domain); domain != "" && domain != o.Domain {
		c.domain = &domain
	}
	if p.ShareID != nil && *p.ShareID != o.ShareID {
		// Umami adds a share link for every new slug and reports the newest,
		// so the old links are removed first rather than left working.
		c.clearShares = o.ShareID != ""
		if *p.ShareID != "" {
			c.shareID = p.ShareID
		}
	}
	return c
}

func (e *external) Create(ctx context.Context, cr *v1alpha1.Website) (managed.ExternalCreation, error) {
	p := cr.Spec.ForProvider
	if p.TeamID == nil || *p.TeamID == "" {
		return managed.ExternalCreation{}, errors.New(errNoTeam)
	}
	cr.SetConditions(xpv2.Creating())

	// The external name, when set, is the id tracking snippets already use,
	// so the website is created with exactly that id. Otherwise the provider
	// picks the id and records it before the request: the managed reconciler
	// saves the external name even when Create fails, so a request that
	// failed after Umami saved the website is found by Observe on the retry
	// instead of creating a second website.
	id := meta.GetExternalName(cr)
	if id == "" {
		id = uuid.NewString()
		meta.SetExternalName(cr, id)
	}

	// The share link is left to Update, after the website exists: Umami
	// saves the website before its share link, so a taken share slug would
	// fail this request after the website was created.
	_, err := e.client.CreateWebsite(ctx, umami.CreateWebsiteInput{
		ID:     id,
		Name:   strings.TrimSpace(p.Name),
		Domain: strings.TrimSpace(p.Domain),
		TeamID: *p.TeamID,
	})
	return managed.ExternalCreation{}, errors.Wrap(err, errCreate)
}

// Update relies on Observe having recorded the website's current state in
// status.atProvider earlier in the same reconcile.
func (e *external) Update(ctx context.Context, cr *v1alpha1.Website) (managed.ExternalUpdate, error) {
	id := meta.GetExternalName(cr)
	c, err := e.strayShares(ctx, id, cr.Spec.ForProvider.ShareID, diff(cr.Spec.ForProvider, cr.Status.AtProvider))
	if err != nil {
		return managed.ExternalUpdate{}, err
	}

	if c.transfer {
		if err := e.client.TransferWebsite(ctx, id, *cr.Spec.ForProvider.TeamID); err != nil {
			return managed.ExternalUpdate{}, errors.Wrap(err, errTransfer)
		}
	}
	if c.clearShares {
		if err := e.client.UpdateWebsite(ctx, id, umami.UpdateWebsiteInput{ClearShares: true}); err != nil {
			return managed.ExternalUpdate{}, errors.Wrap(err, errClearShare)
		}
	}
	if c.name != nil || c.domain != nil || c.shareID != nil {
		in := umami.UpdateWebsiteInput{Name: c.name, Domain: c.domain, ShareID: c.shareID}
		if err := e.client.UpdateWebsite(ctx, id, in); err != nil {
			return managed.ExternalUpdate{}, errors.Wrap(err, errUpdate)
		}
	}
	return managed.ExternalUpdate{}, nil
}

func (e *external) Delete(ctx context.Context, cr *v1alpha1.Website) (managed.ExternalDelete, error) {
	cr.SetConditions(xpv2.Deleting())
	err := e.client.DeleteWebsite(ctx, meta.GetExternalName(cr))
	return managed.ExternalDelete{}, errors.Wrap(err, errDelete)
}

func (e *external) Disconnect(_ context.Context) error {
	return nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
