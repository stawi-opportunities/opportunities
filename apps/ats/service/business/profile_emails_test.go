package business_test

import (
	"context"
	"testing"

	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/tests"
)

const employerID = "dc6l7q6ej6bg009brum0"

// newProfile is service-profile holding the employer's profile, homed in
// the platform root: the email they signed in with and one they added.
func newProfile() *tests.FakeProfile {
	return &tests.FakeProfile{Profiles: map[string]*profilev1.ProfileObject{
		employerID: {Id: employerID, Contacts: []*profilev1.ContactObject{
			{Id: "c-login", Type: profilev1.ContactType_EMAIL, Detail: "Me@Example.com"},
			{Id: "c-other", Type: profilev1.ContactType_EMAIL, Detail: "added@example.com"},
		}},
	}}
}

// signedIn is a Stawi CV user's request: their claims and their app token,
// which carries no profile audience.
func signedIn(profileID, contactID string) context.Context {
	c := &security.AuthenticationClaims{TenantID: "d7gi6lkpf2t67dlsqre0", PartitionID: "d7gi6lkpf2t67dlsqreg", ContactID: contactID}
	c.Subject = profileID
	return security.JwtToContext(c.ClaimsToContext(context.Background()), tests.AppToken(profileID))
}

// Production regression: the employer's app token has no profile audience,
// so service-profile refused it ("token has invalid audience") and no
// employer could create a workspace, accept an invite or post. The read now
// goes with the ATS's own service token, never the caller's.
func TestProfileEmails_AppTokenWithoutProfileAudience_ReadsOwnProfile(t *testing.T) {
	f := newProfile()
	p := business.ProfileEmails{Client: f.Client(t, tests.ATSServiceToken())}

	got, err := p.VerifiedContacts(signedIn(employerID, "c-login"), employerID)
	require.NoError(t, err)
	require.Equal(t, []string{"me@example.com"}, got.Emails, "the sign-in email only; an added one is not proven")
	require.Equal(t, []string{"Bearer " + tests.ATSServiceToken()}, f.Auth, "the ATS's service token, never the caller's")
}

// The fake refuses what service-profile refuses: forwarding the caller's
// app token (the old behaviour) fails with "invalid audience".
func TestProfileEmails_AppTokenIsRefusedByServiceProfile(t *testing.T) {
	f := newProfile()
	p := business.ProfileEmails{Client: f.Client(t, tests.AppToken(employerID))}

	_, err := p.VerifiedContacts(signedIn(employerID, "c-login"), employerID)
	require.ErrorIs(t, err, models.ErrUnavailable)
	require.Equal(t, connect.CodeUnauthenticated, connect.CodeOf(err))
}

// A request bound to a workspace or the Stawi CV partition still reads the
// profile: the call goes out in the service account's home partition,
// where profiles are homed and its grant is, not the bound one.
func TestProfileEmails_ReadsFromTheHomePartition(t *testing.T) {
	f := newProfile()
	p := business.ProfileEmails{Client: f.Client(t, tests.ATSServiceToken())}
	bound, err := business.BindPartition(signedIn(employerID, "c-login"), "workspace-tenant", "workspace-partition")
	require.NoError(t, err)
	require.NotNil(t, util.GetTenancy(bound), "fixture: the request names a partition")

	got, err := p.VerifiedContacts(bound, employerID)
	require.NoError(t, err)
	require.Equal(t, []string{"me@example.com"}, got.Emails)
}

// A caller only ever reads their own profile; refusals never reach
// service-profile.
func TestProfileEmails_RefusesAnyoneButTheCaller(t *testing.T) {
	cases := []struct {
		name      string
		ctx       context.Context
		profileID string
	}{
		{"another person's profile", signedIn("me", "c-login"), employerID},
		{"no profile id", signedIn("", "c-login"), ""},
		{"no claims", security.JwtToContext(context.Background(), tests.AppToken(employerID)), employerID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newProfile()
			p := business.ProfileEmails{Client: f.Client(t, tests.ATSServiceToken())}
			_, err := p.VerifiedContacts(tc.ctx, tc.profileID)
			require.ErrorIs(t, err, models.ErrForbidden)
			require.Empty(t, f.Auth, "a refusal never reaches service-profile")
		})
	}
}

func TestProfileEmails_SaysWhatItCannotProve(t *testing.T) {
	f := newProfile()
	p := business.ProfileEmails{Client: f.Client(t, tests.ATSServiceToken())}

	_, err := p.VerifiedContacts(signedIn("gone", "c-login"), "gone")
	require.ErrorIs(t, err, models.ErrUnavailable, "NotFound on one's own profile is an error, not \"no emails\"")

	got, err := p.VerifiedContacts(signedIn(employerID, ""), employerID)
	require.NoError(t, err)
	require.Empty(t, got.Emails, "no sign-in contact in the token: nothing proven")
	require.Empty(t, got.Phones)

	f.Fail = true
	_, err = p.VerifiedContacts(signedIn(employerID, "c-login"), employerID)
	require.ErrorIs(t, err, models.ErrUnavailable, "service-profile down: say so, do not guess")

	_, err = business.ProfileEmails{}.VerifiedContacts(signedIn(employerID, "c-login"), employerID)
	require.ErrorIs(t, err, models.ErrUnavailable, "no client")
}
