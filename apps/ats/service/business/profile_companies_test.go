package business_test

import (
	"context"
	"testing"

	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/tests"
)

func companySignedIn(profileID string) context.Context {
	c := &security.AuthenticationClaims{TenantID: "d7gi6lkpf2t67dlsre0", PartitionID: "d7gi6lkpf2t67dlsqreg"}
	c.Subject = profileID
	return security.JwtToContext(c.ClaimsToContext(context.Background()), tests.AppToken(profileID))
}

func TestProfileCompanies_CreateReadUpdate(t *testing.T) {
	f := &tests.FakeProfile{Profiles: map[string]*profilev1.ProfileObject{}}
	p := business.ProfileCompanies{Client: f.Client(t, tests.ATSServiceToken())}
	ctx := companySignedIn("employer-1")

	in := business.CompanyProfileInput{
		Name: "Acme Dairies", LogoURL: "https://cdn.acme.example/logo.png",
		Description: "A dairy co-operative.", Website: "https://acme.example",
		Industry: "Dairy", Country: "KE", City: "Nakuru",
	}
	id, err := p.CreateProfile(ctx, "opportunities-ats:company:acme", in)
	require.NoError(t, err)
	require.NotEmpty(t, id)

	// The same external reference returns the same profile (never a duplicate).
	again, err := p.CreateProfile(ctx, "opportunities-ats:company:acme", in)
	require.NoError(t, err)
	require.Equal(t, id, again)

	got, err := p.GetProfile(ctx, id)
	require.NoError(t, err)
	require.Equal(t, id, got.ProfileID)
	require.Equal(t, in, got.CompanyProfileInput)

	in.LogoURL = ""
	in.Description = "A farmer-owned dairy co-operative."
	require.NoError(t, p.UpdateProfile(ctx, id, in))
	got, err = p.GetProfile(ctx, id)
	require.NoError(t, err)
	require.Equal(t, in, got.CompanyProfileInput, "an empty logo clears the previous one")
	for _, token := range f.Tokens() {
		require.Equal(t, "Bearer "+tests.ATSServiceToken(), token, "every call uses the ATS service token")
	}
}
