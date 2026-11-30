//go:build integration

package v1

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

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
