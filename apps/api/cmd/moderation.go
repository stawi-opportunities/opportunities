package main

import (
	"context"
	"net/http"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/api/moderationapi"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
)

// mountModerationAPI serves OpportunitiesAdminService (Stawi CV alert
// contacts and the stawi_cv wizard check) on the product database, behind
// JWT authentication and Keto (tenancy_access and service_opportunities
// #moderation_manage on the caller's partition). Without an authenticator or
// Keto authorizer it is not mounted (its routes answer 404).
func mountModerationAPI(ctx context.Context, mux *http.ServeMux, svc *frame.Service, dbPool pool.Pool) {
	log := util.Log(ctx)
	sec := svc.SecurityManager()
	if sec == nil {
		log.Error("api: no security manager; moderation API not mounted")
		return
	}
	authn, authz := sec.GetAuthenticator(ctx), sec.GetAuthorizer(ctx)
	if authn == nil || authz == nil {
		log.Error("api: moderation API needs the OIDC authenticator and the Keto authorizer; not mounted")
		return
	}
	srv := &moderationapi.Server{
		Contacts: moderation.NewAlertContactRepository(ctx, dbPool, svc.WorkManager()),
		Roles:    moderationapi.NewKetoRoleHolders(authz),
	}
	path, h, err := moderationapi.NewHandler(ctx, srv, authn, authz)
	if err != nil {
		log.WithError(err).Error("api: moderation API not mounted")
		return
	}
	mux.Handle(path, h)
	log.WithField("path", path).Info("api: moderation API mounted")
}
