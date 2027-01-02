package v1_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	adminv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/admin/v1"
	"github.com/stawi-opportunities/opportunities/pkg/moderation"
)

type fakeScamRunner struct {
	result moderation.ScamSweepResult
	err    error
	limit  int
}

func (f *fakeScamRunner) Sweep(_ context.Context, limit int) (moderation.ScamSweepResult, error) {
	f.limit = limit
	return f.result, f.err
}

func TestScamSweepHandler(t *testing.T) {
	runner := &fakeScamRunner{result: moderation.ScamSweepResult{
		Scanned: 5, Removed: 3, Unchanged: 2, Failures: 0, Within24h: 3,
	}}
	h := adminv1.ScamSweepHandler(adminv1.ScamSweepDeps{Runner: runner})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/moderation/scam-sweep", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, moderation.ScamSweepDefaultLimit, runner.limit)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 5, body["scanned"])
	require.EqualValues(t, 3, body["removed"])
	require.EqualValues(t, 2, body["unchanged"])
	require.EqualValues(t, 3, body["within_24h"])

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/moderation/scam-sweep?limit=25", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 25, runner.limit)

	for _, bad := range []string{"0", "-1", "501", "abc"} {
		rec = httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodPost, "/_admin/moderation/scam-sweep?limit="+bad, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, bad)
	}

	runner.err = errors.New("db unavailable")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/moderation/scam-sweep", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam-sweep", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	adminv1.ScamSweepHandler(adminv1.ScamSweepDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type fakeScamMetricsRunner struct {
	metrics moderation.ScamMetrics
	err     error
	since   time.Time
}

func (f *fakeScamMetricsRunner) Metrics(_ context.Context, since time.Time) (moderation.ScamMetrics, error) {
	f.since = since
	return f.metrics, f.err
}

func TestScamMetricsHandler(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	runner := &fakeScamMetricsRunner{metrics: moderation.ScamMetrics{
		Removed: 4, WithHandlingTime: 3, Within24h: 2, MaxHandlingSeconds: 7200, AvgHandlingSeconds: 3600,
	}}
	h := adminv1.ScamMetricsHandler(adminv1.ScamMetricsDeps{Runner: runner, Now: func() time.Time { return now }})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam/metrics?days=7", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, now.Add(-7*24*time.Hour), runner.since)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.EqualValues(t, 4, body["removed"])
	require.EqualValues(t, 3, body["with_handling_time"])
	require.EqualValues(t, 2, body["within_24h"])

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam/metrics?days=0", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam/metrics?days=400", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)

	runner.err = errors.New("db unavailable")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam/metrics", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/moderation/scam/metrics", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	adminv1.ScamMetricsHandler(adminv1.ScamMetricsDeps{})(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
