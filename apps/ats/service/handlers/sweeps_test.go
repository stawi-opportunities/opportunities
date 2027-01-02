package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

type fakeWorkspaceSweepRunner struct {
	cleared int
	err     error
	ran     bool
}

func (f *fakeWorkspaceSweepRunner) SweepAbandonedWorkspaces(context.Context) (int, error) {
	f.ran = true
	return f.cleared, f.err
}

func TestWorkspaceSweepHandler(t *testing.T) {
	runner := &fakeWorkspaceSweepRunner{cleared: 3}
	h := WorkspaceSweepHandler(WorkspaceSweepDeps{Runner: runner})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/workspaces/sweep", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, runner.ran)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 3, body["cleared"])

	runner.err = errors.New("tenancy down")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	WorkspaceSweepHandler(WorkspaceSweepDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type fakePostExpiryRunner struct {
	drafts   int64
	expired  int
	unpaid   int
	reminded int

	draftsErr   error
	expiredErr  error
	unpaidErr   error
	reminderErr error
	batches     []int
	calls       []string
}

func (f *fakePostExpiryRunner) PurgeDrafts(context.Context) (int64, error) {
	f.calls = append(f.calls, "drafts")
	return f.drafts, f.draftsErr
}

func (f *fakePostExpiryRunner) ExpirePosts(_ context.Context, batch int) (int, error) {
	f.calls = append(f.calls, "expire")
	f.batches = append(f.batches, batch)
	return f.expired, f.expiredErr
}

func (f *fakePostExpiryRunner) PurgeUnpaidPosts(_ context.Context, batch int) (int, error) {
	f.calls = append(f.calls, "unpaid")
	f.batches = append(f.batches, batch)
	return f.unpaid, f.unpaidErr
}

func (f *fakePostExpiryRunner) RemindExpiringPosts(_ context.Context, batch int) (int, error) {
	f.calls = append(f.calls, "remind")
	f.batches = append(f.batches, batch)
	return f.reminded, f.reminderErr
}

func TestPostExpirySweepHandler(t *testing.T) {
	runner := &fakePostExpiryRunner{drafts: 4, expired: 2, unpaid: 1, reminded: 3}
	h := PostExpirySweepHandler(PostExpirySweepDeps{Runner: runner, Batch: 17})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/posts/expiry-sweep", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 4, body["drafts_purged"])
	require.EqualValues(t, 2, body["posts_expired"])
	require.EqualValues(t, 1, body["unpaid_purged"])
	require.EqualValues(t, 3, body["reminders_queued"])
	require.Equal(t, []string{"drafts", "expire", "unpaid", "remind"}, runner.calls)
	require.Equal(t, []int{17, 17, 17}, runner.batches)

	// One failing step does not stop the others; the pass still fails with
	// 502 so Trustage retries it.
	failing := &fakePostExpiryRunner{expiredErr: errors.New("db unavailable")}
	rec = httptest.NewRecorder()
	PostExpirySweepHandler(PostExpirySweepDeps{Runner: failing})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.Equal(t, []string{"drafts", "expire", "unpaid", "remind"}, failing.calls)
	require.Equal(t, []int{defaultPostSweepBatch, defaultPostSweepBatch, defaultPostSweepBatch}, failing.batches)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	PostExpirySweepHandler(PostExpirySweepDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type fakePostPaymentRunner struct {
	res billing.ReconcileResult
	err error
}

func (f fakePostPaymentRunner) ReconcilePostPayments(context.Context) (billing.ReconcileResult, error) {
	return f.res, f.err
}

func TestPostPaymentReconcileHandler(t *testing.T) {
	h := PostPaymentReconcileHandler(PostPaymentReconcileDeps{Runner: fakePostPaymentRunner{
		res: billing.ReconcileResult{Examined: 5, Activated: 2, Failed: 1, Errors: 1, LatePaid: 1},
	}})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/posts/payments/reconcile", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 5, body["examined"])
	require.EqualValues(t, 2, body["activated"])
	require.EqualValues(t, 1, body["failed"])
	require.EqualValues(t, 1, body["errors"])
	require.EqualValues(t, 1, body["late_paid"])

	h = PostPaymentReconcileHandler(PostPaymentReconcileDeps{
		Runner: fakePostPaymentRunner{err: errors.New("checkout unavailable")},
	})
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	PostPaymentReconcileHandler(PostPaymentReconcileDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type fakePostRefundRunner struct {
	refunded int
	err      error
	batch    int
}

func (f *fakePostRefundRunner) SweepPostRefunds(_ context.Context, batch int) (int, error) {
	f.batch = batch
	return f.refunded, f.err
}

func TestPostRefundSweepHandler(t *testing.T) {
	runner := &fakePostRefundRunner{refunded: 2}
	h := PostRefundSweepHandler(PostRefundSweepDeps{Runner: runner})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/posts/refunds/sweep", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, defaultRefundSweepBatch, runner.batch)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 2, body["refunded"])

	custom := &fakePostRefundRunner{}
	h = PostRefundSweepHandler(PostRefundSweepDeps{Runner: custom, Batch: 23})
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 23, custom.batch)

	runner.err = errors.New("db down")
	rec = httptest.NewRecorder()
	PostRefundSweepHandler(PostRefundSweepDeps{Runner: runner})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	PostRefundSweepHandler(PostRefundSweepDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type fakeOutboxDrainRunner struct {
	sum business.OutboxDrainSummary
	err error
}

func (f fakeOutboxDrainRunner) RunOnce(context.Context) (business.OutboxDrainSummary, error) {
	return f.sum, f.err
}

func TestOutboxDrainHandler(t *testing.T) {
	h := OutboxDrainHandler(OutboxDrainDeps{Runner: fakeOutboxDrainRunner{sum: business.OutboxDrainSummary{
		NotificationsClaimed: 4, NotificationsSent: 3, NotificationsFailed: 1, NotificationsSkipped: 0,
		StagesClaimed: 2, StagesSent: 2, StagesFailed: 0, StagesSkipped: 0,
	}}})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/outbox/drain", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 4, body["notifications_claimed"])
	require.EqualValues(t, 3, body["notifications_sent"])
	require.EqualValues(t, 1, body["notifications_failed"])
	require.EqualValues(t, 2, body["stages_claimed"])
	require.EqualValues(t, 2, body["stages_sent"])

	h = OutboxDrainHandler(OutboxDrainDeps{Runner: fakeOutboxDrainRunner{err: errors.New("claim failed")}})
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	OutboxDrainHandler(OutboxDrainDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
