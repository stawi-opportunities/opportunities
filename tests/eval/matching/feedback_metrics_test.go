package matchingeval

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func TestComputeFeedback_CoverageWidenAndGlaringMetrics(t *testing.T) {
	lab := func(id, label, reason string) matching.FeedbackLabel {
		vote := matching.VoteGood
		if label == matching.LabelNotRelevant {
			vote = matching.VoteNotForMe
		}
		return matching.FeedbackLabel{ListingID: id, Label: label, Vote: vote, Reason: reason}
	}
	results := []FeedbackCaseResult{
		{
			Case: matching.FeedbackEvalCase{CaseID: "a", Labels: []matching.FeedbackLabel{
				lab("j1", matching.LabelRelevant, ""),
				lab("j2", matching.LabelNotRelevant, matching.ReasonWrongField),
				lab("j3", matching.LabelNotRelevant, matching.ReasonPay),
			}},
			Shown:          []string{"j1", "j2", "jx"},
			Widened:        []matching.Widening{{Kind: matching.WidenLevelBelow}},
			WidenedMatches: 1,
		},
		{
			Case: matching.FeedbackEvalCase{CaseID: "b", Labels: []matching.FeedbackLabel{
				lab("j4", matching.LabelRelevant, ""),
			}},
			Widened:        []matching.Widening{{Kind: matching.WidenRemote}},
			WidenedMatches: 2,
		},
		{Case: matching.FeedbackEvalCase{CaseID: "c", Labels: []matching.FeedbackLabel{
			lab("j5", matching.LabelRelevant, ""),
		}}, Skipped: "no usable profile"},
	}
	m := ComputeFeedback(results, func(string) bool { return true })
	require.Equal(t, 3, m.Cases)
	require.Equal(t, 1, m.Skipped)
	require.Equal(t, 5, m.Labels)
	require.Equal(t, 4, m.InCatalogue, "labels of a skipped case are not graded")
	require.Equal(t, 2, m.ShownLabelled)
	require.Equal(t, 0.5, m.PrecisionAt10)
	require.Equal(t, 0.5, m.NotForMeLeakAt10, "j2 is shown while j3 is not")
	require.Equal(t, 0.5, m.GoodRecallAt10, "j1 shown, j4 in empty shortlist, j5 skipped")
	require.Equal(t, 1, m.EmptyCases)
	require.Equal(t, 0.5, m.EmptyRate, "empty cases over ranked cases")
	require.Equal(t, 2, m.WidenCases)
	require.Equal(t, 3, m.WidenMatches)
	require.Equal(t, 0.5, m.GlaringAt10, "wrong-field is glaring; pay is not")
	require.Empty(t, ComputeFeedback(nil, func(string) bool { return true }).EmptyRate, "no cases has zero rate")
}
