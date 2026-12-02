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

	"github.com/stretchr/testify/require"
)

// Category pages walk every listing of the category exactly once, with
// keyset cursors, though rows tie on posted_at (day-granular).
func TestCategoryListings_KeysetPagingWithTies(t *testing.T) {
	ctx := context.Background()
	jm, db := apiBackend(t, ctx)
	const n = 61
	for i := 0; i < n; i++ {
		kind := "job"
		if i%4 == 0 {
			kind = "tender"
		}
		_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, posted_at, last_seen_at, attributes)
			VALUES ($1::text, $1::text, $2, 'Role', 'https://x.test/'||$1::text,
			        date_trunc('day', now()) - make_interval(days => $3), date_trunc('day', now()) - make_interval(days => $4),
			        '{"categories":["education"]}'::jsonb)`,
			fmt.Sprintf("e%03d", i), kind, i%2, i%3)
		require.NoError(t, err)
	}
	walk := func(query string) []string {
		t.Helper()
		var seen []string
		cursor := ""
		for page := 0; page < 50; page++ {
			target := "/api/categories/education/opportunities?limit=7" + query
			if cursor != "" {
				target += "&cursor=" + url.QueryEscape(cursor)
			}
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.SetPathValue("slug", "education")
			rec := httptest.NewRecorder()
			categoryJobsHandler(jm)(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var got struct {
				Results    []searchResult `json:"results"`
				HasMore    bool           `json:"has_more"`
				CursorNext string         `json:"cursor_next"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
			for _, r := range got.Results {
				seen = append(seen, r.Slug)
			}
			if !got.HasMore {
				require.Empty(t, got.CursorNext)
				return seen
			}
			cursor = got.CursorNext
		}
		t.Fatal("paging did not end")
		return nil
	}
	distinct := func(s []string) int {
		m := map[string]bool{}
		for _, x := range s {
			m[x] = true
		}
		return len(m)
	}
	all := walk("")
	require.Len(t, all, n)
	require.Equal(t, n, distinct(all))
	tenders := walk("&kind=tender")
	require.Len(t, tenders, (n+3)/4)
	require.Equal(t, len(tenders), distinct(tenders))

	req := httptest.NewRequest(http.MethodGet, "/api/categories/education/opportunities?cursor=garbage", nil)
	req.SetPathValue("slug", "education")
	rec := httptest.NewRecorder()
	categoryJobsHandler(jm)(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
