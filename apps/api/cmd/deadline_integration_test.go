//go:build integration

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// Every public read gives one answer about a deadline: a date-only one
// (midnight UTC) is open through that UTC day, one with a time of day closes
// at that instant (domain.DeadlineOpenSQL).
func TestPublicReads_AgreeOnWhichDeadlinesAreOpen(t *testing.T) {
	ctx := context.Background()
	jm, db, _ := relatedEnv(t, ctx)
	var rows []relListing
	for i, id := range []string{"src", "nurse-today", "nurse-yesterday", "nurse-timed"} {
		rows = append(rows, relListing{id: id, title: "Nurse " + id, company: "Acme", country: "KE",
			category: "healthcare", embedding: atAngle(0, 500+i, 0.95)})
	}
	// The neighbours have other employers, so "similar" may hold them.
	for i, id := range []string{"sim-today", "sim-yesterday", "sim-timed"} {
		rows = append(rows, relListing{id: id, title: "Nurse " + id, company: "Other " + id, country: "KE",
			category: "healthcare", embedding: atAngle(0, 510+i, 0.95)})
	}
	seedRelated(t, ctx, db, rows...)
	_, err := db.ExecContext(ctx, `UPDATE opportunities SET deadline = CASE split_part(canonical_id, '-', 2)
		WHEN 'today' THEN date_trunc('day', now(), 'UTC')
		WHEN 'yesterday' THEN date_trunc('day', now(), 'UTC') - interval '1 day'
		WHEN 'timed' THEN now() - interval '1 second' END`)
	require.NoError(t, err)
	open := []string{"nurse-today", "sim-today", "src"}

	var got struct {
		Results []searchResult `json:"results"`
		Total   int            `json:"total"`
	}
	for _, target := range []string{"/api/search", "/api/search?q=nurse"} {
		got.Results = nil
		require.Equal(t, http.StatusOK, getJSON(t, searchHandler(jm, nil, nil), target, &got))
		var slugs []string
		for _, r := range got.Results {
			slugs = append(slugs, r.Slug)
		}
		require.ElementsMatch(t, open, slugs, target)
		require.Equal(t, len(open), got.Total, target)
	}

	var feed sitemapWire
	require.Equal(t, http.StatusOK, getJSON(t, sitemapHandler(jm), "/api/sitemap/opportunities", &feed))
	var listed []string
	for _, it := range feed.Items {
		listed = append(listed, it.Slug)
	}
	require.ElementsMatch(t, open, listed, "sitemap")

	for id, want := range map[string]int{"nurse-today": http.StatusOK, "nurse-yesterday": http.StatusGone, "nurse-timed": http.StatusGone} {
		req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+id, nil)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		jobByIDHandler(jm)(rec, req)
		require.Equal(t, want, rec.Code, "detail of %s", id)
		code, _ := relatedGet(t, relatedHandler(jm), id, "")
		require.Equal(t, want, code, "related of %s", id)
	}

	_, rel := relatedGet(t, relatedHandler(jm, withRelatedMinSimilarity(0.5)), "src", "")
	require.Equal(t, []string{"nurse-today"}, relSlugs(rel.SameCompany.Results))
	require.Equal(t, []string{"sim-today"}, rel.similarSlugs())
}
