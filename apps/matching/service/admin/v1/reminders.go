package v1

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/reminders"
)

// ReminderDeliveryRunner is one bounded delivery/cleanup pass. *reminders.Worker
// implements it.
type ReminderDeliveryRunner interface {
	RunOnce(ctx context.Context) (reminders.Summary, error)
	Cleanup(ctx context.Context) error
}

// ReminderDeliveryDeps bundles POST /_admin/applications/reminders/deliver.
type ReminderDeliveryDeps struct {
	Runner ReminderDeliveryRunner
}

type reminderDeliveryResponse struct {
	OK         bool `json:"ok"`
	Enqueued   int  `json:"enqueued"`
	Claimed    int  `json:"claimed"`
	Sent       int  `json:"sent"`
	Suppressed int  `json:"suppressed"`
	Deferred   int  `json:"deferred"`
	Failed     int  `json:"failed"`
}

// ReminderDeliveryHandler serves POST /_admin/applications/reminders/deliver.
// Trustage fires it every minute; each call runs one bounded pass so overlapping
// fires are safe through the outbox leases and dedupe keys. A failed pass
// answers 502 so Trustage retries; cleanup errors are logged without hiding a
// successful delivery pass.
func ReminderDeliveryHandler(deps ReminderDeliveryDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "reminder delivery unavailable")
			return
		}
		sum, err := deps.Runner.RunOnce(r.Context())
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/applications/reminders/deliver: pass failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "reminder_delivery_failed", "reminder delivery pass failed")
			return
		}
		if cErr := deps.Runner.Cleanup(r.Context()); cErr != nil {
			util.Log(r.Context()).WithError(cErr).Warn("_admin/applications/reminders/deliver: cleanup failed")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(reminderDeliveryResponse{
			OK: true, Enqueued: sum.Enqueued, Claimed: sum.Claimed, Sent: sum.Sent,
			Suppressed: sum.Suppressed, Deferred: sum.Deferred, Failed: sum.Failed,
		})
	}
}

// JobClosureSweepRunner runs one bounded closure-sweep pass.
// *reminders.ClosureSweep implements it.
type JobClosureSweepRunner interface {
	RunOnce(ctx context.Context) (reminders.ClosureSummary, error)
}

// JobClosureSweepDeps bundles POST /_admin/applications/job-closure-sweep.
type JobClosureSweepDeps struct {
	Runner JobClosureSweepRunner
}

type jobClosureSweepResponse struct {
	OK                 bool `json:"ok"`
	Closed             int  `json:"closed"`
	RemindersCancelled int  `json:"reminders_cancelled"`
	Suppressed         int  `json:"suppressed"`
	Notifications      int  `json:"notifications"`
}

// JobClosureSweepHandler serves POST /_admin/applications/job-closure-sweep.
// Trustage fires it every five minutes; a failed pass answers 502 for retry and
// overlapping passes are idempotent through the per-application claim.
func JobClosureSweepHandler(deps JobClosureSweepDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "job closure sweep unavailable")
			return
		}
		sum, err := deps.Runner.RunOnce(r.Context())
		if err != nil {
			util.Log(r.Context()).WithError(err).Error("_admin/applications/job-closure-sweep: pass failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "job_closure_sweep_failed", "job closure sweep pass failed")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(jobClosureSweepResponse{
			OK: true, Closed: sum.Closed, RemindersCancelled: sum.RemindersCancelled,
			Suppressed: sum.Suppressed, Notifications: sum.Notifications,
		})
	}
}
