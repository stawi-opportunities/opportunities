//go:build integration

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// A tick reports what it did and the backlog left, so the backlog size is
// visible in logs and the response.
func TestHowToApplyBackfillHandler_ReportsTheBacklog(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	_, err := db.Exec(`CREATE TABLE opportunities (canonical_id varchar(20) primary key, slug text, kind text not null, title text not null,
		description text, how_to_apply text, description_raw text, status text not null, hidden bool not null default false,
		first_seen_at timestamptz not null default now(), attributes jsonb not null default '{}', updated_at timestamptz not null default now())`)
	require.NoError(t, err)
	raw := strings.Repeat("Build and run the platform services. ", 4) + "To apply, email jobs@example.test."
	for _, id := range []string{"a", "b", "c"} {
		_, err = db.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, description, description_raw, status, attributes)
			VALUES ($1::text, $1::text, 'job', 'Engineer', 'held', $2, 'active', '{"how_to_apply_peel":"pending"}')`, id, raw)
		require.NoError(t, err)
	}

	h := HowToApplyBackfillHandler(HowToApplyBackfillDeps{DB: db, Peeler: &countingPeeler{}, Limit: 2})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/admin/how-to-apply/backfill", nil).WithContext(ctx))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	var out struct {
		Scanned, Peeled int
		Backlog         struct{ Pending, Stale, Legacy int64 }
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Equal(t, 2, out.Peeled)
	require.EqualValues(t, 1, out.Backlog.Pending, "one held row left")
}
