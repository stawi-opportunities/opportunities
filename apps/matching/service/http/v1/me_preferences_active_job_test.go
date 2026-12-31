package v1_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/preferences"
)

type fakeActiveJobs struct {
	limit    int
	setCalls []int
	inUse    int
	pending  *matching.CandidateRecommendationRecord
	setErr   error
}

func (f *fakeActiveJobs) ActiveJobLimit(context.Context, string) (int, error) {
	return f.limit, nil
}
func (f *fakeActiveJobs) SetActiveJobLimit(_ context.Context, _ string, limit int) error {
	f.setCalls = append(f.setCalls, limit)
	if f.setErr != nil {
		return f.setErr
	}
	f.limit = limit
	return nil
}
func (f *fakeActiveJobs) ActiveJobsCount(context.Context, string) (int, error) {
	return f.inUse, nil
}
func (f *fakeActiveJobs) PendingRecommendation(context.Context, string) (*matching.CandidateRecommendationRecord, error) {
	return f.pending, nil
}

type activePrefsBody struct {
	ActiveJobLimit        int `json:"active_job_limit"`
	MaxActiveJobLimit     int `json:"max_active_job_limit"`
	ActiveJobsInUse       int `json:"active_jobs_in_use"`
	PendingRecommendation *struct {
		OpportunityID string `json:"opportunity_id"`
		MatchID       string `json:"match_id"`
	} `json:"pending_recommendation"`
}

func activePrefsReq(t *testing.T, h http.Handler, method, body string) (*httptest.ResponseRecorder, activePrefsBody) {
	t.Helper()
	rec, _ := prefsReq(t, h, method, "KE", body)
	var out activePrefsBody
	if rec.Code == http.StatusOK {
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	}
	return rec, out
}

func TestMePreferences_ActiveJobLimitDefaultAndUsage(t *testing.T) {
	t.Parallel()
	store := &memPrefs{prefs: map[string]preferences.Prefs{"prof_1": {}}}
	active := &fakeActiveJobs{
		limit: 1, inUse: 1,
		pending: &matching.CandidateRecommendationRecord{OpportunityID: "opp_1", MatchID: "m_1", OfferedAt: time.Now()},
	}
	h := httpmw.NewCandidateAuth(nil)(v1.MePreferencesHandlerWithDeps(v1.MePreferencesDeps{
		Store: store, ActiveJobs: active, MaxActiveJobLimit: 5,
	}))
	resp, got := activePrefsReq(t, h, http.MethodGet, "")
	require.Equal(t, http.StatusOK, resp.Code)
	require.Equal(t, 1, got.ActiveJobLimit)
	require.Equal(t, 5, got.MaxActiveJobLimit)
	require.Equal(t, 1, got.ActiveJobsInUse)
	require.NotNil(t, got.PendingRecommendation)
	require.Equal(t, "opp_1", got.PendingRecommendation.OpportunityID)
}

func TestMePreferences_ActiveJobLimitPutValidationAndOmission(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		body        string
		cap         int
		startLimit  int
		wantStatus  int
		wantLimit   int
		wantSetCall int
	}{
		{"minimum accepted", `{"active_job_limit":1}`, 5, 1, 200, 1, 1},
		{"cap accepted", `{"active_job_limit":5}`, 5, 1, 200, 5, 1},
		{"custom cap accepted", `{"active_job_limit":3}`, 3, 1, 200, 3, 1},
		{"zero rejected", `{"active_job_limit":0}`, 5, 2, 400, 2, 0},
		{"negative rejected", `{"active_job_limit":-1}`, 5, 2, 400, 2, 0},
		{"above cap rejected", `{"active_job_limit":6}`, 5, 2, 400, 2, 0},
		{"above custom cap rejected", `{"active_job_limit":4}`, 3, 2, 400, 2, 0},
		{"omitted keeps value", `{"preferred_language":"fr"}`, 5, 2, 200, 2, 0},
		{"omitted on empty body keeps value", `{}`, 5, 3, 200, 3, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			store := &memPrefs{prefs: map[string]preferences.Prefs{"prof_1": {}}}
			active := &fakeActiveJobs{limit: tc.startLimit, inUse: 1}
			h := httpmw.NewCandidateAuth(nil)(v1.MePreferencesHandlerWithDeps(v1.MePreferencesDeps{
				Store: store, ActiveJobs: active, MaxActiveJobLimit: tc.cap,
			}))
			resp, got := activePrefsReq(t, h, http.MethodPut, tc.body)
			require.Equal(t, tc.wantStatus, resp.Code)
			require.Equal(t, tc.wantSetCall, len(active.setCalls), "set calls")
			if tc.wantStatus == http.StatusOK {
				require.Equal(t, tc.wantLimit, got.ActiveJobLimit)
				require.Equal(t, tc.cap, got.MaxActiveJobLimit)
			} else {
				require.Equal(t, tc.startLimit, active.limit, "rejected update leaves stored limit")
			}
		})
	}
}

func TestMePreferences_ActiveJobLimitLoweringKeepsUsageVisible(t *testing.T) {
	t.Parallel()
	store := &memPrefs{prefs: map[string]preferences.Prefs{"prof_1": {}}}
	active := &fakeActiveJobs{limit: 3, inUse: 2}
	h := httpmw.NewCandidateAuth(nil)(v1.MePreferencesHandlerWithDeps(v1.MePreferencesDeps{
		Store: store, ActiveJobs: active, MaxActiveJobLimit: 5,
	}))
	resp, got := activePrefsReq(t, h, http.MethodPut, `{"active_job_limit":1}`)
	require.Equal(t, http.StatusOK, resp.Code)
	require.Equal(t, 1, got.ActiveJobLimit)
	require.Equal(t, 2, got.ActiveJobsInUse, "lowering never drops active jobs")
}
