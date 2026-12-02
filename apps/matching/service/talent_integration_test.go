//go:build integration

package service_test

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func seedTalent(t *testing.T, db *sql.DB, profileID, status, title string, discoverable bool) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO candidate_profiles (id, profile_id, status, name, current_title, skills, bio, employer_discoverable, employer_discoverable_at)
		VALUES ($1, $2, $3, $4, $5, ARRAY['go','postgres'], 'Backend developer', $6, CASE WHEN $6 THEN NOW() END)`,
		util.IDString(), profileID, status, "Name "+profileID, title, discoverable)
	require.NoError(t, err)
}

func getJSON(t *testing.T, h http.Handler, method, target, profile string, body []byte, out any) int {
	t.Helper()
	req := httptest.NewRequest(method, target, bytes.NewReader(body))
	if profile != "" {
		req.Header.Set("X-Profile-ID", profile)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if out != nil && rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), out), rec.Body.String())
	}
	return rec.Code
}

// Only candidates who opted in to employer discovery (and are not paused
// or hired) are ever offered to an employer; opting out takes effect at once.
func TestTalent_OnlyConsentedCandidates(t *testing.T) {
	db := testhelpers.PostgresContainer(t, t.Context())
	seedTalent(t, db, "opted-in", "active", "Go engineer", true)
	seedTalent(t, db, "unverified-opted-in", "unverified", "Go developer", true)
	seedTalent(t, db, "never-asked", "active", "Go engineer", false)
	seedTalent(t, db, "paused", "paused", "Go engineer", true)
	seedTalent(t, db, "designer", "active", "Product designer", true)

	search := httpv1.TalentSearchHandler(db)
	var res struct {
		Talent []httpv1.TalentHit `json:"talent"`
	}
	require.Equal(t, http.StatusOK, getJSON(t, search, http.MethodGet, "/_internal/talent?"+url.Values{"q": {"Senior Go engineer, Postgres"}}.Encode(), "", nil, &res))
	got := map[string]bool{}
	for _, h := range res.Talent {
		got[h.ProfileID] = true
		require.False(t, h.ConsentedAt.IsZero())
	}
	require.True(t, got["opted-in"])
	require.True(t, got["unverified-opted-in"])
	require.False(t, got["never-asked"], "no consent, never suggested")
	require.False(t, got["paused"], "a paused candidate is not suggested")

	consent := httpv1.TalentConsentHandler(db)
	var c httpv1.EmployerDiscovery
	require.Equal(t, http.StatusOK, getJSON(t, consent, http.MethodGet, "/_internal/talent/consent?profile_id=opted-in", "", nil, &c))
	require.True(t, c.Discoverable)
	require.NotNil(t, c.Since)
	require.Equal(t, http.StatusOK, getJSON(t, consent, http.MethodGet, "/_internal/talent/consent?profile_id=never-asked", "", nil, &c))
	require.False(t, c.Discoverable)
	require.Equal(t, http.StatusBadRequest, getJSON(t, consent, http.MethodGet, "/_internal/talent/consent", "", nil, nil))

	// The candidate withdraws, then opts back in.
	me := httpmw.NewCandidateAuth(nil)(httpv1.EmployerDiscoveryHandler(db))
	require.Equal(t, http.StatusOK, getJSON(t, me, http.MethodPut, "/me/employer-discovery", "opted-in", []byte(`{"discoverable":false}`), &c))
	require.False(t, c.Discoverable)
	require.Equal(t, http.StatusOK, getJSON(t, search, http.MethodGet, "/_internal/talent?q=go", "", nil, &res))
	for _, h := range res.Talent {
		require.NotEqual(t, "opted-in", h.ProfileID, "a withdrawn consent is honoured immediately")
	}
	require.Equal(t, http.StatusOK, getJSON(t, me, http.MethodPut, "/me/employer-discovery", "never-asked", []byte(`{"discoverable":true}`), &c))
	require.True(t, c.Discoverable)
	require.NotNil(t, c.Since)
	require.Equal(t, http.StatusBadRequest, getJSON(t, me, http.MethodPut, "/me/employer-discovery", "never-asked", []byte(`{}`), nil))
	require.Equal(t, http.StatusNotFound, getJSON(t, me, http.MethodPut, "/me/employer-discovery", "no-profile", []byte(`{"discoverable":true}`), nil))
}
