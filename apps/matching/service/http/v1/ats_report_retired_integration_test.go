//go:build integration

package v1

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// The ATS report's SQL fallback (used when the match store is unavailable)
// must not feed retired matches into the report.
func TestLoadMatchedJobs_FallbackExcludesRetired(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	for _, id := range []string{"a_keep", "a_gone", "a_dis"} {
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
			VALUES ($1::varchar(20), $1::text, 'job', $1::text, 'https://x.test/'||$1::text, 'active', false)`, id)
		require.NoError(t, err)
	}
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score) VALUES
		('m1', 'c', 'a_keep', 'new', 0.8), ('m2', 'c', 'a_gone', 'retired', 0.95), ('m3', 'c', 'a_dis', 'dismissed', 0.9)`)
	require.NoError(t, err)

	got := loadMatchedJobs(ctx, ATSReportDeps{DB: db}, "c", 10, nil)
	require.Len(t, got, 1)
	require.Equal(t, "a_keep", got[0].OpportunityID)
}

// Listings the candidate marked "not for me" never reach the paid ATS
// report, through the match store or the SQL fallback (as the RLS-bound
// runtime role, so the vote is really read).
func TestLoadMatchedJobs_LeavesOutNotForMe(t *testing.T) {
	ctx := context.Background()
	owner, app := testhelpers.PostgresWithAppRole(t, ctx)
	for _, id := range []string{"a_keep", "a_nfm"} {
		_, err := owner.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
			VALUES ($1::varchar(20), $1::text, 'job', $1::text, 'https://x.test/'||$1::text, 'active', false)`, id)
		require.NoError(t, err)
	}
	_, err := owner.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score) VALUES
		('m1', 'c', 'a_keep', 'new', 0.8), ('m2', 'c', 'a_nfm', 'new', 0.95)`)
	require.NoError(t, err)
	_, err = matching.NewFeedbackStore(app).Put(ctx, matching.FeedbackInput{CandidateID: "c", OpportunityID: "a_nfm", Vote: matching.VoteNotForMe})
	require.NoError(t, err)

	for name, deps := range map[string]ATSReportDeps{
		"store":    {DB: app, Matches: matching.NewStore(app)},
		"fallback": {DB: app},
	} {
		got := loadMatchedJobs(ctx, deps, "c", 10, nil)
		require.Len(t, got, 1, name)
		require.Equal(t, "a_keep", got[0].OpportunityID, name)
	}
}

// A job that closed after it was matched never reaches the report, through
// the match store or the SQL fallback.
func TestLoadMatchedJobs_LeavesOutClosed(t *testing.T) {
	ctx := context.Background()
	owner, app := testhelpers.PostgresWithAppRole(t, ctx)
	for _, id := range []string{"a_keep", "a_past", "a_hidden"} {
		_, err := owner.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
			VALUES ($1::varchar(20), $1::text, 'job', $1::text, 'https://x.test/'||$1::text, 'active', false)`, id)
		require.NoError(t, err)
		_, err = owner.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
			VALUES ('m-'||$1::text, 'c', $1::text, 'new', 0.8)`, id)
		require.NoError(t, err)
	}
	_, err := owner.ExecContext(ctx, `UPDATE opportunities SET hidden = canonical_id = 'a_hidden',
		deadline = CASE WHEN canonical_id = 'a_past' THEN now() - interval '1 second' END`)
	require.NoError(t, err)

	for name, deps := range map[string]ATSReportDeps{
		"store":    {DB: app, Matches: matching.NewStore(app)},
		"fallback": {DB: app},
	} {
		got := loadMatchedJobs(ctx, deps, "c", 10, nil)
		require.Len(t, got, 1, name)
		require.Equal(t, "a_keep", got[0].OpportunityID, name)
	}
}

// The report scores the jobs on the CV page: a CV with dated work history is
// never told to add some.
func TestLoadCVForScore_ReadsWorkHistory(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, current_title, work_history)
		VALUES ('c', 'c', 'Nurse', '[{"company":"Test Hospital","title":"Nurse","start_date":"2021-01","summary":"- Led 12 nurses"}]')`)
	require.NoError(t, err)

	_, fields := loadCVForScore(ctx, db, "c")
	require.Len(t, fields.WorkHistory, 1)
	require.Equal(t, "Test Hospital", fields.WorkHistory[0].Company)
	require.Equal(t, "2021-01", fields.WorkHistory[0].StartDate)
}
