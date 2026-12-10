package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"
)

// roleKeto stands in for Keto over the operator tenancy: crawl_operate for
// owners and admins, moderation_manage also for moderators (the generated
// service_opportunities OPL).
type roleKeto struct {
	roles map[string]string // profile -> role tuple on the operator tenancy
	down  bool
}

func (k roleKeto) check(permission string) operatorChecker {
	return checkFunc(func(_ context.Context, profileID string) error {
		if k.down {
			return errors.New("keto unreachable")
		}
		role := k.roles[profileID]
		ok := role == "owner" || role == "admin" || (permission == "moderation_manage" && role == "moderator")
		if !ok {
			return errOperatorDenied
		}
		return nil
	})
}

type checkFunc func(ctx context.Context, profileID string) error

func (f checkFunc) Check(ctx context.Context, profileID string) error { return f(ctx, profileID) }

func gateWith(k roleKeto) adminAuthz {
	return adminAuthz{
		tenantID: testOpTenant, partitionID: testOpPartition,
		checker:           k.check("crawl_operate"),
		moderationChecker: k.check("moderation_manage"),
	}
}

func claimsFor(profile, tenant, partition string, roles ...string) *security.AuthenticationClaims {
	return &security.AuthenticationClaims{Roles: roles, ProfileID: profile, TenantID: tenant, PartitionID: partition}
}

func TestModeratorAndAdminGates(t *testing.T) {
	keto := roleKeto{roles: map[string]string{
		"owner-1": "owner", "admin-1": "admin", "mod-1": "moderator", "member-1": "member",
		// A moderator role tuple exists, but the token is for another partition.
		"mod-elsewhere": "moderator",
	}}
	cases := []struct {
		name      string
		claims    *security.AuthenticationClaims
		keto      roleKeto
		moderator int // status through requireModerator
		admin     int // status through requireAdmin
	}{
		{"owner", claimsFor("owner-1", testOpTenant, testOpPartition, "owner"), keto, 200, 200},
		{"admin", claimsFor("admin-1", testOpTenant, testOpPartition, "admin"), keto, 200, 200},
		{"moderator", claimsFor("mod-1", testOpTenant, testOpPartition, "moderator"), keto, 200, 403},
		{"member", claimsFor("member-1", testOpTenant, testOpPartition, "member"), keto, 403, 403},
		{"moderator role in token but no Keto role", claimsFor("member-1", testOpTenant, testOpPartition, "moderator"), keto, 403, 403},
		{"moderator of another partition", claimsFor("mod-elsewhere", testOpTenant, "p-other", "moderator"), keto, 403, 403},
		{"admin of another tenant", claimsFor("admin-1", "t-other", testOpPartition, "admin"), keto, 403, 403},
		{"no token", nil, keto, 401, 401},
		{"Keto down", claimsFor("mod-1", testOpTenant, testOpPartition, "moderator"), roleKeto{roles: keto.roles, down: true}, 503, 403},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			prev := adminGate
			adminGate = gateWith(tc.keto)
			t.Cleanup(func() { adminGate = prev })

			for _, route := range []struct {
				name string
				wrap func(http.HandlerFunc) http.HandlerFunc
				want int
			}{
				{"requireModerator", requireModerator, tc.moderator},
				{"requireAdmin", requireAdmin, tc.admin},
			} {
				var actor string
				h := route.wrap(func(w http.ResponseWriter, r *http.Request) {
					actor = adminActor(r)
					w.WriteHeader(http.StatusOK)
				})
				req := httptest.NewRequest(http.MethodGet, "/admin/jobs?held=true", nil)
				if tc.claims != nil {
					req = asVerified(req, tc.claims)
				}
				rec := httptest.NewRecorder()
				h(rec, req)
				require.Equal(t, route.want, rec.Code, "%s: %s", route.name, rec.Body.String())
				if route.want == http.StatusOK {
					require.Equal(t, tc.claims.ProfileID, actor, "%s: the audit actor is the caller", route.name)
				}
			}
		})
	}
}

// A gate without the moderation check configured refuses moderators rather
// than letting them through.
func TestRequireModerator_NoCheckerRefuses(t *testing.T) {
	prev := adminGate
	adminGate = adminAuthz{tenantID: testOpTenant, partitionID: testOpPartition, checker: grantOperator{"p1"}}
	t.Cleanup(func() { adminGate = prev })
	called := false
	h := requireModerator(func(http.ResponseWriter, *http.Request) { called = true })
	req := asVerified(httptest.NewRequest(http.MethodGet, "/admin/jobs?held=true", nil),
		claimsFor("p1", testOpTenant, testOpPartition, "moderator"))
	rec := httptest.NewRecorder()
	h(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)
	require.False(t, called)
}
