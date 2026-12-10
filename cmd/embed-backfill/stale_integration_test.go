//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestStalePredicateSelectsRowsNotKnownToMatchContent(t *testing.T) {
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, g.AutoMigrate(&jobqueue.OpportunityRecord{}, &jobqueue.OpportunityIdentityRecord{}, &jobqueue.OpportunityDedupeKeyRecord{}, &jobqueue.OpportunityListingKeyRecord{}, &jobqueue.OpportunitySourceRecord{}))

	vec := "[" + "1" + ",0"
	for i := 2; i < 1024; i++ {
		vec += ",0"
	}
	vec += "]"
	now := time.Now().UTC()
	// id, embedding?, embedded key, lineage hash
	type row struct {
		id       string
		embedded bool
		key      *string
		lineage  *string
	}
	s := func(v string) *string { return &v }
	rows := []row{
		{"current", true, s("h1.aaaa"), s("h1")},
		{"lost-embed", true, s("h1.aaaa"), s("h2")},
		{"no-key", true, nil, s("h1")},
		{"no-vector", false, s("h1.aaaa"), s("h1")},
		{"no-lineage", true, s("h1.aaaa"), nil},
	}
	for i, r := range rows {
		require.NoError(t, g.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, first_seen_at, last_seen_at, embedded_content_hash)
			VALUES (?, ?, 'job', 'T', 'https://x.test', 'active', ?, ?, ?)`,
			r.id, r.id, now.Add(time.Duration(i)*time.Second), now, r.key).Error)
		if r.embedded {
			require.NoError(t, g.Exec(`UPDATE opportunities SET embedding=?::vector WHERE canonical_id=?`, vec, r.id).Error)
		}
		if r.lineage != nil {
			require.NoError(t, g.Exec(`INSERT INTO opportunity_sources (canonical_id, source_id, external_id, apply_url, content_hash, first_seen_at, last_seen_at, active)
				VALUES (?, 's', 'e', 'https://x.test', ?, ?, ?, true)`, r.id, *r.lineage, now, now).Error)
		}
	}

	ids := func(stale bool) []string {
		got, err := fetchBatch(context.Background(), sqlDB, 100, false, stale, time.Time{}, "")
		require.NoError(t, err)
		var out []string
		for _, r := range got {
			out = append(out, r.canonicalID)
		}
		return out
	}
	require.ElementsMatch(t, []string{"no-vector"}, ids(false), "default run only fills NULL embeddings")
	require.ElementsMatch(t, []string{"no-vector", "lost-embed", "no-key"}, ids(true),
		"stale run adds a changed lineage hash and a missing key; a current row and a row without lineage are left alone")
}
