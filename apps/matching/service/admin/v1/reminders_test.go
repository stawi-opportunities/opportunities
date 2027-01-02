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
	"github.com/stawi-opportunities/opportunities/pkg/reminders"
)

type fakeReminderRunner struct {
	sum        reminders.Summary
	err        error
	cleanupErr error
	ran        bool
	cleaned    bool
}

func (f *fakeReminderRunner) RunOnce(context.Context) (reminders.Summary, error) {
	f.ran = true
	return f.sum, f.err
}

func (f *fakeReminderRunner) Cleanup(context.Context) error {
	f.cleaned = true
	return f.cleanupErr
}

func TestReminderDeliveryHandler(t *testing.T) {
	runner := &fakeReminderRunner{sum: reminders.Summary{
		Enqueued: 2, Claimed: 3, Sent: 4, Suppressed: 5, Deferred: 6, Failed: 1,
	}}
	h := adminv1.ReminderDeliveryHandler(adminv1.ReminderDeliveryDeps{Runner: runner})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/applications/reminders/deliver", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, runner.ran)
	require.True(t, runner.cleaned)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 2, body["enqueued"])
	require.EqualValues(t, 3, body["claimed"])
	require.EqualValues(t, 4, body["sent"])
	require.EqualValues(t, 5, body["suppressed"])
	require.EqualValues(t, 6, body["deferred"])
	require.EqualValues(t, 1, body["failed"])

	// Cleanup failure is logged but does not fail the delivered pass.
	runner.cleanupErr = errors.New("cleanup failed")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	// A failed pass maps to 502 for Trustage retry.
	runner.err = errors.New("notification service down")
	runner.cleanupErr = nil
	runner.cleaned = false
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.False(t, runner.cleaned, "cleanup must not run after a failed pass")

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	adminv1.ReminderDeliveryHandler(adminv1.ReminderDeliveryDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

type fakeClosureRunner struct {
	sum reminders.ClosureSummary
	err error
}

func (f fakeClosureRunner) RunOnce(context.Context) (reminders.ClosureSummary, error) {
	return f.sum, f.err
}

func TestJobClosureSweepHandler(t *testing.T) {
	h := adminv1.JobClosureSweepHandler(adminv1.JobClosureSweepDeps{
		Runner: fakeClosureRunner{sum: reminders.ClosureSummary{
			Closed: 7, RemindersCancelled: 3, Suppressed: 2, Notifications: 7,
		}},
	})
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/applications/job-closure-sweep", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 7, body["closed"])
	require.EqualValues(t, 3, body["reminders_cancelled"])
	require.EqualValues(t, 2, body["suppressed"])
	require.EqualValues(t, 7, body["notifications"])

	h = adminv1.JobClosureSweepHandler(adminv1.JobClosureSweepDeps{
		Runner: fakeClosureRunner{err: errors.New("db unavailable")},
	})
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	adminv1.JobClosureSweepHandler(adminv1.JobClosureSweepDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
