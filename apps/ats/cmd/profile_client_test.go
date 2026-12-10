package main

import (
	"context"
	"strings"
	"testing"

	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"

	atsconfig "github.com/stawi-opportunities/opportunities/apps/ats/config"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/tests"
)

// The production profile client carries this service's credentials only:
// with none configured, the caller's app token on the context still never
// reaches service-profile.
func TestNewProfileClient_NeverForwardsTheCallersToken(t *testing.T) {
	f := &tests.FakeProfile{Profiles: map[string]*profilev1.ProfileObject{"prof_1": {Id: "prof_1"}}}
	cli, err := newProfileClient(context.Background(), &struct{}{}, f.Serve(t))
	require.NoError(t, err)
	emails := business.ProfileEmails{Client: cli}

	c := &security.AuthenticationClaims{TenantID: "d7gi6lkpf2t67dlsqre0", PartitionID: "d7gi6lkpf2t67dlsqreg", ContactID: "c-1"}
	c.Subject = "prof_1"
	appToken := tests.AppToken("prof_1")
	ctx := security.JwtToContext(c.ClaimsToContext(context.Background()), appToken)
	ctx, err = business.BindPartition(ctx, "workspace-tenant", "workspace-partition")
	require.NoError(t, err)

	// No service credentials are configured in the test, so the fake
	// refuses the call; what matters is what the call carried.
	_, err = emails.VerifiedContacts(ctx, "prof_1")
	require.Error(t, err)
	tokens := f.Tokens()
	require.Len(t, tokens, 1)
	require.False(t, strings.Contains(tokens[0], appToken), "the caller's token is never forwarded")
}

func TestSetupProfileEmails_RequiredWithJWT(t *testing.T) {
	_, err := setupProfileEmails(context.Background(), &atsconfig.Config{AuthRequireJWT: true})
	require.Error(t, err)
	emails, err := setupProfileEmails(context.Background(), &atsconfig.Config{})
	require.NoError(t, err)
	require.Nil(t, emails, "dev without service-profile: no verifier")
}
