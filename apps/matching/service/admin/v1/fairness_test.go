package v1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/fairness"
)

type fakeFairnessStore struct {
	days   int
	report fairness.Report
	err    error
}

func (f *fakeFairnessStore) Report(_ context.Context, days int) (fairness.Report, error) {
	f.days = days
	return f.report, f.err
}

func TestFairnessReportHandler(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	store := &fakeFairnessStore{report: fairness.Report{
		GeneratedAt: now,
		Status:      fairness.StatusMeasured,
		Summary:     "Measured aggregate fairness metrics.",
		Dimensions: []fairness.DimensionReport{{
			Dimension: fairness.DimensionOccupation,
			Cells: []fairness.GroupCell{{
				Occupation: "nurse", Group: "nurse", Seekers: 10,
				Match: fairness.RateValue{Numerator: 9, Denominator: 10, Rate: 0.9},
			}},
		}},
	}}
	h := FairnessReportHandler(FairnessReportDeps{Store: store})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/fairness/report?days=14", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 14, store.days)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"))
	var got fairness.Report
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Equal(t, fairness.StatusMeasured, got.Status)
	require.Len(t, got.Dimensions, 1)
	body := rec.Body.String()
	require.NotContains(t, body, "candidate_id")
	require.NotContains(t, body, "opportunity_id")
	require.NotContains(t, body, "prof-")

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/fairness/report", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, fairness.DefaultWindowDays, store.days)

	for _, bad := range []string{"0", "366", "x", "-1"} {
		rec = httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/_admin/fairness/report?days="+bad, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, bad)
	}

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/fairness/report", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	store.err = errors.New("boom")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/fairness/report", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	FairnessReportHandler(FairnessReportDeps{})(rec, httptest.NewRequest(http.MethodGet, "/_admin/fairness/report", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
