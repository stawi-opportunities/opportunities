//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type sitemapWire struct {
	Items []struct {
		Slug    string `json:"slug"`
		Kind    string `json:"kind"`
		Lastmod string `json:"lastmod"`
	} `json:"items"`
	Total      *int   `json:"total"`
	HasMore    bool   `json:"has_more"`
	CursorNext string `json:"cursor_next"`
	Limit      int    `json:"limit"`
	MaxLimit   int    `json:"max_limit"`
}

// The sitemap feed lists every live listing once, in large keyset pages
// ordered by canonical id (new listings append, so earlier chunks stay
// stable), with its kind and last-modified date, and nothing that is not
// live.
func TestSitemapFeed_PagesEveryLiveListingOnce(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	kinds := []string{"job", "scholarship", "tender", "deal", "funding"}
	const live = 23
	for i := 0; i < live; i++ {
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, posted_at)
			VALUES ($1::text, 's-'||$1::text, $2, 'Role', 'https://x.test/'||$1::text, $3)`,
			fmt.Sprintf("c%03d", i), kinds[i%len(kinds)], time.Date(2026, 11, 1+i, 9, 0, 0, 0, time.UTC))
		require.NoError(t, err)
	}
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, hidden, status, deadline) VALUES
		('h1', 's-h1', 'job', 'Hidden', 'https://x.test/h1', true, 'active', NULL),
		('x1', 's-x1', 'job', 'Expired', 'https://x.test/x1', false, 'active', now() - interval '1 day'),
		('i1', 's-i1', 'job', 'Closed', 'https://x.test/i1', false, 'inactive', NULL)`)
	require.NoError(t, err)
	// A merged duplicate is hidden: its URL redirects to the survivor, which
	// the sitemap already lists.
	_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, hidden, hidden_reason)
		VALUES ('d1', 's-d1', 'job', 'Duplicate', 'https://x.test/d1', true, 'duplicate of c000')`)
	require.NoError(t, err)

	h := sitemapHandler(jm)
	get := func(target string) (sitemapWire, *httptest.ResponseRecorder) {
		t.Helper()
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, target, nil))
		var got sitemapWire
		if rec.Code == http.StatusOK {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		}
		return got, rec
	}

	var slugs []string
	cursor, pages := "", 0
	for {
		target := "/api/sitemap/opportunities?limit=10"
		if cursor != "" {
			target += "&cursor=" + url.QueryEscape(cursor)
		}
		got, rec := get(target)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Header().Get("Cache-Control"), "max-age=")
		require.Equal(t, 10, got.Limit, "the page size applied is reported")
		require.Equal(t, sitemapMaxLimit, got.MaxLimit)
		if pages == 0 {
			require.NotNil(t, got.Total, "the first page carries the total, for the sitemap index")
			require.Equal(t, live, *got.Total)
		} else {
			require.Nil(t, got.Total, "later pages skip the count")
		}
		for i, it := range got.Items {
			slugs = append(slugs, it.Slug)
			require.NotEmpty(t, it.Kind)
			require.Regexp(t, `^2026-11-\d\d$`, it.Lastmod, it.Slug)
			if i == 0 && pages == 0 {
				require.Equal(t, "s-c000", it.Slug, "ordered by canonical id")
				require.Equal(t, "2026-11-01", it.Lastmod)
			}
		}
		pages++
		if !got.HasMore {
			require.Empty(t, got.CursorNext)
			break
		}
		cursor = got.CursorNext
	}
	require.Equal(t, 3, pages)
	require.Len(t, slugs, live)
	seen := map[string]bool{}
	for _, s := range slugs {
		require.False(t, seen[s], "%s twice", s)
		seen[s] = true
	}
	for _, s := range []string{"s-h1", "s-x1", "s-i1", "s-d1"} {
		require.False(t, seen[s], "%s is not live", s)
	}

	// Page size: default 5000, capped at 10000.
	got, _ := get("/api/sitemap/opportunities")
	require.Len(t, got.Items, live)
	require.Equal(t, sitemapDefaultLimit, got.Limit)
	got, rec := get("/api/sitemap/opportunities?limit=50000")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, sitemapMaxLimit, got.Limit, "an over-large limit is capped, and the cap is reported")

	// A malformed cursor is a client error.
	for _, bad := range []string{"%%%", "eA", "AA"} {
		_, rec := get("/api/sitemap/opportunities?cursor=" + url.QueryEscape(bad))
		require.Equal(t, http.StatusBadRequest, rec.Code, bad)
	}
}

// The page query is served by opportunities_sitemap_idx (an index-only
// keyset scan once the visibility map is set), not a table scan.
func TestSitemapFeed_UsesItsIndex(t *testing.T) {
	ctx := context.Background()
	_, db := apiBackend(t, ctx)
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	_, err = tx.ExecContext(ctx, `SET LOCAL enable_seqscan = off`)
	require.NoError(t, err)
	rows, err := tx.QueryContext(ctx, `EXPLAIN `+sitemapSQL(), "", 5001)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	plan := ""
	for rows.Next() {
		var line string
		require.NoError(t, rows.Scan(&line))
		plan += line + "\n"
	}
	require.Contains(t, plan, "opportunities_sitemap_idx", plan)
}

func TestSitemapLimit(t *testing.T) {
	for in, want := range map[string]int{"": 5000, "10": 10, "10000": 10000, "50000": 10000, "-1": 5000, "x": 5000} {
		if got := sitemapLimit(in); got != want {
			t.Errorf("sitemapLimit(%q) = %d, want %d", in, got, want)
		}
	}
}

// Listings from a source whose terms forbid passing them on through feeds
// (Himalayas) are shown on the site but left out of the sitemap feed and
// its total, by the source's stamp whatever their apply URL (h3, enriched
// to the employer's page) and, for rows ingested before the stamp, by an
// apply URL on the source; a look-alike host and a link-back source are not.
func TestSitemapFeed_LeavesOutNoRedistributionSources(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, posted_at) VALUES
		('k1', 's-kept', 'job', 'Role', 'https://boards.greenhouse.io/x/jobs/1', now()),
		('k2', 's-lookalike', 'job', 'Role', 'https://nothimalayas.app/jobs/2', now()),
		('h1', 's-himalayas', 'job', 'Role', 'https://himalayas.app/companies/acme/jobs/dev?utm_source=api', now()),
		('h2', 's-himalayas-www', 'job', 'Role', 'https://WWW.himalayas.app/companies/acme/jobs/qa', now())`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, posted_at, attributes) VALUES
		('h3', 's-himalayas-stamped', 'job', 'Role', 'https://careers.acme.example/jobs/dev', now(), '{"source_terms":"no_redistribution"}'),
		('r1', 's-remoteok', 'job', 'Role', 'https://remoteok.com/remote-jobs/1', now(), '{"source_terms":"link_back"}')`)
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	sitemapHandler(jm)(rec, httptest.NewRequest(http.MethodGet, "/api/sitemap/opportunities?limit=50", nil))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var got sitemapWire
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	var slugs []string
	for _, it := range got.Items {
		slugs = append(slugs, it.Slug)
	}
	require.ElementsMatch(t, []string{"s-kept", "s-lookalike", "s-remoteok"}, slugs)
	require.NotNil(t, got.Total)
	require.Equal(t, 3, *got.Total)
}
