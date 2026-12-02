//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

// A listing a credited source (RemoteOK, Jobicy) recorded carries
// source_credit: the source's name and its own listing URL, from the live
// lineage, whatever apply_url the listing displays (an employer's page
// after destination enrichment). A listing from other sources, or whose
// credited lineage is no longer live, carries none.
func TestJobDetail_SourceCredit(t *testing.T) {
	ctx := context.Background()
	jm, db := detailBackend(t, ctx)
	seedCatalog(t, ctx, db, []catalogRow{
		{slug: "rok", issuer: "Acme", status: "active"},
		{slug: "jobicy", issuer: "Acme", status: "active"},
		{slug: "board", issuer: "Acme", status: "active"},
		{slug: "gone", issuer: "Acme", status: "active"},
	})
	lineage := func(slug, sourceID, sourceURL, applyURL string, active bool) {
		t.Helper()
		_, err := db.ExecContext(ctx, `INSERT INTO opportunity_sources (canonical_id, source_id, external_id, apply_url, source_url, active)
			VALUES ('c-'||$1::text, $2::text, $2::text, $4::text, NULLIF($3::text, ''), $5)`, slug, sourceID, sourceURL, applyURL, active)
		require.NoError(t, err)
	}
	// RemoteOK's API record: no page URL, the listing's remoteok.com URL as
	// apply_url; another board lists the same job at the employer.
	lineage("rok", "src_rok", "", "https://remoteok.com/remote-jobs/remote-go-engineer-acme-1093", true)
	lineage("rok", "src_board", "https://board.example/jobs/1", "https://careers.acme.example/jobs/42", true)
	_, err := db.ExecContext(ctx, `UPDATE opportunities SET apply_url = 'https://careers.acme.example/jobs/42' WHERE slug = 'rok'`)
	require.NoError(t, err)
	lineage("jobicy", "src_jobicy", "", "https://jobicy.com/jobs/12345-backend-engineer", true)
	lineage("board", "src_board", "https://board.example/jobs/2", "https://careers.acme.example/jobs/43", true)
	lineage("gone", "src_rok", "", "https://remoteok.com/remote-jobs/old-1", false)

	get := func(id string) map[string]any {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+id, nil)
		req.SetPathValue("id", id)
		rec := httptest.NewRecorder()
		jobByIDHandler(jm)(rec, req)
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		return body
	}

	cases := []struct {
		slug string
		want map[string]any
	}{
		{"rok", map[string]any{"name": "RemoteOK", "url": "https://remoteok.com/remote-jobs/remote-go-engineer-acme-1093"}},
		{"jobicy", map[string]any{"name": "Jobicy", "url": "https://jobicy.com/jobs/12345-backend-engineer"}},
		{"board", nil},
		{"gone", nil},
	}
	for _, tc := range cases {
		body := get(tc.slug)
		if tc.want == nil {
			require.NotContains(t, body, "source_credit", tc.slug)
			continue
		}
		require.Equal(t, tc.want, body["source_credit"], tc.slug)
	}
	require.Equal(t, "https://careers.acme.example/jobs/42", get("rok")["apply_url"], "the displayed apply_url is untouched")
}
