//go:build integration

package v1_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/preferences"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestMePreferences_ActiveJobLimitPersistsAndValidates(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	const profileID = "prof_1"
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ('cand-pref-1', $1)`, profileID)
	require.NoError(t, err)

	store := &memPrefs{prefs: map[string]preferences.Prefs{profileID: {}}}
	h := httpmw.NewCandidateAuth(nil)(v1.MePreferencesHandlerWithDeps(v1.MePreferencesDeps{
		Store: store, ActiveJobs: matching.NewStore(db), MaxActiveJobLimit: 5,
	}))

	rec, got := activePrefsReq(t, h, http.MethodGet, "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, 1, got.ActiveJobLimit, "default is 1")
	require.Equal(t, 5, got.MaxActiveJobLimit)

	rec, got = activePrefsReq(t, h, http.MethodPut, `{"active_job_limit":3}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, 3, got.ActiveJobLimit)
	var stored int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT active_job_limit FROM candidate_profiles WHERE profile_id=$1`, profileID).Scan(&stored))
	require.Equal(t, 3, stored, "persisted on candidate_profiles")

	// Out of range is refused and leaves the stored value untouched.
	rec, _ = activePrefsReq(t, h, http.MethodPut, `{"active_job_limit":0}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec, _ = activePrefsReq(t, h, http.MethodPut, `{"active_job_limit":6}`)
	require.Equal(t, http.StatusBadRequest, rec.Code)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT active_job_limit FROM candidate_profiles WHERE profile_id=$1`, profileID).Scan(&stored))
	require.Equal(t, 3, stored)

	// Existing clients that omit active_job_limit do not change it.
	rec, got = activePrefsReq(t, h, http.MethodPut, `{"preferred_language":"sw"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, 3, got.ActiveJobLimit)
	require.NoError(t, db.QueryRowContext(ctx, `SELECT active_job_limit FROM candidate_profiles WHERE profile_id=$1`, profileID).Scan(&stored))
	require.Equal(t, 3, stored)

	// Slot usage reflects real saved jobs.
	_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, hidden)
		VALUES ('pref-o1', 'pref-o1', 'job', 'Cook', 'https://x.test/pref-o1', 'active', false)`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_saved_jobs (candidate_id, opportunity_id) VALUES ($1, 'pref-o1')`, profileID)
	require.NoError(t, err)
	_, got = activePrefsReq(t, h, http.MethodGet, "")
	require.Equal(t, 1, got.ActiveJobsInUse)
	require.Equal(t, 3, got.ActiveJobLimit)
}
