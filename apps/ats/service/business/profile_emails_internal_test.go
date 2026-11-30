package business

import (
	"testing"

	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"github.com/stretchr/testify/require"
)

// Only verified email contacts bind an invite: an unverified address (one
// anybody could add to their profile) or a phone number never does.
func TestVerifiedEmails(t *testing.T) {
	got := verifiedEmails([]*profilev1.ContactObject{
		{Type: profilev1.ContactType_EMAIL, Detail: " Owner@Example.com ", Verified: true},
		{Type: profilev1.ContactType_EMAIL, Detail: "claimed@example.com", Verified: false},
		{Type: profilev1.ContactType_MSISDN, Detail: "+254700000000", Verified: true},
		{Type: profilev1.ContactType_EMAIL, Detail: "", Verified: true},
		nil,
	})
	require.Equal(t, []string{"owner@example.com"}, got)
}
