package business_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// fakeProfile behaves like service-profile: a profile is visible to the
// subject reading itself (any partition), and to a service account only in
// the partition it lives in, which for a first sign-in is the platform root.
type fakeProfile struct {
	profilev1connect.UnimplementedProfileServiceHandler
	auth, tenantHdr, partitionHdr string
}

func (f *fakeProfile) GetById(ctx context.Context, req *profilev1.GetByIdRequest) (*profilev1.GetByIdResponse, error) {
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		f.auth = info.RequestHeader().Get("Authorization")
		f.tenantHdr = info.RequestHeader().Get("X-Tenant-Id")
		f.partitionHdr = info.RequestHeader().Get("X-Partition-Id")
	}
	if f.auth != "Bearer user-jwt" {
		// Anyone but the subject, from the Stawi CV partition: hidden.
		return nil, connect.NewError(connect.CodeNotFound, "profile not found")
	}
	if req.GetId() == "gone" {
		return nil, connect.NewError(connect.CodeNotFound, "profile not found")
	}
	// As deployed: contacts come back with verification hidden.
	return &profilev1.GetByIdResponse{Data: &profilev1.ProfileObject{Id: req.GetId(), Contacts: []*profilev1.ContactObject{
		{Id: "c-login", Type: profilev1.ContactType_EMAIL, Detail: "Me@Example.com"},
		{Id: "c-other", Type: profilev1.ContactType_EMAIL, Detail: "added@example.com"},
	}}}, nil
}

func profileClient(t *testing.T, f *fakeProfile) profilev1connect.ProfileServiceClient {
	server := connect.NewServer()
	profilev1connect.RegisterProfileServiceHandler(server, f)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return profilev1connect.NewProfileServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
}

func signedIn(profileID, contactID, jwt string) context.Context {
	c := &security.AuthenticationClaims{TenantID: "d7gi6lkpf2t67dlsqre0", PartitionID: "d7gi6lkpf2t67dlsqreg", ContactID: contactID}
	c.Subject = profileID
	ctx := c.ClaimsToContext(context.Background())
	if jwt != "" {
		ctx = security.JwtToContext(ctx, jwt)
	}
	return ctx
}

// Production regression: the employer's profile lives in the platform root
// (authentication created it there at first sign-in). Read with the
// employer's own token it is found, and the sign-in email counts as
// verified though service-profile hides contact verification.
func TestProfileEmails_ReadsOwnProfileWithTheCallersToken(t *testing.T) {
	f := &fakeProfile{}
	p := business.ProfileEmails{Client: profileClient(t, f)}
	got, err := p.VerifiedContacts(signedIn("dc6l7q6ej6bg009brum0", "c-login", "user-jwt"), "dc6l7q6ej6bg009brum0")
	require.NoError(t, err)
	require.Equal(t, []string{"me@example.com"}, got.Emails, "the sign-in email only; an added one is not proven")
	require.Equal(t, "Bearer user-jwt", f.auth, "the caller's own token")
	require.Empty(t, f.tenantHdr, "no tenancy headers: service-profile lifts tenancy for the subject")
	require.Empty(t, f.partitionHdr)
}

func TestProfileEmails_RefusesWhatItCannotProve(t *testing.T) {
	f := &fakeProfile{}
	p := business.ProfileEmails{Client: profileClient(t, f)}

	_, err := p.VerifiedContacts(signedIn("me", "c-login", "user-jwt"), "someone-else")
	require.ErrorIs(t, err, models.ErrForbidden, "only the caller's own emails")

	_, err = p.VerifiedContacts(signedIn("me", "c-login", ""), "me")
	require.ErrorIs(t, err, models.ErrUnavailable, "no caller token: say so, do not guess")

	_, err = p.VerifiedContacts(signedIn("gone", "c-login", "user-jwt"), "gone")
	require.ErrorIs(t, err, models.ErrUnavailable, "NotFound on one's own profile is an error, not \"no emails\"")

	got, err := p.VerifiedContacts(signedIn("me", "", "user-jwt"), "me")
	require.NoError(t, err)
	require.Empty(t, got.Emails, "no sign-in contact in the token: nothing proven")
	require.Empty(t, got.Phones)
}
