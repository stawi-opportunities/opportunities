package matching_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func TestMatchReason_PrefersPersistedWhyThenSummaryThenExplicitFallback(t *testing.T) {
	exp := &matching.FitExplanation{Summary: "2 requirements matched from your CV/profile."}
	cases := []struct {
		name string
		why  string
		exp  *matching.FitExplanation
		want string
	}{
		{"persisted why wins", "Matches your 4 years as Backend Engineer", exp, "Matches your 4 years as Backend Engineer"},
		{"summary when why missing", "  ", exp, "2 requirements matched from your CV/profile."},
		{"explicit fallback when both missing", "", nil, matching.FallbackFitReason},
		{"explicit fallback for empty explanation", "", &matching.FitExplanation{}, matching.FallbackFitReason},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, matching.MatchReason(tc.why, tc.exp))
		})
	}
	require.NotEmpty(t, matching.FallbackFitReason)
}

func TestFitFromMetadata_ReadsPersistedWhyAndExplanation(t *testing.T) {
	md := map[string]any{
		"fit": map[string]any{
			"why": "Matches your 4 years as Backend Engineer · Nairobi, Kenya · Senior",
			"explanation": map[string]any{
				"summary": "1 requirement matched from your CV/profile.",
				"requirements_met": []any{
					map[string]any{"requirement": "go", "evidence": `Your skills list includes "go"`, "source": "skills"},
				},
				"why_now": map[string]any{
					"reason":      matching.WhyNowProfilePreferences,
					"explanation": "Shown because this role matches your CV and job preferences.",
				},
			},
		},
	}
	why, exp := matching.FitFromMetadata(md)
	require.Equal(t, "Matches your 4 years as Backend Engineer · Nairobi, Kenya · Senior", why)
	require.NotNil(t, exp)
	require.Equal(t, "1 requirement matched from your CV/profile.", exp.Summary)
	require.Len(t, exp.RequirementsMet, 1)
	require.Equal(t, "go", exp.RequirementsMet[0].Requirement)
	require.Equal(t, matching.WhyNowProfilePreferences, exp.WhyNow.Reason)

	why, exp = matching.FitFromMetadata(map[string]any{})
	require.Empty(t, why)
	require.Nil(t, exp)
	why, exp = matching.FitFromMetadata(map[string]any{"fit": "not-an-object"})
	require.Empty(t, why)
	require.Nil(t, exp)
}
