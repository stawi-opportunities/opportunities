package repository

import (
	"strings"
	"testing"
	"time"

	"github.com/lib/pq"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

func TestEncodeSourceColumns(t *testing.T) {
	at := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		col  string
		in   any
		want any
	}{
		{"kinds slice becomes a postgres array", "kinds", []string{"job", "scholarship"}, pq.StringArray{"job", "scholarship"}},
		{"kinds array kept", "kinds", pq.StringArray{"job"}, pq.StringArray{"job"}},
		{"required map as json", "required_attributes_by_kind", map[string][]string{"job": {"title"}}, `{"job":["title"]}`},
		{"nil required map is the empty object", "required_attributes_by_kind", map[string][]string(nil), "{}"},
		{"report pointer as json", "verification_report", &domain.VerificationReport{URLValid: true}, nil},
		{"nil report is NULL", "verification_report", (*domain.VerificationReport)(nil), nil},
		{"other columns untouched", "last_verified_at", at, at},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := encodeSourceColumns(map[string]any{tc.col: tc.in})
			require.NoError(t, err)
			if tc.col == "verification_report" && tc.in.(*domain.VerificationReport) != nil {
				require.IsType(t, "", got[tc.col])
				require.Contains(t, got[tc.col], `"url_valid":true`)
				return
			}
			require.Equal(t, tc.want, got[tc.col])
		})
	}
}

// A discovery_evidence update stores only http(s) URLs and leaves the
// caller's value alone.
func TestEncodeSourceColumns_DiscoveryEvidenceKeepsOnlyHTTPURLs(t *testing.T) {
	ev := &domain.DiscoveryEvidence{
		TermsURL:   "JavaScript:alert(1)",
		SampleURLs: []string{"data:text/html,x", "https://acme.co.ke/jobs/1", "//evil.com/x"},
	}
	got, err := encodeSourceColumns(map[string]any{"discovery_evidence": ev})
	require.NoError(t, err)
	text, ok := got["discovery_evidence"].(string)
	require.True(t, ok)
	require.NotContains(t, strings.ToLower(text), "javascript:")
	require.NotContains(t, text, "data:")
	require.NotContains(t, text, "evil.com")
	require.Contains(t, text, `"sample_urls":["https://acme.co.ke/jobs/1"]`)
	require.Equal(t, "JavaScript:alert(1)", ev.TermsURL, "the caller's evidence is not mutated")

	got, err = encodeSourceColumns(map[string]any{"discovery_evidence": (*domain.DiscoveryEvidence)(nil)})
	require.NoError(t, err)
	require.Nil(t, got["discovery_evidence"])
}
