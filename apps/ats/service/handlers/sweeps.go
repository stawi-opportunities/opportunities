package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

const (
	defaultPostSweepBatch   = 200
	defaultRefundSweepBatch = 500
)

func requireSweepPOST(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodPost {
		return true
	}
	httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "method not allowed")
	return false
}

func writeSweepJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func sweepFailed(w http.ResponseWriter, ctx context.Context, endpoint string, code, message string, err error) {
	util.Log(ctx).WithError(err).Error(endpoint + ": pass failed")
	httpmw.ProblemJSON(w, http.StatusBadGateway, code, message)
}

// WorkspaceSweepRunner runs one bounded abandoned-workspace pass.
// *business.Service implements it.
type WorkspaceSweepRunner interface {
	SweepAbandonedWorkspaces(ctx context.Context) (int, error)
}

// WorkspaceSweepDeps bundles POST /_admin/workspaces/sweep.
type WorkspaceSweepDeps struct {
	Runner WorkspaceSweepRunner
}

type workspaceSweepResponse struct {
	OK      bool `json:"ok"`
	Cleared int  `json:"cleared"`
}

// WorkspaceSweepHandler serves POST /_admin/workspaces/sweep
// (definitions/trustage/ats-workspace-sweep.json, every five minutes). It
// removes the partition of an abandoned workspace create and then its
// reservation. A failed pass answers 502 so Trustage retries; overlapping
// runs are idempotent (tenancy NotFound counts as removed).
func WorkspaceSweepHandler(deps WorkspaceSweepDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireSweepPOST(w, r) {
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "workspace sweep unavailable")
			return
		}
		cleared, err := deps.Runner.SweepAbandonedWorkspaces(r.Context())
		if err != nil {
			sweepFailed(w, r.Context(), "_admin/workspaces/sweep", "workspace_sweep_failed", "workspace sweep pass failed", err)
			return
		}
		writeSweepJSON(w, workspaceSweepResponse{OK: true, Cleared: cleared})
	}
}

// PostExpirySweepRunner runs one bounded post-expiry pass: purge expired
// message drafts, close expired posts, purge abandoned unpaid posts and
// queue expiring-post reminders. *business.Service implements it.
type PostExpirySweepRunner interface {
	PurgeDrafts(ctx context.Context) (int64, error)
	ExpirePosts(ctx context.Context, batch int) (int, error)
	PurgeUnpaidPosts(ctx context.Context, batch int) (int, error)
	RemindExpiringPosts(ctx context.Context, batch int) (int, error)
}

// PostExpirySweepDeps bundles POST /_admin/posts/expiry-sweep.
type PostExpirySweepDeps struct {
	Runner PostExpirySweepRunner
	// Batch caps expired posts closed, unpaid posts purged and reminders
	// queued per pass (default 200).
	Batch int
}

type postExpirySweepResponse struct {
	OK              bool  `json:"ok"`
	DraftsPurged    int64 `json:"drafts_purged"`
	PostsExpired    int   `json:"posts_expired"`
	UnpaidPurged    int   `json:"unpaid_purged"`
	RemindersQueued int   `json:"reminders_queued"`
}

// PostExpirySweepHandler serves POST /_admin/posts/expiry-sweep
// (definitions/trustage/ats-post-expiry-sweep.json, every five minutes).
// Each step is bounded and idempotent across overlapping runs (optimistic
// versions, unique keys, once-per-end-time reminders). Every step is
// attempted; if any fails the endpoint answers 502 so Trustage retries.
func PostExpirySweepHandler(deps PostExpirySweepDeps) http.HandlerFunc {
	batch := deps.Batch
	if batch <= 0 {
		batch = defaultPostSweepBatch
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireSweepPOST(w, r) {
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "post expiry sweep unavailable")
			return
		}
		ctx := r.Context()
		resp := postExpirySweepResponse{OK: true}
		var errs []error

		drafts, err := deps.Runner.PurgeDrafts(ctx)
		if err != nil {
			errs = append(errs, fmt.Errorf("purge drafts: %w", err))
		} else {
			resp.DraftsPurged = drafts
		}
		expired, err := deps.Runner.ExpirePosts(ctx, batch)
		if err != nil {
			errs = append(errs, fmt.Errorf("expire posts: %w", err))
		} else {
			resp.PostsExpired = expired
		}
		unpaid, err := deps.Runner.PurgeUnpaidPosts(ctx, batch)
		if err != nil {
			errs = append(errs, fmt.Errorf("purge unpaid posts: %w", err))
		} else {
			resp.UnpaidPurged = unpaid
		}
		reminded, err := deps.Runner.RemindExpiringPosts(ctx, batch)
		if err != nil {
			errs = append(errs, fmt.Errorf("remind expiring posts: %w", err))
		} else {
			resp.RemindersQueued = reminded
		}
		if err := errors.Join(errs...); err != nil {
			sweepFailed(w, ctx, "_admin/posts/expiry-sweep", "post_expiry_sweep_failed", "post expiry sweep pass failed", err)
			return
		}
		writeSweepJSON(w, resp)
	}
}

// PostPaymentReconcileRunner runs one bounded posting-payment reconcile
// pass. *business.Service implements it.
type PostPaymentReconcileRunner interface {
	ReconcilePostPayments(ctx context.Context) (billing.ReconcileResult, error)
}

// PostPaymentReconcileDeps bundles POST /_admin/posts/payments/reconcile.
type PostPaymentReconcileDeps struct {
	Runner PostPaymentReconcileRunner
}

type postPaymentReconcileResponse struct {
	OK bool `json:"ok"`
	billing.ReconcileResult
}

// PostPaymentReconcileHandler serves POST /_admin/posts/payments/reconcile
// (definitions/trustage/ats-post-payments-reconcile.json, every minute).
// It confirms posting checkouts the poster never came back to poll; each
// activation is claimed idempotently. A failed pass answers 502 so Trustage
// retries.
func PostPaymentReconcileHandler(deps PostPaymentReconcileDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireSweepPOST(w, r) {
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "post payment reconcile unavailable")
			return
		}
		res, err := deps.Runner.ReconcilePostPayments(r.Context())
		if err != nil {
			sweepFailed(w, r.Context(), "_admin/posts/payments/reconcile", "post_payment_reconcile_failed", "post payment reconcile pass failed", err)
			return
		}
		writeSweepJSON(w, postPaymentReconcileResponse{OK: true, ReconcileResult: res})
	}
}

// PostRefundSweepRunner runs one bounded posting-refund pass.
// *business.Service implements it.
type PostRefundSweepRunner interface {
	SweepPostRefunds(ctx context.Context, batch int) (int, error)
}

// PostRefundSweepDeps bundles POST /_admin/posts/refunds/sweep.
type PostRefundSweepDeps struct {
	Runner PostRefundSweepRunner
	// Batch caps checkouts examined per pass (default 500).
	Batch int
}

type postRefundSweepResponse struct {
	OK       bool `json:"ok"`
	Refunded int  `json:"refunded"`
}

// PostRefundSweepHandler serves POST /_admin/posts/refunds/sweep
// (definitions/trustage/ats-post-refunds-sweep.json, every ten minutes). It
// completes recorded refunds whose withdrawal failed part way and applies
// full refunds the checkout reports. Idempotent; a failed pass answers 502
// so Trustage retries.
func PostRefundSweepHandler(deps PostRefundSweepDeps) http.HandlerFunc {
	batch := deps.Batch
	if batch <= 0 {
		batch = defaultRefundSweepBatch
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireSweepPOST(w, r) {
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "post refund sweep unavailable")
			return
		}
		refunded, err := deps.Runner.SweepPostRefunds(r.Context(), batch)
		if err != nil {
			sweepFailed(w, r.Context(), "_admin/posts/refunds/sweep", "post_refund_sweep_failed", "post refund sweep pass failed", err)
			return
		}
		writeSweepJSON(w, postRefundSweepResponse{OK: true, Refunded: refunded})
	}
}

// OutboxDrainRunner runs one bounded notification and stage outbox drain
// pass. *business.OutboxWorker implements it.
type OutboxDrainRunner interface {
	RunOnce(ctx context.Context) (business.OutboxDrainSummary, error)
}

// OutboxDrainDeps bundles POST /_admin/outbox/drain.
type OutboxDrainDeps struct {
	Runner OutboxDrainRunner
}

type outboxDrainResponse struct {
	OK bool `json:"ok"`
	business.OutboxDrainSummary
}

// OutboxDrainHandler serves POST /_admin/outbox/drain
// (definitions/trustage/ats-outbox-drain.json, every minute). One bounded
// pass claims and delivers notification emails/ICS, listing changes and
// seeker-visible application stage changes. Overlapping or retried runs are
// safe through the outbox leases and dedupe keys; a claim failure answers
// 502 so Trustage retries.
func OutboxDrainHandler(deps OutboxDrainDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireSweepPOST(w, r) {
			return
		}
		if deps.Runner == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "outbox drain unavailable")
			return
		}
		sum, err := deps.Runner.RunOnce(r.Context())
		if err != nil {
			sweepFailed(w, r.Context(), "_admin/outbox/drain", "outbox_drain_failed", "outbox drain pass failed", err)
			return
		}
		writeSweepJSON(w, outboxDrainResponse{OK: true, OutboxDrainSummary: sum})
	}
}
