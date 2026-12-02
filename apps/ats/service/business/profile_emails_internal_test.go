package business

import (
	"testing"

	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"github.com/stretchr/testify/require"
)

// Verified contacts are the one the person signed in with (proved by OTP or
// an identity provider) and any contact reported verified. An unverified
// address anybody could add to their profile never counts.
func TestVerifiedContacts(t *testing.T) {
	got := verifiedContacts([]*profilev1.ContactObject{
		{Id: "c-login", Type: profilev1.ContactType_EMAIL, Detail: " Owner@Example.com "},
		{Id: "c-ok", Type: profilev1.ContactType_EMAIL, Detail: "work@example.com", Verified: true},
		{Id: "c-claimed", Type: profilev1.ContactType_EMAIL, Detail: "claimed@example.com"},
		{Id: "c-phone", Type: profilev1.ContactType_MSISDN, Detail: "+254700000000", Verified: true},
		{Id: "c-phone2", Type: profilev1.ContactType_MSISDN, Detail: "+254711111111"},
		{Id: "c-empty", Type: profilev1.ContactType_EMAIL, Detail: "", Verified: true},
		{Id: "c-dup", Type: profilev1.ContactType_EMAIL, Detail: "owner@example.com", Verified: true},
		nil,
	}, "c-login")
	require.Equal(t, []string{"owner@example.com", "work@example.com"}, got.Emails)
	require.Equal(t, []string{"+254700000000"}, got.Phones, "an unproven phone does not count")

	phone := verifiedContacts([]*profilev1.ContactObject{
		{Id: "c-phone", Type: profilev1.ContactType_MSISDN, Detail: "+254700000000"},
		{Id: "c-x", Type: profilev1.ContactType_EMAIL, Detail: "x@example.com"},
	}, "c-phone")
	require.Empty(t, phone.Emails, "a phone sign-in proves no email")
	require.Equal(t, []string{"+254700000000"}, phone.Phones, "but proves the phone")

	require.Empty(t, verifiedContacts([]*profilev1.ContactObject{
		{Id: "c-x", Type: profilev1.ContactType_EMAIL, Detail: "x@example.com"},
	}, ""), "no sign-in contact, nothing verified")
}
