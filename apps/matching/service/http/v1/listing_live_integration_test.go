//go:build integration

package v1_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// Only a listing on the public board now is live: a held, removed,
// inactive or past-deadline one takes no applications.
func TestListingLiveHandler(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities
		(canonical_id, slug, kind, title, apply_url, status, hidden, hidden_reason, deadline)
	VALUES
		('live1', 'live-1', 'job', 'Cook', 'https://x.test/a', 'active', false, NULL, now() + interval '3 days'),
		('nodl', 'no-deadline', 'job', 'Cook', 'https://x.test/a', 'active', false, NULL, NULL),
		('held1', 'held-1', 'job', 'Cook', 'https://x.test/a', 'active', true, 'held: new poster review', NULL),
		('gone1', 'gone-1', 'job', 'Cook', 'https://x.test/a', 'active', true, 'operator_removed', NULL),
		('expd1', 'expired-1', 'job', 'Cook', 'https://x.test/a', 'active', false, NULL, now() - interval '1 day'),
		('today', 'today', 'job', 'Cook', 'https://x.test/a', 'active', false, NULL, date_trunc('day', now(), 'UTC')),
		('yday1', 'yesterday', 'job', 'Cook', 'https://x.test/a', 'active', false, NULL, date_trunc('day', now(), 'UTC') - interval '1 day'),
		('timed', 'timed', 'job', 'Cook', 'https://x.test/a', 'active', false, NULL, now() - interval '1 second'),
		('clsd1', 'closed-1', 'job', 'Cook', 'https://x.test/a', 'expired', false, NULL, NULL)`)
	require.NoError(t, err)

	h := v1.ListingLiveHandler(db)
	cases := map[string]bool{"live1": true, "nodl": true, "held1": false, "gone1": false, "expd1": false, "clsd1": false, "nope": false,
		// A date-only deadline (midnight UTC) is open through that day.
		"today": true, "yday1": false, "timed": false}
	for id, want := range cases {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/_internal/listings/live?id="+id, nil))
		require.Equal(t, http.StatusOK, rec.Code, id)
		var got struct{ Live bool }
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
		require.Equal(t, want, got.Live, id)
	}
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_internal/listings/live", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
}
