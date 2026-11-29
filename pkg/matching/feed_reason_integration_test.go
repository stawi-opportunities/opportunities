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
			Metadata: map[string]any{"path": "gap", "fit": map[string]any{"why": "Matches your 9 years as ICU Nurse · Nairobi, Kenya · Senior"}}},
		{MatchID: "m_plain", CandidateID: "c1", OpportunityID: "o_plain", Status: matching.StatusNew, Score: 0.8,
			Metadata: map[string]any{"path": "gap"}},
	}))
	page, err := s.ListOpportunitiesForCandidate(ctx, matching.ListOpportunitiesParams{
		CandidateID: "c1", Filter: matching.FilterMatches, Limit: 10, MinScore: 0.7,
	})
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	require.Equal(t, "Matches your 9 years as ICU Nurse · Nairobi, Kenya · Senior", page.Items[0].Reason)
	require.Empty(t, page.Items[1].Reason, "a match without seeker fit has no reason")
}
