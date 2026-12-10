//go:build integration

package v1_test

import (
	"database/sql"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
)

func notifBody(matchAlerts bool) map[string]any {
	return map[string]any{
		"email_digest": "weekly", "match_alerts": matchAlerts, "weekly_summary": true, "marketing_emails": false,
	}
}

func matchAlertsChosen(t *testing.T, db *sql.DB, cand string) bool {
	t.Helper()
	var chosen bool
	require.NoError(t, db.QueryRow(`SELECT match_alerts_chosen_at IS NOT NULL FROM candidate_profiles WHERE id = $1`, cand).Scan(&chosen))
	return chosen
}

// GET /me/notifications reports the setting the alert senders use: on for a
// subscriber who never chose, off for a free seeker who never chose.
func TestNotifications_MatchAlertsDefaultOnForSubscribers(t *testing.T) {
	mux, db, ctx := setupExtensionEnv(t)
	seedProfile(t, db, ctx, "u_ma_paid", "paid", "starter")
	seedProfile(t, db, ctx, "u_ma_free", "free", "")

	for cand, want := range map[string]bool{"u_ma_paid": true, "u_ma_free": false} {
		w := doMe(t, mux, "GET", "/api/me/notifications", nil, cand, "")
		require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
		require.Equal(t, want, getPrefs(t, w.Body)["match_alerts"], cand)
		sends, err := candidatestore.WantsMatchAlerts(ctx, db, cand)
		require.NoError(t, err)
		require.Equal(t, want, sends, "%s: the API shows what the alert senders do", cand)
	}
}

// A subscriber who turns alerts off stays off, through later saves and a
// renewal; saving the other settings without touching the toggle is not a
// choice, so a free seeker who subscribes later gets alerts.
func TestNotifications_MatchAlertsExplicitOffStaysOff(t *testing.T) {
	mux, db, ctx := setupExtensionEnv(t)
	seedProfile(t, db, ctx, "u_ma_off", "paid", "starter")

	w := doMe(t, mux, "PUT", "/api/me/notifications", notifBody(false), "u_ma_off", "idem-ma-1")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, false, getPrefs(t, w.Body)["match_alerts"])
	require.True(t, matchAlertsChosen(t, db, "u_ma_off"))

	// A later save from the page, still off; then the plan renews.
	w = doMe(t, mux, "PUT", "/api/me/notifications", notifBody(false), "u_ma_off", "idem-ma-2")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	seedProfile(t, db, ctx, "u_ma_off", "paid", "starter")

	w = doMe(t, mux, "GET", "/api/me/notifications", nil, "u_ma_off", "")
	require.Equal(t, false, getPrefs(t, w.Body)["match_alerts"])
	sends, err := candidatestore.WantsMatchAlerts(ctx, db, "u_ma_off")
	require.NoError(t, err)
	require.False(t, sends, "an explicit off is never overridden")

	// Turning them back on is a choice too.
	w = doMe(t, mux, "PUT", "/api/me/notifications", notifBody(true), "u_ma_off", "idem-ma-3")
	require.Equal(t, true, getPrefs(t, w.Body)["match_alerts"])
	sends, err = candidatestore.WantsMatchAlerts(ctx, db, "u_ma_off")
	require.NoError(t, err)
	require.True(t, sends)
}

func TestNotifications_SavingWithoutChangingAlertsIsNotAChoice(t *testing.T) {
	mux, db, ctx := setupExtensionEnv(t)
	seedProfile(t, db, ctx, "u_ma_free2", "free", "")
	seedProfile(t, db, ctx, "u_ma_paid2", "paid", "starter")

	// The page sends the value it showed: off for the free seeker, on for
	// the subscriber. Neither is a choice.
	w := doMe(t, mux, "PUT", "/api/me/notifications", notifBody(false), "u_ma_free2", "idem-ma-4")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, false, getPrefs(t, w.Body)["match_alerts"])
	w = doMe(t, mux, "PUT", "/api/me/notifications", notifBody(true), "u_ma_paid2", "idem-ma-5")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, true, getPrefs(t, w.Body)["match_alerts"])
	require.False(t, matchAlertsChosen(t, db, "u_ma_free2"))
	require.False(t, matchAlertsChosen(t, db, "u_ma_paid2"))

	// The free seeker subscribes: alerts come on.
	seedProfile(t, db, ctx, "u_ma_free2", "paid", "starter")
	w = doMe(t, mux, "GET", "/api/me/notifications", nil, "u_ma_free2", "")
	require.Equal(t, true, getPrefs(t, w.Body)["match_alerts"])
	// The subscriber's plan lapses: off with the plan, on again with it.
	seedProfile(t, db, ctx, "u_ma_paid2", "past_due", "starter")
	w = doMe(t, mux, "GET", "/api/me/notifications", nil, "u_ma_paid2", "")
	require.Equal(t, false, getPrefs(t, w.Body)["match_alerts"])
}

// The defaults a seeker without a profile row sees are a free seeker's.
func TestNotifications_NoProfileRowShowsAlertsOff(t *testing.T) {
	mux, _, _ := setupExtensionEnv(t)
	w := doMe(t, mux, "GET", "/api/me/notifications", nil, "u_ma_none", "")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, false, getPrefs(t, w.Body)["match_alerts"])
}

// A client that leaves match_alerts out changes nothing: a page loaded while
// the seeker was free and saved after they subscribed must not record its
// stale "off" as their choice.
func TestNotifications_OmittedMatchAlertsIsNotAChoice(t *testing.T) {
	mux, db, ctx := setupExtensionEnv(t)
	seedProfile(t, db, ctx, "u_ma_omit", "paid", "starter")

	w := doMe(t, mux, "PUT", "/api/me/notifications", map[string]any{
		"email_digest": "daily", "weekly_summary": true, "marketing_emails": false,
	}, "u_ma_omit", "idem-ma-6")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, true, getPrefs(t, w.Body)["match_alerts"])
	require.False(t, matchAlertsChosen(t, db, "u_ma_omit"))
}

// An opt-in stored before choices were recorded (match_alerts true, no
// choice time) is on; saving it unchanged records nothing, and turning it
// off is a choice.
func TestNotifications_LegacyOptInRow(t *testing.T) {
	mux, db, ctx := setupExtensionEnv(t)
	seedProfile(t, db, ctx, "u_ma_legacy", "free", "")
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET match_alerts = true WHERE id = 'u_ma_legacy'`)
	require.NoError(t, err)

	w := doMe(t, mux, "GET", "/api/me/notifications", nil, "u_ma_legacy", "")
	require.Equal(t, true, getPrefs(t, w.Body)["match_alerts"])
	w = doMe(t, mux, "PUT", "/api/me/notifications", notifBody(true), "u_ma_legacy", "idem-ma-7")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	require.Equal(t, true, getPrefs(t, w.Body)["match_alerts"])
	require.False(t, matchAlertsChosen(t, db, "u_ma_legacy"))

	w = doMe(t, mux, "PUT", "/api/me/notifications", notifBody(false), "u_ma_legacy", "idem-ma-8")
	require.Equal(t, false, getPrefs(t, w.Body)["match_alerts"])
	require.True(t, matchAlertsChosen(t, db, "u_ma_legacy"))
	seedProfile(t, db, ctx, "u_ma_legacy", "paid", "starter")
	on, err := candidatestore.WantsMatchAlerts(ctx, db, "u_ma_legacy")
	require.NoError(t, err)
	require.False(t, on, "off stays off after subscribing")
}
