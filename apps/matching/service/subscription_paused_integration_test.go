//go:build integration

package service_test

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// suspendAtPeriodEnd ends the subscriber's paid period a minute ago and
// has billing suspend the subscription with renewal invoice inv (billing's
// state read through stubs that predate SUSPENDED: "4").
func (e *subsEnv) suspendAtPeriodEnd(cand *domain.CandidateProfile, billingSub, inv string) time.Time {
	e.t.Helper()
	ended := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2, billing_period_end = $2 WHERE id = $1`, cand.ID, ended)
	e.bill.set(func(f *billingFake) {
		s := f.subs[billingSub]
		s.State, s.CurrentPeriodEnd = "4", ended
		s.SuspendedAt, s.LastRenewInvoiceID = time.Now().UTC().Format(time.RFC3339), inv
		f.subs[billingSub] = s
	})
	return ended
}

func (e *subsEnv) lifecycleEvent(kind, billingSub string, cand *domain.CandidateProfile, state, inv string, data map[string]any) billing.LifecycleEvent {
	return billing.LifecycleEvent{Event: kind, SubscriptionID: billingSub, PlanID: "bp_starter", State: state,
		ExternalEntityID: cand.ID, ExternalEntityType: billing.ExternalEntityTypeSeeker, InvoiceID: inv, Data: data}
}

// The owner's rule: the plan stops the moment the paid period ends without
// a renewal, and paying the renewal gives full service again at once, for
// a full month from the payment.
func TestSubscriptionPaused_AtPeriodEndAndRenewedFromTheDashboard(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_paused"
	cand, billingSub, _ := e.subscribe(sub)

	// past_due while the period runs (old billing's dunning): no change.
	e.deliver(e.lifecycleEvent(billing.LifecyclePastDue, billingSub, cand, "ACTIVE", "inv_due",
		map[string]any{"currentPeriodEnd": cand.CurrentPeriodEnd.UTC().Format(time.RFC3339)}))
	require.Equal(t, domain.SubscriptionPaid, e.row(cand.ID).Subscription)

	// The period ends unpaid: billing suspends it; the sweep pauses the
	// row at once (no grace).
	ended := e.suspendAtPeriodEnd(cand, billingSub, "inv_due")
	_, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	row := e.row(cand.ID)
	require.Equal(t, domain.SubscriptionPastDue, row.Subscription)
	require.Equal(t, "starter", row.PlanID)
	require.Equal(t, billingSub, row.BillingSubscriptionID)
	require.Equal(t, []int{1, 3}, e.caps(sub), "free caps while paused")
	// SUSPENDED's past_due is a no-op on a paused row.
	e.deliver(e.lifecycleEvent(billing.LifecyclePastDue, billingSub, cand, "SUSPENDED", "inv_due",
		map[string]any{"currentPeriodEnd": ended.Format(time.RFC3339), "suspendedAt": time.Now().UTC().Format(time.RFC3339),
			"lastRenewInvoiceID": "inv_due"}))
	require.Equal(t, domain.SubscriptionPastDue, e.row(cand.ID).Subscription)

	code, body, raw := e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "paused", body["status"])
	require.Equal(t, "subscription", body["kind"])
	require.Equal(t, false, body["renews"])
	require.Equal(t, "starter", body["plan"])
	require.Equal(t, ended.Format(time.RFC3339), body["paused_since"])
	require.Nil(t, body["next_charge_at"])

	// No second subscription while paused.
	code, _, raw = e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "plan_paused")

	// A PIN prompt for the renewal is still awaiting approval.
	e.bill.set(func(f *billingFake) {
		f.collectErr = connect.NewError(connect.CodeFailedPrecondition, "approve the request on your phone")
	})
	code, _, raw = e.call(http.MethodPost, "/billing/renew", sub, nil)
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "payment_in_progress")
	require.Contains(t, raw, "on your phone")

	// Renew: the outstanding renewal invoice's pay page, recorded in the
	// ledger like a checkout.
	e.bill.set(func(f *billingFake) { f.collectErr = nil })
	code, body, raw = e.call(http.MethodPost, "/billing/renew", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "redirect", body["status"])
	require.Equal(t, "https://pay.test/c/renew_inv_due", body["redirect_url"])
	require.Equal(t, "sess_r_inv_due", body["prompt_id"])
	var kind, ledgerSub, ledgerInv, ledgerCand string
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT kind, billing_subscription_id, billing_invoice_id, candidate_id
	    FROM candidate_checkouts WHERE prompt_id = 'sess_r_inv_due'`).Scan(&kind, &ledgerSub, &ledgerInv, &ledgerCand))
	require.Equal(t, []string{billing.KindSubscription, billingSub, "inv_due", cand.ID}, []string{kind, ledgerSub, ledgerInv, cand.ID})
	require.Equal(t, cand.ID, ledgerCand)

	// Paid ten days into the pause: billing reactivates for a month from
	// the payment; the plan is back at once.
	newEnd := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	e.bill.set(func(f *billingFake) {
		s := f.subs[billingSub]
		s.State, s.CurrentPeriodEnd, s.SuspendedAt, s.LastRenewInvoiceID = billing.BillingStateActive, newEnd, "", ""
		f.subs[billingSub] = s
	})
	e.deliver(e.lifecycleEvent(billing.LifecycleActivated, billingSub, cand, "ACTIVE", "inv_due",
		map[string]any{"currentPeriodEnd": newEnd.Format(time.RFC3339), "suspendedAt": ""}))
	e.deliver(e.lifecycleEvent(billing.LifecycleBilled, billingSub, cand, "ACTIVE", "inv_due",
		map[string]any{"currentPeriodEnd": newEnd.Format(time.RFC3339), "suspendedAt": ""}))
	row = e.row(cand.ID)
	require.Equal(t, domain.SubscriptionPaid, row.Subscription)
	require.True(t, newEnd.Equal(*row.CurrentPeriodEnd))
	require.Equal(t, []int{2, 5}, e.caps(sub))
	code, body, raw = e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "active", body["status"])
	require.Equal(t, true, body["renews"])
	require.Equal(t, newEnd.Format(time.RFC3339), body["next_charge_at"], "renews on the new period end")
	require.Nil(t, body["paused_since"])
	// The renewal checkout records the period its payment opened.
	var paidPeriodEnd time.Time
	require.NoError(t, e.db.QueryRowContext(e.ctx,
		`SELECT paid_period_end FROM candidate_checkouts WHERE prompt_id = 'sess_r_inv_due'`).Scan(&paidPeriodEnd))
	require.True(t, newEnd.Equal(paidPeriodEnd))

	// Nothing left to renew.
	code, _, raw = e.call(http.MethodPost, "/billing/renew", sub, nil)
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "not_paused")
}

// The reactivation events were lost: the reconciler's GetSubscription
// read restores the plan; a renewal already paid restores it from the
// renew call itself.
func TestSubscriptionPaused_RestoredWithoutTheEvents(t *testing.T) {
	e := newSubsEnv(t)
	cand, billingSub, _ := e.subscribe("prof_paused_sync")
	e.suspendAtPeriodEnd(cand, billingSub, "inv_sync")
	_, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPastDue, e.row(cand.ID).Subscription, "suspended in billing: stays paused")

	newEnd := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	e.bill.set(func(f *billingFake) {
		s := f.subs[billingSub]
		s.State, s.CurrentPeriodEnd, s.SuspendedAt = billing.BillingStateActive, newEnd, ""
		f.subs[billingSub] = s
	})
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	row := e.row(cand.ID)
	require.Equal(t, domain.SubscriptionPaid, row.Subscription)
	require.True(t, newEnd.Equal(*row.CurrentPeriodEnd))

	// Another subscriber's PIN prompt already succeeded: CollectPayment
	// answers already complete and billing has reactivated it.
	cand2, billingSub2, _ := e.subscribe("prof_paused_done")
	e.suspendAtPeriodEnd(cand2, billingSub2, "inv_done")
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPastDue, e.row(cand2.ID).Subscription)
	e.bill.set(func(f *billingFake) {
		f.collectDone = true
		s := f.subs[billingSub2]
		s.State, s.CurrentPeriodEnd, s.SuspendedAt = billing.BillingStateActive, newEnd, ""
		f.subs[billingSub2] = s
	})
	// The renew call reads billing first and sees it active already.
	code, body, raw := e.call(http.MethodPost, "/billing/renew", "prof_paused_done", nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "active", body["status"])
	require.Equal(t, newEnd.Format(time.RFC3339), body["access_until"])
	require.Equal(t, domain.SubscriptionPaid, e.row(cand2.ID).Subscription)
}

// CollectPayment reports the renewal paid while billing still shows it
// suspended: the payer is told it is being confirmed; then billing
// reactivates and the next read restores it.
func TestSubscriptionPaused_RenewAlreadyCompleteWhileBillingCatchesUp(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_paused_catchup"
	cand, billingSub, _ := e.subscribe(sub)
	e.suspendAtPeriodEnd(cand, billingSub, "inv_cu")
	_, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	e.bill.set(func(f *billingFake) { f.collectDone = true })
	code, body, raw := e.call(http.MethodPost, "/billing/renew", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "confirming", body["status"])
	require.Equal(t, domain.SubscriptionPastDue, e.row(cand.ID).Subscription)
}

func TestSubscriptionPaused_NothingToRenewAndEndings(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_paused_end"
	cand, billingSub, _ := e.subscribe(sub)
	ended := e.suspendAtPeriodEnd(cand, billingSub, "")
	_, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPastDue, e.row(cand.ID).Subscription)

	// Billing names no renewal invoice (and no renewal pay link was sent).
	code, _, raw := e.call(http.MethodPost, "/billing/renew", sub, nil)
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "no_outstanding_invoice")

	// Unpaid past billing's expiry: EXPIRED releases the paused plan.
	e.deliver(e.lifecycleEvent(billing.LifecycleCancelled, billingSub, cand, "EXPIRED", "",
		map[string]any{"currentPeriodEnd": ended.Format(time.RFC3339)}))
	e.requireReleased(cand.ID, sub)
	code, body, _ := e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, "none", body["status"])
	e.requireCheckoutOpens(sub)

	// Cancelling while paused ends the plan at once, and a new one can start.
	const sub2 = "prof_paused_cancel"
	cand2, billingSub2, _ := e.subscribe(sub2)
	e.suspendAtPeriodEnd(cand2, billingSub2, "inv_c2")
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	code, _, raw = e.call(http.MethodPost, "/billing/cancel", sub2, map[string]string{})
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, 1, e.cancelsOf(billingSub2))
	e.requireReleased(cand2.ID, sub2)
	e.requireCheckoutOpens(sub2)
}

// requireReleased checks a paused row that billing ended: free plan, no
// plan or billing link, free caps.
func (e *subsEnv) requireReleased(candidateID, profile string) {
	e.t.Helper()
	row := e.row(candidateID)
	require.Equal(e.t, domain.SubscriptionFree, row.Subscription)
	require.Empty(e.t, row.PlanID)
	require.Empty(e.t, row.BillingSubscriptionID)
	require.Nil(e.t, row.BillingPeriodEnd)
	require.Equal(e.t, []int{1, 3}, e.caps(profile))
}

// requireCheckoutOpens checks the seeker can start a new subscription.
func (e *subsEnv) requireCheckoutOpens(profile string) {
	e.t.Helper()
	code, body, raw := e.call(http.MethodPost, "/billing/checkout", profile, map[string]string{"plan_id": "starter"})
	require.Equal(e.t, http.StatusOK, code, raw)
	require.Equal(e.t, "redirect", body["status"])
}

// A paused subscriber whose subscription billing has lost or ended is not
// stuck: renew answers plan_ended (never 502), the row is released, and a
// new checkout opens; the reconciler releases such rows on its own.
func TestSubscriptionPaused_EndedOrLostInBillingIsReleased(t *testing.T) {
	e := newSubsEnv(t)

	// Renew finds billing has no such subscription.
	const lost = "prof_paused_lost"
	cand, billingSub, _ := e.subscribe(lost)
	e.suspendAtPeriodEnd(cand, billingSub, "inv_lost")
	_, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPastDue, e.row(cand.ID).Subscription)
	e.bill.set(func(f *billingFake) { delete(f.subs, billingSub) })
	code, _, raw := e.call(http.MethodPost, "/billing/renew", lost, nil)
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "plan_ended")
	e.requireReleased(cand.ID, lost)
	e.requireCheckoutOpens(lost)

	// The reconciler finds billing has no such subscription.
	const synced = "prof_paused_lost_sync"
	cand2, billingSub2, _ := e.subscribe(synced)
	e.suspendAtPeriodEnd(cand2, billingSub2, "inv_lost2")
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPastDue, e.row(cand2.ID).Subscription)
	e.bill.set(func(f *billingFake) { delete(f.subs, billingSub2) })
	// One NotFound is recorded, never acted on.
	res, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Zero(t, res.Errors, "a lost subscription is handled, not an error")
	row := e.row(cand2.ID)
	require.Equal(t, domain.SubscriptionPastDue, row.Subscription, "not released on a single NotFound")
	require.NotNil(t, row.BillingNotFoundSince)
	first := *row.BillingNotFoundSince
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.True(t, first.Equal(*e.row(cand2.ID).BillingNotFoundSince), "the first NotFound is kept")
	require.Equal(t, domain.SubscriptionPastDue, e.row(cand2.ID).Subscription)
	// Persisting past the grace: released.
	e.exec(`UPDATE candidate_profiles SET billing_not_found_since = now() - interval '25 hours' WHERE id = $1`, cand2.ID)
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	e.requireReleased(cand2.ID, synced)
	require.Nil(t, e.row(cand2.ID).BillingNotFoundSince)
	e.requireCheckoutOpens(synced)

	// The reconciler reads CANCELLED and EXPIRED (their events were lost).
	for _, state := range []string{billing.BillingStateCancelled, billing.BillingStateExpired} {
		profile := "prof_paused_" + state
		c, s, _ := e.subscribe(profile)
		ended := e.suspendAtPeriodEnd(c, s, "inv_"+state)
		_, err = e.rec.Run(e.ctx)
		require.NoError(t, err)
		require.Equal(t, domain.SubscriptionPastDue, e.row(c.ID).Subscription)
		e.bill.set(func(f *billingFake) {
			b := f.subs[s]
			b.State, b.CurrentPeriodEnd, b.SuspendedAt = state, ended, ""
			f.subs[s] = b
		})
		_, err = e.rec.Run(e.ctx)
		require.NoError(t, err)
		e.requireReleased(c.ID, profile)
		e.requireCheckoutOpens(profile)
	}

	// Renew reads EXPIRED: plan_ended, released.
	const expired = "prof_paused_renew_expired"
	c3, s3, _ := e.subscribe(expired)
	ended3 := e.suspendAtPeriodEnd(c3, s3, "inv_exp3")
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	e.bill.set(func(f *billingFake) {
		b := f.subs[s3]
		b.State, b.CurrentPeriodEnd = billing.BillingStateExpired, ended3
		f.subs[s3] = b
	})
	code, _, raw = e.call(http.MethodPost, "/billing/renew", expired, nil)
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "plan_ended")
	e.requireReleased(c3.ID, expired)
	e.requireCheckoutOpens(expired)
}

// An old renewal pay link's invoice that billing voided is not a payment
// "in progress": renew says there is nothing payable.
func TestSubscriptionPaused_VoidedPayLinkIsNotInProgress(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_paused_void"
	cand, billingSub, _ := e.subscribe(sub)
	// Older billing: no lastRenewInvoiceID, ACTIVE with the period over; the
	// pay link from the payment_failed reminder is the only invoice known.
	ended := time.Now().UTC().Add(-time.Minute).Truncate(time.Second)
	e.exec(`UPDATE candidate_profiles SET current_period_end = $2, billing_period_end = $2 WHERE id = $1`, cand.ID, ended)
	e.bill.set(func(f *billingFake) {
		b := f.subs[billingSub]
		b.CurrentPeriodEnd = ended
		f.subs[billingSub] = b
	})
	e.deliver(e.lifecycleEvent(billing.LifecyclePaymentFailed, billingSub, cand, "ACTIVE", "inv_voided",
		map[string]any{"lastRenewError": billing.ReasonNoSavedInstrument}))
	_, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionPastDue, e.row(cand.ID).Subscription)

	e.bill.set(func(f *billingFake) {
		f.collectErr = connect.NewError(connect.CodeFailedPrecondition, "invoice is not open")
	})
	code, _, raw := e.call(http.MethodPost, "/billing/renew", sub, nil)
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "no_outstanding_invoice")
	require.NotContains(t, raw, "payment_in_progress")
	require.Equal(t, domain.SubscriptionPastDue, e.row(cand.ID).Subscription, "still paused: billing still holds it")
}

// A NotFound that clears (billing answered again) resets the clock.
func TestSubscriptionPaused_NotFoundThatClearsIsForgotten(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_paused_blip"
	cand, billingSub, _ := e.subscribe(sub)
	e.suspendAtPeriodEnd(cand, billingSub, "inv_blip")
	_, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	var kept billing.BillingSubscription
	e.bill.set(func(f *billingFake) {
		kept = f.subs[billingSub]
		delete(f.subs, billingSub)
	})
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.NotNil(t, e.row(cand.ID).BillingNotFoundSince)
	e.bill.set(func(f *billingFake) { f.subs[billingSub] = kept })
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	row := e.row(cand.ID)
	require.Nil(t, row.BillingNotFoundSince, "a successful read clears it")
	require.Equal(t, domain.SubscriptionPastDue, row.Subscription)
}

// When billing answers NotFound for most of a batch the reads are wrong,
// not the subscriptions gone: nothing is released and the run reports it.
func TestSubscriptionPaused_MostlyNotFoundReleasesNothing(t *testing.T) {
	e := newSubsEnv(t)
	var ids []string
	for i := range 5 {
		profile := "prof_paused_breaker_" + string(rune('a'+i))
		c, s, _ := e.subscribe(profile)
		e.suspendAtPeriodEnd(c, s, "inv_breaker")
		ids = append(ids, c.ID)
	}
	_, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	e.bill.set(func(f *billingFake) { f.subs = map[string]billing.BillingSubscription{} })
	e.exec(`UPDATE candidate_profiles SET billing_not_found_since = now() - interval '25 hours' WHERE billing_subscription_id <> ''`)
	res, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Positive(t, res.Errors, "the run reports the suspect batch")
	for _, id := range ids {
		require.Equal(t, domain.SubscriptionPastDue, e.row(id).Subscription, "nothing released")
	}
}

// Cancelling a paused plan billing no longer has ends it locally (200).
func TestSubscriptionPaused_CancelWhenBillingLostIt(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_paused_cancel_lost"
	cand, billingSub, _ := e.subscribe(sub)
	e.suspendAtPeriodEnd(cand, billingSub, "inv_cl")
	_, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	e.bill.set(func(f *billingFake) {
		f.cancelErr = fmt.Errorf("billing: cancel subscription %s: %w", billingSub, billing.ErrSubscriptionNotFound)
	})
	code, _, raw := e.call(http.MethodPost, "/billing/cancel", sub, map[string]string{})
	require.Equal(t, http.StatusOK, code, raw)
	e.requireReleased(cand.ID, sub)

	// A paid plan's cancel that billing cannot find is still an error.
	const paidSub = "prof_paid_cancel_lost"
	e.bill.set(func(f *billingFake) { f.cancelErr = nil })
	_, _, _ = e.subscribe(paidSub)
	e.bill.set(func(f *billingFake) { f.cancelErr = fmt.Errorf("x: %w", billing.ErrSubscriptionNotFound) })
	code, _, raw = e.call(http.MethodPost, "/billing/cancel", paidSub, map[string]string{})
	require.Equal(t, http.StatusBadGateway, code, raw)
}
