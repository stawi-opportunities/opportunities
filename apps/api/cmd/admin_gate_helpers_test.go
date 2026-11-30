package main

import (
	"context"
	"net/http"
	"os"
	"testing"

	"github.com/pitabwire/frame/v3/security"
)

// The operator tenancy every admin test request is issued for.
const (
	testOpTenant    = "t-op"
	testOpPartition = "p-op"
)

// testGate is the gate tests run with: the operator tenancy set and a
// crawl-operator check that grants the test operator p1.
func testGate() adminAuthz {
	return adminAuthz{tenantID: testOpTenant, partitionID: testOpPartition, checker: grantOperator{"p1"}}
}

// grantOperator is a crawl-operator check holding one explicit grant.
type grantOperator struct{ profileID string }

func (g grantOperator) Check(_ context.Context, profileID string) error {
	if profileID != g.profileID {
		return errOperatorDenied
	}
	return nil
}

func TestMain(m *testing.M) {
	adminGate = testGate()
	os.Exit(m.Run())
}

// operatorClaims are verified-token claims of an operator-tenancy user.
func operatorClaims(roles ...string) *security.AuthenticationClaims {
	return &security.AuthenticationClaims{Roles: roles, ProfileID: "p1", TenantID: testOpTenant, PartitionID: testOpPartition}
}

// asVerified puts c on req as the claims of a verified token (what Frame's
// JWT authenticator does), with a Bearer header.
func asVerified(req *http.Request, c *security.AuthenticationClaims) *http.Request {
	req.Header.Set("Authorization", "Bearer x.y.z")
	ctx := security.VerifiedTokenClaimsToContext(c.ClaimsToContext(req.Context()), c)
	return req.WithContext(ctx)
}
