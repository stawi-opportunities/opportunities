//go:build integration

package matching_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

func TestListOpportunities_CarriesTheWhyLine(t *testing.T) {
	db, ctx := setupStoreDB(t)
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
		VALUES ('o_why', 'o_why', 'job', 'ICU Nurse', 'https://x.test/o', 'active', false),
		       ('o_plain', 'o_plain', 'job', 'Nurse', 'https://x.test/p', 'active', false)`)
	require.NoError(t, err)
	s := matching.NewStore(db)
	require.NoError(t, s.UpsertMatches(ctx, []matching.Match{
		{MatchID: "m_why", CandidateID: "c1", OpportunityID: "o_why", Status: matching.StatusNew, Score: 0.9,
			Metadata: map[string]any{"path": "gap", "fit": map[string]any{
				"why": "Matches your 9 years as ICU Nurse · Nairobi, Kenya · Senior",
				"explanation": matching.FitExplanation{
					Summary: "1 requirement matched from your CV/profile; 1 soft gap to check.",
					RequirementsMet: []matching.FitRequirement{{
						Requirement: "nurse", Evidence: "Your CV/profile mentions \"nurse\"", Source: "candidate_profile_or_cv",
					}},
					Gaps: []matching.FitGap{{
						Requirement: "icu", Kind: matching.FitGapSoft,
						Evidence: "\"icu\" was not found in your CV or profile text.",
						Action:   "If you have real experience with \"icu\", add it to your CV and skills.",
					}},
					WhyNow: matching.FitWhyNow{Reason: matching.WhyNowProfilePreferences},
				},
			}}},
		{MatchID: "m_plain", CandidateID: "c1", OpportunityID: "o_plain", Status: matching.StatusNew, Score: 0.8,
			Metadata: map[string]any{"path": "gap"}},
	}))
	page, err := s.ListOpportunitiesForCandidate(ctx, matching.ListOpportunitiesParams{
		CandidateID: "c1", Filter: matching.FilterMatches, Limit: 10, MinScore: 0.7,
	})
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	require.Equal(t, "Matches your 9 years as ICU Nurse · Nairobi, Kenya · Senior", page.Items[0].Reason)
	require.Equal(t, matching.FallbackFitReason, page.Items[1].Reason, "a visible match without seeker fit gets the explicit fallback")
	require.NotNil(t, page.Items[0].FitExplanation)
	require.Len(t, page.Items[0].FitExplanation.RequirementsMet, 1)
	require.Len(t, page.Items[0].FitExplanation.Gaps, 1)
	require.Equal(t, matching.FitGapSoft, page.Items[0].FitExplanation.Gaps[0].Kind)
	require.Equal(t, matching.WhyNowProfilePreferences, page.Items[0].FitExplanation.WhyNow.Reason)
	require.NotEmpty(t, page.Items[0].FitExplanation.WhyNow.Explanation)
	require.Nil(t, page.Items[1].FitExplanation, "a match without an explanation has none")
}

func TestListOpportunities_ExplanationWhyNowUsesActiveRecommendation(t *testing.T) {
	db, ctx := setupStoreDB(t)
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
		VALUES ('o_rec', 'o_rec', 'job', 'ICU Nurse', 'https://x.test/r', 'active', false)`)
	require.NoError(t, err)
	s := matching.NewStore(db)
	_, err = s.UpsertMatch(ctx, matching.Match{
		MatchID: "m_rec", CandidateID: "c2", OpportunityID: "o_rec", Status: matching.StatusNew, Score: 0.9,
		Metadata: map[string]any{"path": "gap", "fit": map[string]any{
			"why": "Matches your 9 years as ICU Nurse",
			"explanation": matching.FitExplanation{
				Summary: "1 requirement matched from your CV/profile.",
				WhyNow:  matching.FitWhyNow{Reason: matching.WhyNowProfilePreferences},
			},
		}},
	})
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_recommendations
		(id, candidate_id, opportunity_id, match_id, batch_id, status)
		VALUES ('r_rec', 'c2', 'o_rec', 'm_rec', 'b1', 'pending')`)
	require.NoError(t, err)

	page, err := s.ListOpportunitiesForCandidate(ctx, matching.ListOpportunitiesParams{
		CandidateID: "c2", Filter: matching.FilterMatches, Limit: 10, MinScore: 0.7,
	})
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.NotNil(t, page.Items[0].FitExplanation)
	require.Equal(t, matching.WhyNowActiveRecommendation, page.Items[0].FitExplanation.WhyNow.Reason)
}
