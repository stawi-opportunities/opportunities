package v1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/fairness"
)

type fakePublicFairnessStore struct {
	days   int
	report fairness.Report
	err    error
}

func (f *fakePublicFairnessStore) Report(_ context.Context, days int) (fairness.Report, error) {
	f.days = days
	return f.report, f.err
}

func TestPublicFairnessReportHandler(t *testing.T) {
	t.Parallel()
	store := &fakePublicFairnessStore{report: fairness.Report{
		Status:  fairness.StatusInsufficientData,
		Summary: fairness.InsufficientSummaryText + ": no cells meet suppression.",
	}}
	h := PublicFairnessReportHandler(PublicFairnessDeps{Store: store})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/public/fairness-report", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, fairness.DefaultWindowDays, store.days)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	var got fairness.Report
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, fairness.StatusInsufficientData, got.Status)
	require.Contains(t, got.Summary, "Insufficient data / no gaps measurable yet")
	require.NotContains(t, rec.Body.String(), "candidate_id")

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/public/fairness-report?days=30", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 30, store.days)

	for _, bad := range []string{"0", "366", "x", "-1"} {
		rec = httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/public/fairness-report?days="+bad, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, bad)
	}
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/public/fairness-report", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	store.err = errors.New("boom")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/public/fairness-report", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	PublicFairnessReportHandler(PublicFairnessDeps{})(rec, httptest.NewRequest(http.MethodGet, "/public/fairness-report", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
