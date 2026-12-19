//go:build integration

package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// freshRow is one job of the fresh-feed fixtures. ageDays is its posting
// age; undated rows only have a first-seen date of that age.
type freshRow struct {
	id, country, employer string
	ageDays               float64
	undated               bool
}

func seedFresh(t *testing.T, ctx context.Context, db *sql.DB, rows []freshRow) {
	t.Helper()
	for _, r := range rows {
		seen := time.Now().UTC().Add(-time.Duration(r.ageDays * float64(24*time.Hour)))
		posted := any(seen)
		if r.undated {
			posted = nil
		}
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities
			(canonical_id, slug, kind, title, description, issuing_entity, country, apply_url, posted_at, first_seen_at, status)
			VALUES ($1::text, $1::text, 'job', 'Cook '||$1::text, 'Cook lunch.', $2, $3, 'https://x.test/'||$1::text, $4, $5, 'active')`,
			r.id, r.employer, r.country, posted, seen)
		require.NoError(t, err)
	}
}

// poolRecorder records the cache key of every pool asked for.
type poolRecorder struct {
	JobsBackend
	keys map[string]bool
}

func (p *poolRecorder) FreshJobs(ctx context.Context, f freshPool) ([]searchResult, error) {
	p.keys[f.key()] = true
	return p.JobsBackend.FreshJobs(ctx, f)
}

func TestFreshFeed(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	var rows []freshRow
	// Brazil: plenty, but one employer posted twenty of them today.
	for i := range 20 {
		rows = append(rows, freshRow{id: fmt.Sprintf("br-bulk-%02d", i), country: "BR", employer: "Mina SA", ageDays: 0.1})
	}
	for i := range 12 {
		rows = append(rows, freshRow{id: fmt.Sprintf("br-%02d", i), country: "BR", employer: fmt.Sprintf("Empresa %d", i), ageDays: 1 + float64(i)})
	}
	// India: two recent, one of them undated, and an old one. Pakistan is in
	// its region; the rest of the world fills the remainder.
	rows = append(rows,
		freshRow{id: "in-old", country: "IN", employer: "Old Projects", ageDays: 140},
		freshRow{id: "in-dated", country: "IN", employer: "Asha Clinic", ageDays: 5},
		freshRow{id: "in-undated", country: "IN", employer: "Wing", ageDays: 2, undated: true},
		freshRow{id: "in-undated-old", country: "IN", employer: "Stale", ageDays: 30, undated: true},
		freshRow{id: "pk-1", country: "PK", employer: "Karachi Foods", ageDays: 3},
		freshRow{id: "pk-old", country: "PK", employer: "Karachi Mills", ageDays: 60},
		freshRow{id: "ke-1", country: "KE", employer: "Nyota", ageDays: 1},
		freshRow{id: "ke-2", country: "KE", employer: "Soko", ageDays: 1},
		freshRow{id: "ke-3", country: "KE", employer: "Maji", ageDays: 1},
		freshRow{id: "ke-4", country: "KE", employer: "Moto", ageDays: 2},
		freshRow{id: "de-1", country: "DE", employer: "Backerei", ageDays: 4},
	)
	seedFresh(t, ctx, db, rows)
	h := feedHandler(jm)
	get := func(t *testing.T, target string) feedWire {
		t.Helper()
		var got feedWire
		require.Equal(t, http.StatusOK, getJSON(t, h, target, &got))
		return got
	}

	t.Run("a country with enough recent jobs gets its own pool only", func(t *testing.T) {
		got := get(t, "/api/feed?fresh=1&country=br")
		require.Len(t, got.Tiers, 1)
		require.Equal(t, "local", got.Tiers[0].ID)
		require.Equal(t, "BR", got.Tiers[0].Country)
		byEmployer := map[string]int{}
		last := time.Now()
		for _, j := range got.Tiers[0].Jobs {
			require.Equal(t, "BR", j.Country)
			require.Empty(t, j.Snippet)
			require.False(t, j.PostedAt.After(last), "newest first")
			last = *j.PostedAt
			byEmployer[j.Company]++
		}
		require.Equal(t, freshPerEmployer, byEmployer["Mina SA"], "one employer never fills the pool")
		require.Len(t, got.Tiers[0].Jobs, freshPerEmployer+12)
	})

	t.Run("a small pool holds only recent jobs and is filled from the region, then the world", func(t *testing.T) {
		got := get(t, "/api/feed?fresh=1&country=IN")
		require.Len(t, got.Tiers, 3)
		require.Equal(t, []string{"in-undated", "in-dated"}, tierSlugs(got.Tiers[0]))
		require.True(t, got.Tiers[0].Jobs[0].FirstSeen, "no posting date: the date is when it was first seen")
		require.False(t, got.Tiers[0].Jobs[1].FirstSeen)
		require.Equal(t, "regional", got.Tiers[1].ID)
		require.Equal(t, []string{"pk-1"}, tierSlugs(got.Tiers[1]))
		require.Equal(t, "global", got.Tiers[2].ID)
		byCountry := map[string]int{}
		for _, j := range got.Tiers[2].Jobs {
			byCountry[j.Country]++
		}
		require.Equal(t, map[string]int{"BR": freshWorldPerCountry, "KE": freshWorldPerCountry, "DE": 1, "PK": 1}, byCountry,
			"a mix of countries, never the visitor's own")
	})

	t.Run("an unknown country gets the world", func(t *testing.T) {
		for _, target := range []string{"/api/feed?fresh=1", "/api/feed?fresh=1&country=XX", "/api/feed?fresh=1&country=T1", "/api/feed?fresh=1&country=QQ"} {
			got := get(t, target)
			require.Len(t, got.Tiers, 1, target)
			require.Equal(t, "global", got.Tiers[0].ID)
		}
	})

	t.Run("the pool size is fixed, so a request cannot grow the cache", func(t *testing.T) {
		asked := &poolRecorder{JobsBackend: jm, keys: map[string]bool{}}
		h := feedHandler(asked)
		get := func(t *testing.T, target string) feedWire {
			t.Helper()
			var got feedWire
			require.Equal(t, http.StatusOK, getJSON(t, h, target, &got))
			return got
		}
		want := get(t, "/api/feed?fresh=1&country=BR")
		get(t, "/api/feed?fresh=1")
		require.Len(t, asked.keys, 2)
		for _, q := range []string{"&tier_limit=3", "&tier_limit=59", "&per_tier=7", "&x=1"} {
			require.Equal(t, want, get(t, "/api/feed?fresh=1&country=BR"+q), q)
		}
		for _, cc := range []string{"QQ", "ZZ", "XX", "T1", "BRAZIL"} {
			require.Equal(t, "global", get(t, "/api/feed?fresh=1&country="+cc).Tiers[0].ID, cc)
		}
		require.Len(t, asked.keys, 2, "no new cache keys")
	})

	t.Run("a remote job without a country is in the world pool only", func(t *testing.T) {
		seedFresh(t, ctx, db, []freshRow{
			{id: "anywhere", employer: "Everywhere Ltd", ageDays: 1},
			{id: "nowhere", employer: "No Place Ltd", ageDays: 1},
		})
		_, err := db.ExecContext(ctx, `UPDATE opportunities SET remote = true, country = NULL WHERE canonical_id = 'anywhere'`)
		require.NoError(t, err)
		jobs, err := jm.loadFresh(ctx, freshPool{Not: "IN", PerCountry: freshWorldPerCountry, Limit: freshPoolMax})
		require.NoError(t, err)
		seen := map[string]searchResult{}
		for _, j := range jobs {
			seen[j.Slug] = j
		}
		require.Contains(t, seen, "anywhere")
		require.Equal(t, "remote", seen["anywhere"].RemoteType)
		require.Empty(t, seen["anywhere"].Country)
		require.NotContains(t, seen, "nowhere", "neither a country nor remote")
		local, err := jm.loadFresh(ctx, freshPool{Countries: []string{"IN"}, PerCountry: freshPoolMax, Limit: freshPoolMax})
		require.NoError(t, err)
		for _, j := range local {
			require.Equal(t, "IN", j.Country)
		}
	})

	t.Run("closed, hidden and non-job listings stay out", func(t *testing.T) {
		_, err := db.ExecContext(ctx, `UPDATE opportunities SET deadline = now() - interval '1 hour' WHERE canonical_id = 'in-dated'`)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `UPDATE opportunities SET kind = 'scholarship' WHERE canonical_id = 'pk-1'`)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `UPDATE opportunities SET hidden = true WHERE canonical_id = 'de-1'`)
		require.NoError(t, err)
		got := get(t, "/api/feed?fresh=1&country=IN")
		require.Len(t, got.Tiers, 2)
		require.Equal(t, []string{"in-undated"}, tierSlugs(got.Tiers[0]))
		require.NotContains(t, tierSlugs(got.Tiers[1]), "de-1")
	})
}
