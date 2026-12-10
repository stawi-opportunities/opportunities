package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/pitabwire/frame/v3"
	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore/pool"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/frame/v3/security/openid"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/api/moderationapi"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
)

// mountModerationAPI serves OpportunitiesAdminService (Stawi CV alert
// contacts and the stawi_cv wizard check) on the product database, behind
// JWT authentication and Keto (tenancy_access and service_opportunities
// #moderation_manage on the caller's partition). Without an authenticator or
// Keto authorizer it is not mounted (its routes answer 404).
//
// Besides the api's own audience (OAUTH2_RESOURCE_AUDIENCE, <api>/matching,
// which the ui/admin tokens carry) it accepts tokens for each of
// extraAudiences (ADMIN_EXTRA_RESOURCE_AUDIENCES): the admin console asks
// for the audience of the manifest's audience_path, <api>/opportunities.
func mountModerationAPI(ctx context.Context, mux *http.ServeMux, svc *frame.Service, dbPool pool.Pool, cfg *apiConfig) {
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
	extras, err := parseExtraAudiences(cfg.AdminExtraResourceAudiences, cfg.GetResourceAudience())
	if err != nil {
		log.WithError(err).Error("api: ADMIN_EXTRA_RESOURCE_AUDIENCES invalid; moderation API not mounted")
		return
	}
	if len(extras) > 0 {
		multi := anyAudience{authn}
		for _, aud := range extras {
			extra := openid.NewJwtTokenAuthenticator(ctx, audienceConfig{ConfigurationJWTVerification: cfg, audience: aud})
			if c, ok := extra.(interface{ Close() }); ok {
				svc.AddCleanupMethod(func(context.Context) { c.Close() })
			}
			multi = append(multi, extra)
		}
		authn = multi
		log.WithField("extra_audiences", extras).Info("api: moderation API accepts extra token audiences")
	}
	srv := &moderationapi.Server{
		Contacts: moderation.NewAlertContactRepository(ctx, dbPool, svc.WorkManager()),
		Roles:    moderationapi.NewKetoRoleHolders(authz),
		// Set by registerSourcesAdmin, which runs first. Nil refuses every
		// change (Unavailable): nothing is changed unaudited.
		Audit: adminAudit,
	}
	path, h, err := moderationapi.NewHandler(ctx, srv, authn, authz)
	if err != nil {
		log.WithError(err).Error("api: moderation API not mounted")
		return
	}
	mux.Handle(path, h)
	log.WithField("path", path).Info("api: moderation API mounted")
}

// anyAudience authenticates a token with the first authenticator that
// accepts it. Each checks signature, issuer and expiry with Frame's JWT
// verifier; they differ only in the audience they require.
type anyAudience []security.Authenticator

func (a anyAudience) Authenticate(ctx context.Context, token string, opts ...security.AuthOption) (context.Context, error) {
	var errs []error
	for _, authn := range a {
		authed, err := authn.Authenticate(ctx, token, opts...)
		if err == nil {
			return authed, nil
		}
		errs = append(errs, err)
	}
	return ctx, errors.Join(errs...)
}

// audienceConfig is the api's JWT verification config with another resource
// audience.
type audienceConfig struct {
	fconfig.ConfigurationJWTVerification
	audience string
}

func (c audienceConfig) GetResourceAudience() string { return c.audience }

// parseExtraAudiences reads ADMIN_EXTRA_RESOURCE_AUDIENCES (comma-separated
// audience URLs), normalised, without blanks or the main audience.
func parseExtraAudiences(value, main string) ([]string, error) {
	mainAud, _ := fconfig.ParseResourceAudience(main)
	var out []string
	for _, v := range strings.Split(value, ",") {
		if strings.TrimSpace(v) == "" {
			continue
		}
		aud, err := fconfig.ParseResourceAudience(strings.TrimSpace(v))
		if err != nil {
			return nil, fmt.Errorf("extra audience %q: %w", v, err)
		}
		if aud == mainAud {
			continue
		}
		out = append(out, string(aud))
	}
	return out, nil
}
