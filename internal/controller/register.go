// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package controller registers every controller of provider-umami.
package controller

import (
	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/devantler-tech/provider-umami/internal/controller/config"
	"github.com/devantler-tech/provider-umami/internal/controller/team"
	"github.com/devantler-tech/provider-umami/internal/controller/teamuser"
	"github.com/devantler-tech/provider-umami/internal/controller/user"
	"github.com/devantler-tech/provider-umami/internal/controller/website"
)

// SetupGated adds every Umami controller to the manager. Managed resource
// controllers start once their CRD is established (safe-start).
func SetupGated(mgr ctrl.Manager, o controller.Options) error {
	for _, setup := range []func(ctrl.Manager, controller.Options) error{
		config.Setup,
		team.SetupGated,
		website.SetupGated,
		user.SetupGated,
		teamuser.SetupGated,
	} {
		if err := setup(mgr, o); err != nil {
			return err
		}
	}
	return nil
}
