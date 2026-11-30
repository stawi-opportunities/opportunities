//go:build eval

package matchingeval

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func TestLoadFeedbackCases(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "cases.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(`{"case_id":"fb-1","features":{"titles":["Accountant"],"band":2,"home_country":"KE"},"labels":[{"listing_id":"o1","label":"relevant","vote":"good"}]}

{"case_id":"fb-2","features":{"titles":["Nurse"],"band":3},"labels":[{"listing_id":"o2","label":"not_relevant","vote":"not_for_me","reason":"pay"}]}
`), 0o600))
	cases, err := LoadFeedbackCases(path)
	require.NoError(t, err)
	require.Len(t, cases, 2)
	require.Equal(t, "KE", cases[0].Features.Seeker().HomeCountry)
	require.Equal(t, "pay", cases[1].Labels[0].Reason)

	require.NoError(t, os.WriteFile(path, []byte(`{"case_id":"fb-1","labels":[]}`+"\n"), 0o600))
	_, err = LoadFeedbackCases(path)
	require.Error(t, err)
	require.NoError(t, os.WriteFile(path, []byte("not json\n"), 0o600))
	_, err = LoadFeedbackCases(path)
	require.Error(t, err)
}

func TestComputeFeedback(t *testing.T) {
	lab := func(id, label string) matching.FeedbackLabel {
		return matching.FeedbackLabel{ListingID: id, Label: label}
	}
	results := []FeedbackCaseResult{
		{Case: matching.FeedbackEvalCase{CaseID: "a", Labels: []matching.FeedbackLabel{
			lab("g1", matching.LabelRelevant), lab("g2", matching.LabelRelevant), lab("n1", matching.LabelNotRelevant), lab("gone", matching.LabelRelevant),
		}}, Shown: []string{"g1", "x", "n1"}},
		{Case: matching.FeedbackEvalCase{CaseID: "b", Labels: []matching.FeedbackLabel{lab("n2", matching.LabelNotRelevant)}}, Shown: []string{"y"}},
		{Case: matching.FeedbackEvalCase{CaseID: "c", Labels: []matching.FeedbackLabel{lab("g3", matching.LabelRelevant)}}, Skipped: "no usable profile"},
	}
	inCat := func(id string) bool { return id != "gone" }
	m := ComputeFeedback(results, inCat)
	require.Equal(t, FeedbackMetrics{Cases: 3, Skipped: 1, Labels: 6, InCatalogue: 4, ShownLabelled: 2,
		PrecisionAt10: 0.5, NotForMeLeakAt10: 0.5, GoodRecallAt10: 0.5}, m)
	require.Contains(t, FeedbackReport(m, results), "g1 relevant ( ): rank 1")
	require.Equal(t, FeedbackMetrics{}, ComputeFeedback(nil, inCat))
}
