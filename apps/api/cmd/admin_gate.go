package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
)

// operatorChecker is the Keto check the admin gate runs on the operator's
// profile (ketoOperatorCheck in production).
type operatorChecker interface {
	Check(ctx context.Context, profileID string) error
}

// authorizationConfig is the part of Frame's config the gate checks.
type authorizationConfig interface {
	GetAuthorizationMode() string
	AuthorizationServiceCanRead() bool
}

// errOperatorDenied is a Keto denial (not an outage).
var errOperatorDenied = errors.New("admin gate: operator permission denied")

// ketoOperatorCheck asks Keto whether the profile holds the crawl-operator
// permission on one fixed object: the operator tenancy's path in a
// tenancy-managed service namespace (ADMIN_KETO_NAMESPACE, e.g.
// service_opportunities:<ADMIN_TENANT_ID>/<ADMIN_PARTITION_ID>#crawl_operate).
// Tenancy maps the permission to that partition's owner and admin roles, so
// it follows the partition's access records; the object never comes from the
// caller's claims.
type ketoOperatorCheck struct {
	authz      security.Authorizer
	namespace  string
	object     string
	permission string
}

func (k ketoOperatorCheck) Check(ctx context.Context, profileID string) error {
	res, err := k.authz.Check(ctx, security.CheckRequest{
		Object:     security.ObjectRef{Namespace: k.namespace, ID: k.object},
		Permission: k.permission,
		Subject:    security.SubjectRef{Namespace: "profile_user", ID: profileID},
	})
	if err != nil {
		return fmt.Errorf("admin gate: keto check: %w", err)
	}
	if !res.Allowed {
		return errOperatorDenied
	}
	return nil
}

// adminAuthz is the admin gate. A request passes only with a verified JWT
// that carries the owner or admin role and a profile, issued for the
// operator tenancy (ADMIN_TENANT_ID / ADMIN_PARTITION_ID: the Stawi CV
// partition, not any partition's admins, e.g. a Hire workspace's), whose
// profile holds the crawl-operator permission on that tenancy in Keto.
type adminAuthz struct {
	// authenticator verifies the operator's JWT (signature, issuer,
	// audience, expiry). The edge gateway does not verify tokens.
	authenticator security.Authenticator
	tenantID      string
	partitionID   string
	checker       operatorChecker
	// moderationChecker is the moderation_manage check on the operator
	// tenancy (owners, admins and moderators), used only by requireModerator.
	moderationChecker operatorChecker
}

// moderationPermission is the permission requireModerator checks. Tenancy
// binds it to the owner, admin and moderator roles (OpportunitiesAdminService
// in apps/api/proto).
const moderationPermission = "moderation_manage"

// adminGate is configured once in main, before any route is registered
// (configureAdminGate). Its zero value refuses every request.
var adminGate adminAuthz

// adminGateOptions configures the gate.
type adminGateOptions struct {
	// Enabled: the admin surface is served (SOURCE_ADMIN_ENABLED). Then the
	// operator tenancy is mandatory and a bad config stops the api.
	Enabled     bool
	TenantID    string
	PartitionID string
	// KetoNamespace and KetoPermission name the permission (e.g.
	// service_opportunities, crawl_operate); its object is always the
	// operator tenancy path TenantID/PartitionID.
	KetoNamespace  string
	KetoPermission string
	// KetoObject is optional. When set it must equal the operator tenancy
	// path: a stale value (the retired opportunities_ops "crawl" object)
	// stops the api instead of being ignored.
	KetoObject string
}

// configureAdminGate sets up the gate. With the admin surface enabled, a
// missing operator tenancy, or a Keto namespace without a real check
// (authorization disabled or no read URI: Frame then allows everything or
// has nothing to ask), is a deployment error and the api refuses to start.
func configureAdminGate(ctx context.Context, sec security.Manager, authzCfg authorizationConfig, o adminGateOptions) error {
	g := adminAuthz{tenantID: strings.TrimSpace(o.TenantID), partitionID: strings.TrimSpace(o.PartitionID)}
	if sec != nil {
		g.authenticator = sec.GetAuthenticator(ctx)
	}
	if !o.Enabled {
		adminGate = g
		return nil
	}
	if g.authenticator == nil {
		util.Log(ctx).Error("admin gate: no OIDC authenticator configured; every admin route answers 401")
	}
	if g.tenantID == "" || g.partitionID == "" {
		return errors.New("admin gate: ADMIN_TENANT_ID and ADMIN_PARTITION_ID are required (the operator tenancy)")
	}
	ns := strings.TrimSpace(o.KetoNamespace)
	if ns == "" {
		return errors.New("admin gate: ADMIN_KETO_NAMESPACE is required with SOURCE_ADMIN_ENABLED (the crawl-operator permission check is mandatory)")
	}
	perm := strings.TrimSpace(o.KetoPermission)
	if perm == "" {
		return errors.New("admin gate: ADMIN_KETO_PERMISSION is required")
	}
	obj := g.tenantID + "/" + g.partitionID
	if configured := strings.TrimSpace(o.KetoObject); configured != "" && configured != obj {
		return fmt.Errorf("admin gate: ADMIN_KETO_OBJECT %q must be the operator tenancy %q (or unset)", configured, obj)
	}
	{
		if authzCfg == nil || authzCfg.GetAuthorizationMode() == fconfig.AuthorizationModeDisabled {
			return errors.New("admin gate: ADMIN_KETO_NAMESPACE is set but AUTHORIZATION_MODE is disabled (every check would pass)")
		}
		if !authzCfg.AuthorizationServiceCanRead() {
			return errors.New("admin gate: ADMIN_KETO_NAMESPACE is set but AUTHORIZATION_SERVICE_READ_URI is empty")
		}
		var authz security.Authorizer
		if sec != nil {
			authz = sec.GetAuthorizer(ctx)
		}
		if authz == nil {
			return errors.New("admin gate: ADMIN_KETO_NAMESPACE is set but no Keto authorizer is configured")
		}
		g.checker = ketoOperatorCheck{authz: authz, namespace: ns, object: obj, permission: perm}
		g.moderationChecker = ketoOperatorCheck{authz: authz, namespace: ns, object: obj, permission: moderationPermission}
		util.Log(ctx).WithField("namespace", ns).WithField("object", obj).WithField("permission", perm).
			Info("admin gate: crawl-operator Keto check enabled")
	}
	adminGate = g
	return nil
}

// verifiedClaims returns the claims of the verified token, verifying the
// Bearer token when no verified claims are on the context yet. Only
// VerifiedTokenClaims count: claims rebuilt from headers or enriched by an
// internal caller's X-Tenant-Id never decide admin access.
func (g adminAuthz) verifiedClaims(r *http.Request) (*http.Request, *security.AuthenticationClaims) {
	if c := security.VerifiedTokenClaimsFromContext(r.Context()); c != nil {
		return r, c
	}
	if g.authenticator == nil {
		return r, nil
	}
	token := strings.TrimSpace(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	if token == "" {
		return r, nil
	}
	ctx, err := g.authenticator.Authenticate(r.Context(), token)
	if err != nil {
		util.Log(r.Context()).WithError(err).Debug("admin gate: token did not verify")
		return r, nil
	}
	return r.WithContext(ctx), security.VerifiedTokenClaimsFromContext(ctx)
}

// admit runs the whole gate. With the surface enabled the Keto check always
// runs (configureAdminGate refuses to start without it); a gate without a
// checker refuses every request. It writes the error response and returns false
// when the caller may not proceed: 401 (no or unverifiable token), 403 (not
// an owner or admin of the operator tenancy, no profile, or Keto denies), 503 (Keto
// unreachable: fail closed, never open). On success the request carries the
// operator id and the change reason for the audit log.
func (g adminAuthz) admit(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	return g.admitWith(w, r, adminRoles, g.checker, "owner or admin role required", "crawl-operator permission check not configured")
}

// admitModerator is admit for the held-post review routes only: a moderator
// (or an owner or admin) of the operator tenancy whose profile holds
// moderation_manage there in Keto. The tenancy is the caller's own: the token
// must be issued for the operator tenancy, so the checked object is the
// tenant_id/partition_id of the verified claims.
func (g adminAuthz) admitModerator(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	return g.admitWith(w, r, moderatorRoles, g.moderationChecker, "owner, admin or moderator role required", "moderation permission check not configured")
}

var (
	adminRoles     = []string{"admin", "owner"}
	moderatorRoles = []string{"admin", "owner", "moderator"}
)

func hasAnyRole(have, want []string) bool {
	for _, r := range want {
		if containsRole(have, r) {
			return true
		}
	}
	return false
}

func (g adminAuthz) admitWith(w http.ResponseWriter, r *http.Request, roles []string, checker operatorChecker, roleMsg, noCheckMsg string) (*http.Request, bool) {
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		writeError(w, http.StatusUnauthorized, "unauthorized", "missing Bearer token")
		return r, false
	}
	r, claims := g.verifiedClaims(r)
	if claims == nil {
		writeError(w, http.StatusUnauthorized, "unauthorized", "invalid Bearer token")
		return r, false
	}
	if !hasAnyRole(claims.Roles, roles) {
		writeError(w, http.StatusForbidden, "forbidden", roleMsg)
		return r, false
	}
	profileID := claims.GetProfileID()
	if profileID == "" {
		writeError(w, http.StatusForbidden, "forbidden", "token has no operator profile")
		return r, false
	}
	if g.tenantID == "" || g.partitionID == "" ||
		claims.TenantID != g.tenantID || claims.PartitionID != g.partitionID {
		writeError(w, http.StatusForbidden, "forbidden", "owner or admin of the operator tenancy required")
		return r, false
	}
	if checker == nil {
		writeError(w, http.StatusForbidden, "forbidden", noCheckMsg)
		return r, false
	}
	{
		switch err := checker.Check(r.Context(), profileID); {
		case err == nil:
		case errors.Is(err, errOperatorDenied):
			writeError(w, http.StatusForbidden, "forbidden", "admin permission required")
			return r, false
		default:
			util.Log(r.Context()).WithError(err).Error("admin gate: Keto check failed")
			writeError(w, http.StatusServiceUnavailable, "authorization_unavailable", "authorization service unavailable; retry shortly")
			return r, false
		}
	}
	// Without the audit log (the admin surface failed to set up: no crawl
	// database), no admin route runs: nothing may happen unaudited.
	if adminAudit == nil {
		writeError(w, http.StatusServiceUnavailable, "admin_unavailable", "the admin surface is not available (audit log not configured)")
		return r, false
	}
	reason, err := changeReason(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_body", err.Error())
		return r, false
	}
	ctx := context.WithValue(r.Context(), adminCtxKey{}, adminContext{actor: profileID, reason: reason})
	return r.WithContext(ctx), true
}

type adminCtxKey struct{}

// adminContext is what the gate established about the request.
type adminContext struct {
	actor  string
	reason string
}

// maxAdminBody bounds a body the gate reads to find the reason.
const maxAdminBody = 4 << 20

// changeReason reads the operator's reason for a change: a top-level
// "reason" string in a JSON object body, else the reason query parameter
// (DELETE). The reason is taken out of the body before the handler sees it,
// so every handler's strict decoder accepts it; handlers read it with
// adminReason.
func changeReason(r *http.Request) (string, error) {
	reason := r.URL.Query().Get("reason")
	// Definitions bodies are the definition itself (YAML or JSON): never
	// rewritten; their reason comes from ?reason= only.
	if r.Body == nil || r.Body == http.NoBody || r.Method == http.MethodGet ||
		strings.HasPrefix(r.URL.Path, "/admin/definitions/") {
		return reason, nil
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxAdminBody+1))
	_ = r.Body.Close()
	if err != nil {
		return "", fmt.Errorf("read body: %w", err)
	}
	if len(raw) > maxAdminBody {
		return "", errors.New("request body too large")
	}
	var obj map[string]json.RawMessage
	if len(bytes.TrimSpace(raw)) > 0 && json.Unmarshal(raw, &obj) == nil {
		if rawReason, ok := obj["reason"]; ok {
			var s string
			if err := json.Unmarshal(rawReason, &s); err != nil {
				return "", errors.New("reason must be a string")
			}
			delete(obj, "reason")
			if raw, err = json.Marshal(obj); err != nil {
				return "", fmt.Errorf("re-encode body: %w", err)
			}
			if s != "" {
				reason = s
			}
		}
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
	return reason, nil
}

// requireModerator wraps the held-post review routes (listing held posts,
// releasing or rejecting one): moderators pass as well as owners and admins.
// Every other admin route stays behind requireAdmin.
func requireModerator(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r, ok := adminGate.admitModerator(w, r)
		if !ok {
			return
		}
		h(w, r)
	}
}

// adminOrModerator serves a route owners and admins use in full (adminH,
// behind requireAdmin) and moderators in part (modH, behind
// requireModerator). A verified token with the moderator role and neither
// owner nor admin goes to modH; every other request to adminH. The token's
// roles only pick the gate; each gate then checks Keto.
func adminOrModerator(adminH, modH http.HandlerFunc) http.HandlerFunc {
	admin, moderator := requireAdmin(adminH), requireModerator(modH)
	return func(w http.ResponseWriter, r *http.Request) {
		r, claims := adminGate.verifiedClaims(r)
		if claims != nil && !hasAnyRole(claims.Roles, adminRoles) && containsRole(claims.Roles, "moderator") {
			moderator(w, r)
			return
		}
		admin(w, r)
	}
}

// adminActor is the operator's profile id from the verified JWT (the audit
// log's "who"). Empty outside the gate.
func adminActor(r *http.Request) string {
	if a, ok := r.Context().Value(adminCtxKey{}).(adminContext); ok {
		return a.actor
	}
	return ""
}

// adminReason is the operator's stated reason for the change ("" if none).
func adminReason(r *http.Request) string {
	if a, ok := r.Context().Value(adminCtxKey{}).(adminContext); ok {
		return a.reason
	}
	return ""
}
