//go:build integration

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

// Paging walks every listing exactly once, whatever the order and however
// many rows tie on it: posted_at is day-granular on most boards, so
// hundreds of rows share a sort value. Rows inserted while a client pages
// must not shift the pages it has not read yet.
func TestPaging_KeysetCursorsNeverRepeatOrSkip(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	const n = 230
	for i := 0; i < n; i++ {
		title := "Clerk"
		if i%3 == 0 {
			title = "Nurse"
		}
		deadline := "NULL"
		if i%4 == 0 {
			deadline = fmt.Sprintf("date_trunc('day', now()) + interval '%d days'", 10+i%2)
		}
		_, err := db.ExecContext(ctx, fmt.Sprintf(`INSERT INTO opportunities
			(canonical_id, slug, kind, title, description, country, apply_url, posted_at, last_seen_at, deadline, amount_max)
			VALUES ($1::text, $1::text, 'job', $2, 'Nurse clerk role', 'KE', 'https://x.test/'||$1::text,
			        date_trunc('day', now()) - make_interval(days => $3), date_trunc('day', now()), %s, NULLIF($4, 0))`, deadline),
			fmt.Sprintf("r%03d", i), title, i%3, (i%5)*1000)
		require.NoError(t, err)
	}

	walk := func(t *testing.T, h http.HandlerFunc, base string, insertDuring bool) []string {
		t.Helper()
		var seen []string
		cursor := ""
		for page := 0; page < 100; page++ {
			target := base
			if cursor != "" {
				target += "&cursor=" + url.QueryEscape(cursor)
			}
			var got feedTierWire
			require.Equal(t, http.StatusOK, getJSON(t, h, target, &got), target)
			for _, j := range got.Jobs {
				seen = append(seen, j.Slug)
			}
			if insertDuring && page == 1 {
				for k := 0; k < 15; k++ {
					_, err := db.ExecContext(ctx, `INSERT INTO opportunities
						(canonical_id, slug, kind, title, description, country, apply_url, posted_at, last_seen_at)
						VALUES ($1::text, $1::text, 'job', 'Nurse', 'Nurse clerk role', 'KE', 'https://x.test/'||$1::text, now(), now())`,
						fmt.Sprintf("new%02d", k))
					require.NoError(t, err)
				}
			}
			if !got.HasMore {
				require.Empty(t, got.CursorNext)
				return seen
			}
			require.NotEmpty(t, got.CursorNext)
			cursor = got.CursorNext
		}
		t.Fatal("paging did not end")
		return nil
	}
	distinct := func(slugs []string) map[string]bool {
		m := map[string]bool{}
		for _, s := range slugs {
			m[s] = true
		}
		return m
	}

	for _, c := range []struct{ name, query string }{
		{"browse, recent", "/api/feed/tier?tier=global&limit=17"},
		{"browse, closing soon", "/api/feed/tier?tier=global&limit=17&sort=closing_soon"},
		{"browse, salary", "/api/feed/tier?tier=global&limit=17&sort=salary_high"},
		{"query, relevance", "/api/feed/tier?tier=global&limit=17&q=nurse"},
		{"query, recent", "/api/feed/tier?tier=global&limit=17&q=nurse&sort=closing_soon"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := walk(t, feedTierHandler(jm), c.query, false)
			require.Len(t, got, n, "every row once")
			require.Len(t, distinct(got), n, "no row twice")
		})
	}

	t.Run("search pages the same way", func(t *testing.T) {
		var seen []string
		cursor := ""
		for {
			target := "/api/search?q=nurse&limit=13"
			if cursor != "" {
				target += "&cursor=" + url.QueryEscape(cursor)
			}
			var got struct {
				Results    []searchResult `json:"results"`
				Total      int            `json:"total"`
				HasMore    bool           `json:"has_more"`
				CursorNext string         `json:"cursor_next"`
			}
			require.Equal(t, http.StatusOK, getJSON(t, searchHandler(jm, nil, nil), target, &got))
			require.Equal(t, n, got.Total)
			for _, r := range got.Results {
				seen = append(seen, r.Slug)
			}
			if !got.HasMore {
				break
			}
			cursor = got.CursorNext
		}
		require.Len(t, seen, n)
		require.Len(t, distinct(seen), n)
	})

	t.Run("rows inserted mid-walk do not shift unread pages", func(t *testing.T) {
		got := walk(t, feedTierHandler(jm), "/api/feed/tier?tier=global&limit=17", true)
		d := distinct(got)
		require.Len(t, d, len(got), "no row twice")
		for i := 0; i < n; i++ {
			require.True(t, d[fmt.Sprintf("r%03d", i)], "r%03d skipped", i)
		}
	})

	t.Run("a decimal cursor from an old client is an offset", func(t *testing.T) {
		var got struct {
			Results []searchResult `json:"results"`
		}
		require.Equal(t, http.StatusOK, getJSON(t, searchHandler(jm, nil, nil), "/api/search?q=nurse&limit=13&cursor=221", &got))
		require.Len(t, got.Results, 13, "the page at offset 221")
	})

	t.Run("a malformed cursor is a client error", func(t *testing.T) {
		require.Equal(t, http.StatusBadRequest, getJSON(t, feedTierHandler(jm), "/api/feed/tier?tier=global&cursor=not-a-cursor", nil))
		require.Equal(t, http.StatusBadRequest, getJSON(t, searchHandler(jm, nil, nil), "/api/search?cursor=bm90LWpzb24", nil))

		// A well-signed cursor smuggling a NUL byte never reaches PostgreSQL.
		keys := browseKeys("recent")
		raw, err := json.Marshal(cursorWire{Sig: orderSignature(keys, "", ""), Values: []string{
			"2026-11-29T00:00:00Z", "2026-11-29T00:00:00Z", "r\x00",
		}})
		require.NoError(t, err)
		nul := base64.RawURLEncoding.EncodeToString(raw)
		require.Equal(t, http.StatusBadRequest, getJSON(t, feedTierHandler(jm), "/api/feed/tier?tier=global&cursor="+nul, nil))
	})
}
