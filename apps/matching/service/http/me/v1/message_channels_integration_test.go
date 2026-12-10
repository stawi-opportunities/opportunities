//go:build integration

package v1_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/me/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

func getPrefs(t *testing.T, w interface{ Bytes() []byte }) map[string]any {
	t.Helper()
	var got map[string]any
	require.NoError(t, json.Unmarshal(w.Bytes(), &got))
	return got
}

// Before a seeker chooses, /me/notifications reports what happens today
// (WhatsApp, with SMS as the fallback, unless they opted into WhatsApp at
// onboarding) and says they have not chosen; a PUT with both channels records
// the choice and the decorator's lookup reads it back.
func TestNotifications_MessageChannelsRoundTrip(t *testing.T) {
	mux, db, ctx := setupExtensionEnv(t)
	const cand = "u_channels"
	seedProfile(t, db, ctx, cand, "free", "")
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET profile_id = 'prof_channels' WHERE id = $1`, cand)
	require.NoError(t, err)

	w := doMe(t, mux, "GET", "/api/me/notifications", nil, "prof_channels", "")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	got := getPrefs(t, w.Body)
	require.Equal(t, false, got["channels_chosen"])
	require.Equal(t, true, got["whatsapp"])
	require.Equal(t, true, got["sms"])
	require.Equal(t, false, got["whatsapp_available"], "no phone channel configured live")
	require.Equal(t, false, got["sms_available"])

	body := map[string]any{
		"email_digest": "weekly", "match_alerts": true, "weekly_summary": true, "marketing_emails": false,
		"whatsapp": false, "sms": true,
	}
	w = doMe(t, mux, "PUT", "/api/me/notifications", body, "prof_channels", "idem-ch-1")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	put := getPrefs(t, w.Body)
	require.Equal(t, false, put["whatsapp"])
	require.Equal(t, true, put["sms"])
	require.Equal(t, true, put["channels_chosen"])

	w = doMe(t, mux, "GET", "/api/me/notifications", nil, "prof_channels", "")
	got = getPrefs(t, w.Body)
	require.Equal(t, false, got["whatsapp"])
	require.Equal(t, true, got["sms"])
	require.Equal(t, true, got["channels_chosen"])
	require.Equal(t, true, got["match_alerts"])

	prefs, err := notify.MessageChannels(ctx, db, "prof_channels")
	require.NoError(t, err)
	require.Equal(t, notify.ChannelPrefs{Found: true, Chosen: true, SMS: true}, prefs)
}

// An older client that sends only the email settings leaves the channel
// choice alone; one channel without the other is refused.
func TestNotifications_ChannelFieldsAreAllOrNothing(t *testing.T) {
	mux, db, ctx := setupExtensionEnv(t)
	const cand = "u_channels_partial"
	seedProfile(t, db, ctx, cand, "free", "")
	_, err := db.ExecContext(ctx, `UPDATE candidate_profiles SET comm_whatsapp = true WHERE id = $1`, cand)
	require.NoError(t, err)

	w := doMe(t, mux, "PUT", "/api/me/notifications", map[string]any{
		"email_digest": "daily", "match_alerts": false, "weekly_summary": true, "marketing_emails": false,
	}, cand, "idem-ch-2")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())

	w = doMe(t, mux, "GET", "/api/me/notifications", nil, cand, "")
	got := getPrefs(t, w.Body)
	require.Equal(t, false, got["channels_chosen"], "no channel fields, no choice recorded")
	require.Equal(t, true, got["whatsapp"], "onboarding WhatsApp opt-in")
	require.Equal(t, false, got["sms"], "a WhatsApp opt-in is sent on WhatsApp only")

	w = doMe(t, mux, "PUT", "/api/me/notifications", map[string]any{
		"email_digest": "daily", "whatsapp": false,
	}, cand, "idem-ch-3")
	require.Equal(t, http.StatusBadRequest, w.Code, "body=%s", w.Body.String())

	prefs, err := notify.MessageChannels(ctx, db, cand)
	require.NoError(t, err)
	require.Equal(t, notify.ChannelPrefs{Found: true, WhatsApp: true}, prefs, "the refused PUT changed nothing")
}

// /me/notifications reports which phone channels can deliver, for an
// existing seeker, a new account and the PUT answer.
func TestNotifications_ReportsLivePhoneChannels(t *testing.T) {
	_, db, ctx := setupExtensionEnv(t)
	const cand = "u_channels_live"
	seedProfile(t, db, ctx, cand, "free", "")
	mux := http.NewServeMux()
	h := v1.NotificationsHandler(&v1.Deps{DB: db, PhoneChannels: notify.PhoneChannels{WhatsApp: true}})
	auth := httpmw.NewCandidateAuth(nil)
	mux.Handle("GET /api/me/notifications", auth(h))
	mux.Handle("PUT /api/me/notifications", auth(h))

	for _, who := range []string{cand, "u_no_row_yet"} {
		w := doMe(t, mux, "GET", "/api/me/notifications", nil, who, "")
		require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
		got := getPrefs(t, w.Body)
		require.Equal(t, true, got["whatsapp_available"], who)
		require.Equal(t, false, got["sms_available"], who)
	}

	w := doMe(t, mux, "PUT", "/api/me/notifications", map[string]any{
		"email_digest": "weekly", "match_alerts": true, "weekly_summary": true, "marketing_emails": false,
	}, cand, "idem-live-1")
	require.Equal(t, http.StatusOK, w.Code, "body=%s", w.Body.String())
	put := getPrefs(t, w.Body)
	require.Equal(t, true, put["whatsapp_available"])
	require.Equal(t, false, put["sms_available"])
}
