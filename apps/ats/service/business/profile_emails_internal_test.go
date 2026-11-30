package business

import (
	"testing"

	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"github.com/stretchr/testify/require"
)

// The verified emails are the contact the person signed in with (proved by
// OTP or an identity provider) and any contact reported verified. An
// unverified address anybody could add to their profile never counts, nor
// does a phone number, even the sign-in one.
func TestVerifiedEmails(t *testing.T) {
	got := verifiedEmails([]*profilev1.ContactObject{
		{Id: "c-login", Type: profilev1.ContactType_EMAIL, Detail: " Owner@Example.com "},
		{Id: "c-ok", Type: profilev1.ContactType_EMAIL, Detail: "work@example.com", Verified: true},
		{Id: "c-claimed", Type: profilev1.ContactType_EMAIL, Detail: "claimed@example.com"},
		{Id: "c-phone", Type: profilev1.ContactType_MSISDN, Detail: "+254700000000", Verified: true},
		{Id: "c-empty", Type: profilev1.ContactType_EMAIL, Detail: "", Verified: true},
		{Id: "c-dup", Type: profilev1.ContactType_EMAIL, Detail: "owner@example.com", Verified: true},
		nil,
	}, "c-login")
	require.Equal(t, []string{"owner@example.com", "work@example.com"}, got)

	require.Empty(t, verifiedEmails([]*profilev1.ContactObject{
		{Id: "c-phone", Type: profilev1.ContactType_MSISDN, Detail: "+254700000000"},
	}, "c-phone"), "a phone sign-in proves no email")
	require.Empty(t, verifiedEmails([]*profilev1.ContactObject{
		{Id: "c-x", Type: profilev1.ContactType_EMAIL, Detail: "x@example.com"},
	}, ""), "no sign-in contact, nothing verified")
}
