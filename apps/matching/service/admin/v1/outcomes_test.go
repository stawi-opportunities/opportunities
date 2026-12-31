package v1

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
)

type fakeOutcomeMetrics struct {
	since, until time.Time
	metrics      applications.OutcomeMetrics
	err          error
}

func (f *fakeOutcomeMetrics) Metrics(_ context.Context, since, until time.Time) (applications.OutcomeMetrics, error) {
	f.since, f.until = since, until
	return f.metrics, f.err
}

func TestOutcomeMetricsHandler(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)
	f := &fakeOutcomeMetrics{metrics: applications.OutcomeMetrics{
		Funnel:          applications.OutcomeFunnel{Applications: 4, Applied: 4, Interview: 2, Hired: 1},
		CurrentOutcomes: map[string]int64{"hired": 1},
		BySource:        []applications.OutcomeSourceSummary{{Source: "stawi_hire", Applications: 2}},
		Breakdowns:      []applications.OutcomeBreakdown{{Source: "stawi_hire", Outcome: "hired", Verification: "platform_confirmed", Count: 1}},
	}}
	h := OutcomeMetricsHandler(OutcomeMetricsDeps{Store: f, Now: func() time.Time { return now }})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/applications/outcomes/metrics?days=14", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, now.Add(-14*24*time.Hour), f.since)
	require.Equal(t, now, f.until)
	var m applications.OutcomeMetrics
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &m))
	require.Equal(t, int64(4), m.Funnel.Applications)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	body := rec.Body.String()
	require.NotContains(t, body, "candidate_id")
	require.NotContains(t, body, "cand_")

	for _, bad := range []string{"0", "366", "x"} {
		rec = httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/_admin/applications/outcomes/metrics?days="+bad, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, bad)
	}

	// Errors map to a problem response.
	f.err = context.DeadlineExceeded
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/applications/outcomes/metrics", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)
}
