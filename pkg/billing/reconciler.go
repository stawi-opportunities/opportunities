package billing

import (
	"context"

	"connectrpc.com/connect/v2"
	"time"

	"github.com/pitabwire/util"
)

// SubscriptionFinalizer applies cancel-at-period-end when the paid period
// has elapsed. Optional — when nil, Run only reconciles payment checkouts.
type SubscriptionFinalizer interface {
	FinalizeExpiredCancellations(ctx context.Context, limit int) (int64, error)
}

// Reconciler polls the payment provider for pending checkouts and drives
// confirmed ones through the Activator. It is the safety net behind the
// webhook: webhooks drop, and a status the UI never polled to completion
// would otherwise leave a paid candidate stuck on free. Designed to be
// invoked from a Trustage cron (POST /_admin/billing/reconcile) or a
// periodic goroutine.
type Reconciler struct {
	store     CheckoutStore
	gateway   Gateway
	activator *Activator
	finalizer SubscriptionFinalizer
	batch     int

	// Billing subscriptions (optional): GetSubscription sync, refunds.
	subReader  SubscriptionReader
	mirror     SubscriptionMirror
	collection CollectionClient
	refunds    SessionRefundReader
	refundRows RefundStore
	now        func() time.Time
}

// RefundStore is the refund-watch persistence. *Store implements it.
type RefundStore interface {
	ListRefundWatch(ctx context.Context, since time.Time, limit int) ([]Checkout, error)
	RecordRefundCheck(ctx context.Context, promptID, state, amount string) error
	ListRefundCancelPending(ctx context.Context, limit int) ([]Checkout, error)
	MarkRefundCancelled(ctx context.Context, promptID string) error
}

// WithSubscriptionSync makes each Run read up to batch billing
// subscriptions with GetSubscription and mirror them (lifecycle delivery
// is best-effort; this repairs missed events).
func (r *Reconciler) WithSubscriptionSync(reader SubscriptionReader, mirror SubscriptionMirror) *Reconciler {
	r.subReader, r.mirror = reader, mirror
	return r
}

// WithRefundWatch makes each Run read the refund signal of recently paid
// seeker plan checkouts: a full refund of a one-month pass ends it now
// (free plan); a full refund of a billing subscription payment is recorded
// and left to billing's subscription.refunded event, which knows the
// refunded period (the cancel of a refunded subscription is retried here);
// a partial refund is recorded only.
func (r *Reconciler) WithRefundWatch(refunds SessionRefundReader, rows RefundStore, mirror SubscriptionMirror, collection CollectionClient) *Reconciler {
	r.refunds, r.refundRows, r.mirror, r.collection = refunds, rows, mirror, collection
	return r
}

func (r *Reconciler) clock() time.Time {
	if r.now != nil {
		return r.now().UTC()
	}
	return time.Now().UTC()
}

// NewReconciler builds a Reconciler. batch bounds how many pending
// checkouts one Run examines; <=0 defaults to 100.
func NewReconciler(store CheckoutStore, gateway Gateway, activator *Activator, batch int) *Reconciler {
	if batch <= 0 {
		batch = 100
	}
	return &Reconciler{store: store, gateway: gateway, activator: activator, batch: batch}
}

// WithFinalizer attaches cancel-at-period-end processing to each Run.
func (r *Reconciler) WithFinalizer(f SubscriptionFinalizer) *Reconciler {
	r.finalizer = f
	return r
}

// ReconcileResult summarises one Run.
type ReconcileResult struct {
	Examined  int `json:"examined"`
	Activated int `json:"activated"`
	Failed    int `json:"failed"`
	Errors    int `json:"errors"`
	// LatePaid: failed checkouts that turned out paid on a re-poll.
	LatePaid      int   `json:"late_paid"`
	Cancellations int64 `json:"cancellations_finalized"`
	// StuckActivations: paid checkouts that exhausted activation retries.
	StuckActivations int64 `json:"stuck_activations"`
	// SupersededLast24h: paid checkouts not applied because a later purchase
	// was already active — money taken, nothing granted; review for refund.
	SupersededLast24h int64 `json:"superseded_last_24h"`
	// DuplicateSubscriptionsUnrefunded: paid duplicate subscriptions
	// (cancelled in billing, not granted) still owed a refund.
	DuplicateSubscriptionsUnrefunded int64 `json:"duplicate_subscriptions_unrefunded"`
	// SubscriptionsSynced: billing subscriptions read and mirrored.
	SubscriptionsSynced int `json:"subscriptions_synced"`
	// RefundsApplied: full refunds that ended a paid period (or recorded
	// one); RefundsPartial: partial refunds recorded.
	RefundsApplied int `json:"refunds_applied"`
	RefundsPartial int `json:"refunds_partial"`
}

// Run sweeps pending checkouts once. Per-checkout errors are logged and
// counted but never abort the sweep — one wedged payment must not block
// the rest. Returns the tallies for the caller (cron handler) to surface.
func (r *Reconciler) Run(ctx context.Context) (ReconcileResult, error) {
	log := util.Log(ctx)
	pending, err := r.store.ListPending(ctx, r.batch)
	if err != nil {
		return ReconcileResult{}, err
	}
	var res ReconcileResult
	res.Examined = len(pending)
	polled := make(map[string]bool, len(pending))
	for _, c := range pending {
		polled[c.PromptID] = true
		st, statusErr := r.gateway.CheckoutStatus(ctx, c.PromptID)
		if statusErr != nil {
			res.Errors++
			log.WithError(statusErr).WithField("prompt_id", c.PromptID).
				Warn("billing: reconcile: status poll failed")
			continue
		}
		switch st.Status {
		case StatusPaid:
			if actErr := r.activator.Activate(ctx, c.PromptID, StatusPaid, st.SubscriptionID, ""); actErr != nil {
				res.Errors++
				log.WithError(actErr).WithField("prompt_id", c.PromptID).
					Warn("billing: reconcile: activation failed")
				continue
			}
			res.Activated++
		case StatusFailed:
			if actErr := r.activator.Activate(ctx, c.PromptID, StatusFailed, st.SubscriptionID, st.Error); actErr != nil {
				res.Errors++
				log.WithError(actErr).WithField("prompt_id", c.PromptID).
					Warn("billing: reconcile: mark-failed failed")
				continue
			}
			res.Failed++
		default:
			// still pending — leave it for the next sweep.
		}
	}

	// A session that expired on our side can still settle at the provider;
	// re-poll failed checkouts for LatePaymentWindow and grant late payments.
	failed, err := r.store.ListRecentlyFailed(ctx, time.Now().Add(-LatePaymentWindow), r.batch)
	if err != nil {
		res.Errors++
		log.WithError(err).Warn("billing: reconcile: list recently failed failed")
	}
	for _, c := range failed {
		if polled[c.PromptID] {
			continue // just polled above (and found failed)
		}
		res.Examined++
		st, statusErr := r.gateway.CheckoutStatus(ctx, c.PromptID)
		if statusErr != nil {
			res.Errors++
			log.WithError(statusErr).WithField("prompt_id", c.PromptID).
				Warn("billing: reconcile: failed-checkout re-poll failed")
			continue
		}
		if st.Status != StatusPaid {
			if tErr := r.store.TouchChecked(ctx, c.PromptID); tErr != nil {
				res.Errors++
				log.WithError(tErr).WithField("prompt_id", c.PromptID).
					Warn("billing: reconcile: touch failed checkout failed")
			}
			continue
		}
		if actErr := r.activator.Activate(ctx, c.PromptID, StatusPaid, st.SubscriptionID, ""); actErr != nil {
			res.Errors++
			log.WithError(actErr).WithField("prompt_id", c.PromptID).
				Warn("billing: reconcile: late-payment activation failed")
			continue
		}
		res.LatePaid++
		res.Activated++
		log.WithField("prompt_id", c.PromptID).
			Info("billing: reconcile: failed checkout settled late; pass granted")
	}

	// Paid checkouts whose activation failed (DB blip after the ledger
	// write) would otherwise leave a paying user on free forever.
	unactivated, err := r.store.ListPaidUnactivated(ctx, r.batch)
	if err != nil {
		res.Errors++
		log.WithError(err).Warn("billing: reconcile: list paid-unactivated failed")
	}
	for _, c := range unactivated {
		res.Examined++
		if actErr := r.activator.Activate(ctx, c.PromptID, StatusPaid, c.SubscriptionID, ""); actErr != nil {
			res.Errors++
			log.WithError(actErr).WithField("prompt_id", c.PromptID).
				Warn("billing: reconcile: activation retry failed")
			continue
		}
		res.Activated++
	}

	stuck, err := r.store.CountStuckActivations(ctx)
	if err != nil {
		res.Errors++
		log.WithError(err).Warn("billing: reconcile: count stuck activations failed")
	} else if stuck > 0 {
		res.StuckActivations = stuck
		log.WithField("stuck_activations", stuck).
			Error("billing: paid checkouts exhausted activation retries — users paid without entitlement; investigate activation_error")
	}

	superseded, err := r.store.CountSupersededSince(ctx, time.Now().Add(-24*time.Hour))
	if err != nil {
		res.Errors++
		log.WithError(err).Warn("billing: reconcile: count superseded failed")
	} else if superseded > 0 {
		res.SupersededLast24h = superseded
		log.WithField("superseded_last_24h", superseded).
			Error("billing: paid checkouts superseded by a later purchase — review for refund (activation_outcome='superseded')")
	}

	dups, err := r.store.CountDuplicateSubscriptionsUnrefunded(ctx)
	if err != nil {
		res.Errors++
		log.WithError(err).Warn("billing: reconcile: count duplicate subscriptions failed")
	} else if dups > 0 {
		res.DuplicateSubscriptionsUnrefunded = dups
		log.WithField("duplicate_subscriptions_unrefunded", dups).
			Error("billing: duplicate subscriptions paid and cancelled but not refunded — refund them (activation_outcome='duplicate_subscription')")
	}

	r.syncSubscriptions(ctx, &res)
	r.watchRefunds(ctx, &res)

	if r.finalizer != nil {
		n, finErr := r.finalizer.FinalizeExpiredCancellations(ctx, r.batch)
		if finErr != nil {
			res.Errors++
			log.WithError(finErr).Warn("billing: reconcile: cancel finalization failed")
		} else {
			res.Cancellations = n
		}
	}

	log.WithField("examined", res.Examined).
		WithField("activated", res.Activated).
		WithField("failed", res.Failed).
		WithField("cancellations", res.Cancellations).
		WithField("subscriptions_synced", res.SubscriptionsSynced).
		WithField("refunds_applied", res.RefundsApplied).
		WithField("errors", res.Errors).
		Info("billing: reconcile sweep complete")
	return res, nil
}

// syncSubscriptions mirrors billing's view of up to batch subscriptions:
// ACTIVE with a future period end is paid to that end; CANCELLED/EXPIRED
// (or cancel at period end) will not renew. PENDING and an ACTIVE period
// already over (renewal in collection) are left to the lifecycle events.
func (r *Reconciler) syncSubscriptions(ctx context.Context, res *ReconcileResult) {
	if r.subReader == nil || r.mirror == nil {
		return
	}
	log := util.Log(ctx)
	subs, err := r.mirror.ListBillingSubscribers(ctx, r.batch)
	if err != nil {
		res.Errors++
		log.WithError(err).Warn("billing: reconcile: list billing subscribers failed")
		return
	}
	now := r.clock()
	for _, s := range subs {
		if ctx.Err() != nil {
			return
		}
		l := log.WithField("candidate_id", s.CandidateID).WithField("subscription_id", s.BillingSubscriptionID)
		sub, getErr := r.subReader.GetSubscription(ctx, s.BillingSubscriptionID)
		if getErr != nil {
			res.Errors++
			l.WithError(getErr).Warn("billing: reconcile: get subscription failed")
			continue
		}
		ch, ok := changeFromSubscription(s, sub, now)
		if ok {
			if _, applyErr := r.mirror.ApplySubscriptionChange(ctx, ch); applyErr != nil {
				res.Errors++
				l.WithError(applyErr).Warn("billing: reconcile: mirror subscription failed")
				continue
			}
		}
		if tErr := r.mirror.TouchBillingSynced(ctx, s.CandidateID); tErr != nil {
			res.Errors++
			l.WithError(tErr).Warn("billing: reconcile: touch synced failed")
			continue
		}
		res.SubscriptionsSynced++
	}
}

// changeFromSubscription maps a billing subscription read to the mirror
// change, if any.
func changeFromSubscription(s BillingSubscriber, sub BillingSubscription, now time.Time) (SubscriptionChange, bool) {
	ch := SubscriptionChange{
		CandidateKey:      s.CandidateID,
		SubscriptionID:    s.BillingSubscriptionID,
		PeriodEnd:         sub.CurrentPeriodEnd,
		CancelAtPeriodEnd: sub.CancelAtPeriodEnd,
	}
	switch sub.State {
	case BillingStateActive:
		if sub.CurrentPeriodEnd.IsZero() || !sub.CurrentPeriodEnd.After(now) {
			return SubscriptionChange{}, false
		}
		ch.Kind = ChangePaid
		return ch, true
	case BillingStateCancelled, BillingStateExpired:
		ch.Kind = ChangeCancelled
		ch.Ended = sub.CurrentPeriodEnd.IsZero() || !sub.CurrentPeriodEnd.After(now)
		return ch, true
	default:
		return SubscriptionChange{}, false
	}
}

// watchRefunds applies refunds of recently paid seeker plan checkouts and
// retries the billing cancel of refunded subscriptions.
func (r *Reconciler) watchRefunds(ctx context.Context, res *ReconcileResult) {
	if r.refunds == nil || r.refundRows == nil || r.mirror == nil {
		return
	}
	log := util.Log(ctx)
	rows, err := r.refundRows.ListRefundWatch(ctx, r.clock().Add(-RefundWatch), r.batch)
	if err != nil {
		res.Errors++
		log.WithError(err).Warn("billing: reconcile: list refund watch failed")
		return
	}
	for _, c := range rows {
		if ctx.Err() != nil {
			return
		}
		l := log.WithField("prompt_id", c.PromptID).WithField("candidate_id", c.CandidateID)
		ref, rErr := r.refunds.GetSessionRefund(ctx, c.PromptID)
		if rErr != nil {
			res.Errors++
			l.WithError(rErr).Warn("billing: reconcile: refund status read failed")
			continue
		}
		switch ref.State {
		case RefundFull:
			out, aErr := r.mirror.ApplyFullRefund(ctx, c.PromptID)
			if aErr != nil {
				res.Errors++
				l.WithError(aErr).Error("billing: reconcile: apply full refund failed")
				continue
			}
			if out.Applied {
				res.RefundsApplied++
				l.WithField("ended_access", out.EndedAccess).Info("billing: reconcile: full refund applied")
			}
			if out.Deferred {
				l.WithField("subscription_id", out.BillingSubscriptionID).
					Info("billing: reconcile: full refund of a subscription payment recorded; billing's subscription.refunded event ends its period")
			}
		case RefundPartial:
			if recErr := r.refundRows.RecordRefundCheck(ctx, c.PromptID, ref.State, ref.Amount); recErr != nil {
				res.Errors++
				l.WithError(recErr).Warn("billing: reconcile: record partial refund failed")
				continue
			}
			if c.RefundState != RefundPartial {
				res.RefundsPartial++
				l.WithField("refunded_amount", ref.Amount).Info("billing: reconcile: partial refund recorded (access unchanged)")
			}
		default:
			if recErr := r.refundRows.RecordRefundCheck(ctx, c.PromptID, "", ""); recErr != nil {
				res.Errors++
				l.WithError(recErr).Warn("billing: reconcile: touch refund check failed")
			}
		}
	}
	r.cancelRefundedSubscriptions(ctx, res)
}

// cancelRefundedSubscriptions cancels the billing subscription of every
// fully refunded subscription checkout, so it never renews. Retried every
// Run until billing accepts it.
func (r *Reconciler) cancelRefundedSubscriptions(ctx context.Context, res *ReconcileResult) {
	if r.collection == nil {
		return
	}
	log := util.Log(ctx)
	rows, err := r.refundRows.ListRefundCancelPending(ctx, r.batch)
	if err != nil {
		res.Errors++
		log.WithError(err).Warn("billing: reconcile: list refunded subscriptions failed")
		return
	}
	for _, c := range rows {
		if ctx.Err() != nil {
			return
		}
		l := log.WithField("prompt_id", c.PromptID).WithField("subscription_id", c.BillingSubscriptionID)
		if _, cErr := r.collection.CancelSubscription(ctx, c.BillingSubscriptionID); cErr != nil &&
			connect.CodeOf(cErr) != connect.CodeFailedPrecondition { // not active: nothing left to renew
			res.Errors++
			l.WithError(cErr).Warn("billing: reconcile: cancel refunded subscription failed; retrying next run")
			continue
		}
		if mErr := r.refundRows.MarkRefundCancelled(ctx, c.PromptID); mErr != nil {
			res.Errors++
			l.WithError(mErr).Warn("billing: reconcile: mark refund cancelled failed")
			continue
		}
		l.Info("billing: reconcile: refunded subscription will not renew")
	}
}
