//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A listing whose source gave no posted date reads its first-seen date, so
// its page can carry a JobPosting (datePosted is required); the list order
// still sorts dated listings by their own date.
func TestListing_WithoutPostedDateReadsFirstSeen(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	firstSeen := time.Now().UTC().Add(-48 * time.Hour).Truncate(time.Second)
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id, slug, kind, title, description, issuing_entity, country, apply_url, posted_at, first_seen_at, status)
		VALUES ('undated', 'undated', 'job', 'Cook', 'Cook lunch.', 'Acme', 'KE', 'https://x.test/u', NULL, $1, 'active'),
		       ('dated', 'dated', 'job', 'Driver', 'Drive.', 'Acme', 'KE', 'https://x.test/d', now() - interval '1 hour', now(), 'active')`,
		firstSeen)
	require.NoError(t, err)

	j, err := jm.GetBySlug(ctx, "undated")
	require.NoError(t, err)
	require.NotNil(t, j.PostedAt)
	require.True(t, j.PostedAt.Equal(firstSeen), "got %v want %v", j.PostedAt, firstSeen)

	page, err := jm.SearchPage(ctx, searchRequest{Sort: "recent", Limit: 10})
	require.NoError(t, err)
	require.Len(t, page.Hits, 2)
	require.Equal(t, "dated", page.Hits[0].Slug)
	require.NotNil(t, page.Hits[1].PostedAt)
}
