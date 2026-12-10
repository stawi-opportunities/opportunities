//go:build integration

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// A listing merged into another copy of its opening (catalogfix
// duplicate-listings/v1) answers 301 to the survivor, read from the
// hidden_reason the merge stored; a closed survivor keeps the 410.
func TestJobDetail_MergedDuplicateRedirects_Postgres(t *testing.T) {
	ctx := context.Background()
	jm, db := detailBackend(t, ctx)
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id, slug, kind, title, apply_url, status, deadline, hidden, hidden_reason) VALUES
		('c-live', 'fleet-lead-live', 'job', 'Fleet Lead', 'https://x.test/1', 'active', NULL, false, NULL),
		('c-dup', 'fleet-lead-dup', 'job', 'Fleet Lead', 'https://x.test/2', 'active', NULL, true, $1),
		('c-old', 'cook-old', 'job', 'Cook', 'https://x.test/3', 'active', now() - interval '1 day', false, NULL),
		('c-dup2', 'cook-dup', 'job', 'Cook', 'https://x.test/4', 'active', NULL, true, $2),
		('c-mod', 'spam', 'job', 'Spam', 'https://x.test/5', 'active', NULL, true, 'flagged: spam')`,
		jobqueue.DuplicateHiddenReason("c-live"), jobqueue.DuplicateHiddenReason("c-old"))
	require.NoError(t, err)

	cases := []struct {
		id       string
		status   int
		location string
	}{
		{"fleet-lead-dup", http.StatusMovedPermanently, "./fleet-lead-live"},
		{"c-dup", http.StatusMovedPermanently, "./fleet-lead-live"},
		{"cook-dup", http.StatusGone, ""},
		{"spam", http.StatusNotFound, ""},
		{"fleet-lead-live", http.StatusOK, ""},
	}
	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/opportunities/"+tc.id, nil)
			req.SetPathValue("id", tc.id)
			rec := httptest.NewRecorder()
			jobByIDHandler(jm)(rec, req)
			require.Equal(t, tc.status, rec.Code, rec.Body.String())
			require.Equal(t, tc.location, rec.Header().Get("Location"))
		})
	}

	got, err := jm.GetBySlug(ctx, "fleet-lead-live")
	require.NoError(t, err)
	require.Empty(t, got.DuplicateOf, "a live listing names no survivor")
}
