//go:build integration

package pgsearch_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/pgsearch"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Neither the match search nor the weekly new-jobs email returns a listing
// that has closed; one whose date-only deadline is today is still open.
func TestSearch_LeavesOutClosedListings(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id, slug, kind, title, apply_url, status, hidden, posted_at, embedding, deadline)
		SELECT id, id, 'job', 'Cook', 'https://x.test/'||id, 'active', false, now() - interval '1 hour',
		       array_fill(0.1::real, ARRAY[1024])::vector, deadline
		FROM (VALUES
			('none', NULL::timestamptz),
			('later', now() + interval '1 hour'),
			('today', date_trunc('day', now(), 'UTC')),
			('yesterday', date_trunc('day', now(), 'UTC') - interval '1 day'),
			('timed', now() - interval '1 second')) v(id, deadline)`)
	require.NoError(t, err)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	s := pgsearch.New(func(context.Context, bool) *gorm.DB { return g })
	ids := func(hits []pgsearch.Hit) []string {
		var out []string
		for _, h := range hits {
			out = append(out, h.Slug)
		}
		return out
	}
	open := []string{"none", "later", "today"}

	vec := make([]float32, 1024)
	for i := range vec {
		vec[i] = 0.1
	}
	hits, err := s.KNNWithFilters(ctx, pgsearch.KNNRequest{Vector: vec})
	require.NoError(t, err)
	require.ElementsMatch(t, open, ids(hits))

	hits, err = s.ListNewJobs(ctx, time.Now().Add(-24*time.Hour), "", nil, 10)
	require.NoError(t, err)
	require.ElementsMatch(t, open, ids(hits))
}
