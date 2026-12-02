package v1

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Onboarding used to store JSON arrays in these columns; the digest must
// read the first entry of either form.
func TestDigestReadsBothListForms(t *testing.T) {
	cases := []struct {
		countries, languages string
		wantCountry, wantLoc string
	}{
		{"", "", "", "en"},
		{"KE, UG", "sw, en", "KE", "sw"},
		{`["TZ","KE"]`, `["sw","en"]`, "TZ", "sw"},
		{"[]", "[]", "", "en"},
	}
	for _, tc := range cases {
		r := &domain.CandidateProfile{PreferredCountries: tc.countries, Languages: tc.languages}
		require.Equal(t, tc.wantCountry, primaryCountry(r), tc.countries)
		require.Equal(t, tc.wantLoc, deriveLocale(r), tc.languages)
	}
}
