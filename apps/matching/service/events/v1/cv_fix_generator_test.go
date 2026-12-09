package v1

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/cv"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

func fixIDs(fixes []PriorityFix) []string {
	out := make([]string, 0, len(fixes))
	for _, f := range fixes {
		out = append(out, f.FixID)
	}
	return out
}

// The fixes are worked out from the CV itself: its text and its work
// history, which the cv-extract stage now carries on CVExtractedV1.
func TestScorerFixes_ReadTheCVTextAndWorkHistory(t *testing.T) {
	gen := ScorerFixes{Scorer: cv.NewScorer(nil)}
	cases := []struct {
		name    string
		in      eventsv1.CVExtractedV1
		want    []string
		notWant []string
	}{
		{
			name: "a complete CV does not get told to add what it has",
			in: eventsv1.CVExtractedV1{
				CurrentTitle:  "Cook",
				StrongSkills:  []string{"baking", "menu planning"},
				ExtractedText: "Grace Achieng. Profile: cook with six years in hotel kitchens. Skills: baking, menu planning, food safety. Experience: head cook, Lakeside Hotel 2019-2024.",
				WorkHistory:   []eventsv1.CVWorkEntry{{Title: "Head cook", Company: "Lakeside Hotel", StartDate: "2019", EndDate: "2024", Summary: "Led a kitchen of 6 serving 200 meals a day."}},
			},
			notWant: []string{"add-summary", "add-skills-section", "add-work-history"},
		},
		{
			name: "a CV with no summary, skills or experience is told so",
			in: eventsv1.CVExtractedV1{
				CurrentTitle:  "Cook",
				ExtractedText: "Grace Achieng 0712 345 678 Kisumu",
			},
			want: []string{"add-summary", "add-skills-section", "add-work-history"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := gen.Generate(context.Background(), &tc.in)
			require.NoError(t, err)
			ids := fixIDs(got)
			for _, w := range tc.want {
				require.Contains(t, ids, w)
			}
			for _, nw := range tc.notWant {
				require.NotContains(t, ids, nw)
			}
		})
	}
}

// An envelope without the CV text (published before the text was carried)
// gives no fixes rather than fixes guessed from an empty CV.
func TestScorerFixes_NoTextGivesNoFixes(t *testing.T) {
	got, err := ScorerFixes{Scorer: cv.NewScorer(nil)}.Generate(context.Background(),
		&eventsv1.CVExtractedV1{CandidateID: "c", CurrentTitle: "Software engineer"})
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestScorerFixes_CarrySuggestions(t *testing.T) {
	got, err := ScorerFixes{Scorer: cv.NewScorer(nil)}.Generate(context.Background(), &eventsv1.CVExtractedV1{
		CurrentTitle:  "Backend software engineer",
		ExtractedText: "Summary: engineer. Skills: cobol.",
		WorkHistory:   []eventsv1.CVWorkEntry{{Title: "Engineer", Company: "Acme", Summary: "Worked on things."}},
	})
	require.NoError(t, err)
	var kw *PriorityFix
	for i := range got {
		if got[i].FixID == "add-keywords" {
			kw = &got[i]
		}
	}
	require.NotNil(t, kw, "fixes: %v", fixIDs(got))
	require.NotEmpty(t, kw.Suggestions)
}

func TestScorerFixes_NilScorerGivesNoFixes(t *testing.T) {
	got, err := ScorerFixes{}.Generate(context.Background(), &eventsv1.CVExtractedV1{ExtractedText: "x"})
	require.NoError(t, err)
	require.Empty(t, got)
}
