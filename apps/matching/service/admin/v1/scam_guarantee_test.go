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
	"github.com/stawi-opportunities/opportunities/pkg/scamguarantee"
)

type fakeGuaranteeSweeper struct {
	result scamguarantee.SweepResult
	err    error
	limit  int
}

func (f *fakeGuaranteeSweeper) Sweep(_ context.Context, limit int) (scamguarantee.SweepResult, error) {
	f.limit = limit
	return f.result, f.err
}

func TestScamGuaranteeSweepHandler(t *testing.T) {
	runner := &fakeGuaranteeSweeper{result: scamguarantee.SweepResult{
		ListingsScanned: 2, CasesCreated: 3, CasesProcessed: 3, Refunded: 2, Queued: 1,
	}}
	h := adminv1.ScamGuaranteeSweepHandler(adminv1.ScamGuaranteeSweepDeps{Runner: runner})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/moderation/scam-guarantee/sweep", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, scamguarantee.DefaultSweepLimit, runner.limit)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 3, body["cases_created"])
	require.EqualValues(t, 2, body["refunded"])
	require.EqualValues(t, 1, body["queued"])

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/moderation/scam-guarantee/sweep?limit=25", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 25, runner.limit)
	for _, bad := range []string{"0", "-1", "501", "abc"} {
		rec = httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodPost, "/_admin/moderation/scam-guarantee/sweep?limit="+bad, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, bad)
	}

	runner.err = errors.New("db unavailable")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/moderation/scam-guarantee/sweep", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam-guarantee/sweep", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	rec = httptest.NewRecorder()
	adminv1.ScamGuaranteeSweepHandler(adminv1.ScamGuaranteeSweepDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type fakeGuaranteeMetrics struct {
	metrics scamguarantee.Metrics
	err     error
	since   time.Time
}

func (f *fakeGuaranteeMetrics) Metrics(_ context.Context, since time.Time) (scamguarantee.Metrics, error) {
	f.since = since
	return f.metrics, f.err
}

func TestScamGuaranteeMetricsHandler(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	runner := &fakeGuaranteeMetrics{metrics: scamguarantee.Metrics{
		Total: 5, Pending: 1, Refunded: 3, NoPayment: 1, WithHandlingTime: 4,
		AvgHandlingSeconds: 900, MaxHandlingSeconds: 1800,
	}}
	h := adminv1.ScamGuaranteeMetricsHandler(adminv1.ScamGuaranteeMetricsDeps{Runner: runner, Now: func() time.Time { return now }})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam-guarantee/metrics?days=7", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, now.Add(-7*24*time.Hour), runner.since)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.EqualValues(t, 5, body["total"])
	require.EqualValues(t, 3, body["refunded"])
	require.EqualValues(t, 1800, body["max_handling_seconds"])

	for _, bad := range []string{"0", "366", "abc"} {
		rec = httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam-guarantee/metrics?days="+bad, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, bad)
	}
	runner.err = errors.New("db unavailable")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam-guarantee/metrics", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)
	rec = httptest.NewRecorder()
	adminv1.ScamGuaranteeMetricsHandler(adminv1.ScamGuaranteeMetricsDeps{})(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type fakeGuaranteeLister struct {
	cases  []scamguarantee.Case
	err    error
	filter scamguarantee.CaseFilter
}

func (f *fakeGuaranteeLister) ListCases(_ context.Context, filter scamguarantee.CaseFilter) ([]scamguarantee.Case, error) {
	f.filter = filter
	return f.cases, f.err
}

func TestScamGuaranteeCasesHandler(t *testing.T) {
	lister := &fakeGuaranteeLister{cases: []scamguarantee.Case{{
		IdempotencyKey: "k1", ListingSlug: "scam-1", SeekerID: "seeker-1",
		Status: scamguarantee.StatusRefunded, BillingInvoiceID: "inv_1", RefundID: "rf_1",
		CreditNoteID: "cn_1", HandlingSeconds: func() *int64 { v := int64(120); return &v }(),
	}}}
	h := adminv1.ScamGuaranteeCasesHandler(adminv1.ScamGuaranteeCasesDeps{Lister: lister})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam-guarantee/cases?status=refunded&slug=scam-1&limit=25", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 25, lister.filter.Limit)
	require.Equal(t, scamguarantee.StatusRefunded, lister.filter.Status)
	require.Equal(t, "scam-1", lister.filter.Slug)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.EqualValues(t, 1, body["count"])
	cases := body["cases"].([]any)
	require.Equal(t, "rf_1", cases[0].(map[string]any)["refund_id"])

	for _, q := range []string{"?status=bogus", "?limit=0", "?limit=501", "?limit=abc"} {
		rec = httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam-guarantee/cases"+q, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, q)
	}
	lister.err = errors.New("db unavailable")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/moderation/scam-guarantee/cases", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)
	rec = httptest.NewRecorder()
	adminv1.ScamGuaranteeCasesHandler(adminv1.ScamGuaranteeCasesDeps{})(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
