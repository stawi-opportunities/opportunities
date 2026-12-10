package business_test

import (
	"context"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/tests"
)

// An address is resolved to its profile-service contact with the ATS's own
// service token, from its home partition even when the request bound
// another: the same contact every time, and never a profile.
func TestProfileContacts_ResolvesTheAddressesContact(t *testing.T) {
	f := &tests.FakeProfile{}
	p := business.ProfileContacts{Client: f.Client(t, tests.ATSServiceToken())}
	bound, err := business.BindPartition(signedIn(employerID, "c-login"), "workspace-tenant", "workspace-partition")
	require.NoError(t, err)

	cases := []struct{ name, detail string }{
		{"email", "Invitee@Example.com"},
		{"phone", "+254712345678"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, err := p.ContactID(bound, tc.detail)
			require.NoError(t, err)
			require.Equal(t, f.ContactID(tc.detail), id)
			again, err := p.ContactID(context.Background(), " "+tc.detail+" ")
			require.NoError(t, err)
			require.Equal(t, id, again, "lookup-or-create: the same contact")
		})
	}
	require.Empty(t, f.Profiles, "contacts only, never a profile")
	for _, tok := range f.Tokens() {
		require.Equal(t, "Bearer "+tests.ATSServiceToken(), tok)
	}
}

func TestProfileContacts_FailsLoudly(t *testing.T) {
	f := &tests.FakeProfile{}
	p := business.ProfileContacts{Client: f.Client(t, tests.ATSServiceToken())}

	_, err := p.ContactID(context.Background(), "  ")
	require.Error(t, err, "no address")
	require.Empty(t, f.Tokens(), "nothing asked of service-profile")

	_, err = business.ProfileContacts{}.ContactID(context.Background(), "a@example.com")
	require.ErrorIs(t, err, models.ErrUnavailable, "no client")

	f.SetFail(true)
	_, err = p.ContactID(context.Background(), "a@example.com")
	require.Equal(t, connect.CodeUnavailable, connect.CodeOf(err), "service-profile down: an error, never an empty id")

	app := &tests.FakeProfile{}
	_, err = business.ProfileContacts{Client: app.Client(t, tests.AppToken(employerID))}.ContactID(context.Background(), "a@example.com")
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err), "a token without the profile audience is refused")
}
