package v1_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	adminv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/admin/v1"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/alerts"
	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvupload"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
)

type fakeAlertSweeper struct {
	sum   alerts.SweepSummary
	err   error
	limit int
}

func (f *fakeAlertSweeper) Sweep(_ context.Context, limit int) (alerts.SweepSummary, error) {
	f.limit = limit
	return f.sum, f.err
}

func TestMatchAlertSweepHandler(t *testing.T) {
	runner := &fakeAlertSweeper{sum: alerts.SweepSummary{
		Sent: 3, ExpiredRecommendations: 2, RetentionDeleted: 5,
	}}
	h := adminv1.MatchAlertSweepHandler(adminv1.MatchAlertSweepDeps{Runner: runner})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/matches/alerts/sweep", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, alerts.SweepDefaultLimit, runner.limit)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 3, body["sent"])
	require.EqualValues(t, 2, body["expired_recommendations"])
	require.EqualValues(t, 5, body["retention_deleted"])

	h = adminv1.MatchAlertSweepHandler(adminv1.MatchAlertSweepDeps{Runner: runner, Limit: 25})
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/matches/alerts/sweep", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 25, runner.limit)

	runner.err = errors.New("db unavailable")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/matches/alerts/sweep", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/matches/alerts/sweep", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	adminv1.MatchAlertSweepHandler(adminv1.MatchAlertSweepDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type fakePlacementReembedSweeper struct {
	sum   placement.ReembedSummary
	err   error
	limit int
}

func (f *fakePlacementReembedSweeper) Sweep(_ context.Context, limit int) (placement.ReembedSummary, error) {
	f.limit = limit
	return f.sum, f.err
}

func TestPlacementReembedSweepHandler(t *testing.T) {
	runner := &fakePlacementReembedSweeper{sum: placement.ReembedSummary{
		Drained: 4, RetentionDeleted: 6,
	}}
	h := adminv1.PlacementReembedSweepHandler(adminv1.PlacementReembedSweepDeps{Runner: runner})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/candidates/placement-reembed/sweep", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, placement.ReembedBatchLimit, runner.limit)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 4, body["drained"])
	require.EqualValues(t, 6, body["retention_deleted"])

	h = adminv1.PlacementReembedSweepHandler(adminv1.PlacementReembedSweepDeps{Runner: runner, Limit: 10})
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 10, runner.limit)

	runner.err = errors.New("db unavailable")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	adminv1.PlacementReembedSweepHandler(adminv1.PlacementReembedSweepDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type fakeCVReaperRunner struct {
	sum cvupload.ReaperSummary
	err error
}

func (f fakeCVReaperRunner) RunOnce(context.Context) (cvupload.ReaperSummary, error) {
	return f.sum, f.err
}

func TestCVStructureReaperHandler(t *testing.T) {
	h := adminv1.CVStructureReaperHandler(adminv1.CVStructureReaperDeps{
		Runner: fakeCVReaperRunner{sum: cvupload.ReaperSummary{Failed: 2, Purged: 9}},
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/cv/structure/reap", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 2, body["failed"])
	require.EqualValues(t, 9, body["purged"])

	h = adminv1.CVStructureReaperHandler(adminv1.CVStructureReaperDeps{
		Runner: fakeCVReaperRunner{err: errors.New("db unavailable")},
	})
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	adminv1.CVStructureReaperHandler(adminv1.CVStructureReaperDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type fakeCandidateReembedRunner struct {
	rebuilt int
	err     error
	ran     bool
}

func (f *fakeCandidateReembedRunner) Step(context.Context) (int, error) {
	f.ran = true
	return f.rebuilt, f.err
}

func TestCandidateReembedSweepHandler(t *testing.T) {
	runner := &fakeCandidateReembedRunner{rebuilt: 7}
	h := adminv1.CandidateReembedSweepHandler(adminv1.CandidateReembedSweepDeps{Runner: runner})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/candidates/reembed/sweep", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, runner.ran)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 7, body["rebuilt"])

	runner.err = errors.New("embedder unavailable")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	adminv1.CandidateReembedSweepHandler(adminv1.CandidateReembedSweepDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
