package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
)

// Renewal outcomes (RenewResult.Status).
const (
	// RenewRedirect: pay the outstanding renewal on RenewResult.PageURL.
	RenewRedirect = "redirect"
	// RenewActive: the renewal is paid; the plan is active again.
	RenewActive = "active"
	// RenewConfirming: billing reports the renewal paid but has not
	// reactivated the subscription yet; it does within moments.
	RenewConfirming = "confirming"
)

var (
	// ErrNotPaused means the candidate has no paused billing subscription
	// to renew.
	ErrNotPaused = errors.New("billing: no paused subscription to renew")
	// ErrNoOutstandingRenewal means billing names no renewal invoice to pay
	// yet (it issues one at the period end).
	ErrNoOutstandingRenewal = errors.New("billing: no outstanding renewal invoice")
	// ErrRenewalInFlight means a payment of the renewal is already in
	// progress (a mobile money PIN prompt awaiting approval).
	ErrRenewalInFlight = errors.New("billing: renewal payment already in progress")
	// ErrPlanEnded means billing cancelled, expired or no longer has the
	// subscription: it can no longer be renewed, only a new plan bought.
	ErrPlanEnded = errors.New("billing: subscription has ended")
)

// RenewTarget is the paused subscriber asking to renew.
type RenewTarget struct {
	CandidateID           string
	PlanID                string
	BillingSubscriptionID string
}

// RenewResult is what Renew did.
type RenewResult struct {
	Status string
	// PageURL / SessionRef: the hosted page of the renewal invoice (and the
	// ledger key of its checkout row), for RenewRedirect.
	PageURL    string
	SessionRef string
	// PeriodEnd is the new period end, for RenewActive.
	PeriodEnd time.Time
}

// PendingRenewals finds the renewal invoice of the latest open renewal pay
// link of a subscription (the fallback when billing names no outstanding
// invoice). *Store implements it.
type PendingRenewals interface {
	LatestPendingRenewalInvoice(ctx context.Context, subscriptionID string) (string, error)
}

// Renewer lets a paused subscriber pay the outstanding renewal of their
// billing subscription from the dashboard. Billing reactivates the
// subscription the moment it is paid, for a full month from the payment,
// and its billed event (or the checkout status poll, or the reconciler)
// restores the plan.
type Renewer struct {
	Reader     SubscriptionReader
	Collection CollectionClient
	Mirror     SubscriptionMirror
	// Plans prices the renewal in the subscription's own currency (nil:
	// the seeker plan's USD price).
	Plans PlanBindings
	// Ledger records the renewal pay page as a subscription checkout, so
	// the status poll / reconciler confirm it and the refund watch covers
	// it.
	Ledger RenewalLedger
	// Pending, when set, is the fallback for the renewal invoice when
	// billing's subscription names none (older billing).
	Pending PendingRenewals
	// ReturnURL is where the pay page returns the payer.
	ReturnURL string
	// PublicBaseURL is the checkout origin and optional path prefix the payer
	// should be sent to (empty uses checkout's deployment default).
	PublicBaseURL string
	Now           func() time.Time
}

func (r *Renewer) now() time.Time {
	if r.Now != nil {
		return r.Now().UTC()
	}
	return time.Now().UTC()
}

// Renew opens the payment of t's outstanding renewal invoice. A
// subscription billing already reactivated (an event the mirror missed)
// is restored at once instead. ErrPlanEnded when billing cancelled,
// expired or no longer has it (the paused row is released, so the seeker
// can subscribe again), ErrNoOutstandingRenewal when there is no payable
// invoice, ErrRenewalInFlight while a payment of it is in progress.
func (r *Renewer) Renew(ctx context.Context, t RenewTarget) (RenewResult, error) {
	if r == nil || r.Reader == nil || r.Collection == nil || r.Mirror == nil {
		return RenewResult{}, ErrGatewayUnavailable
	}
	subID := strings.TrimSpace(t.BillingSubscriptionID)
	if subID == "" {
		return RenewResult{}, ErrNotPaused
	}
	log := util.Log(ctx).WithField("candidate_id", t.CandidateID).WithField("subscription_id", subID)
	sub, err := r.Reader.GetSubscription(ctx, subID)
	if errors.Is(err, ErrSubscriptionNotFound) {
		return r.gone(ctx, t)
	}
	if err != nil {
		return RenewResult{}, fmt.Errorf("billing: renew: read subscription: %w", err)
	}
	if res, done, err := r.settled(ctx, t, sub, ""); done || err != nil {
		return res, err
	}
	invoice := strings.TrimSpace(sub.LastRenewInvoiceID)
	fromLedger := invoice == ""
	if invoice == "" && r.Pending != nil {
		if invoice, err = r.Pending.LatestPendingRenewalInvoice(ctx, subID); err != nil {
			return RenewResult{}, fmt.Errorf("billing: renew: find renewal invoice: %w", err)
		}
	}
	if invoice == "" {
		return RenewResult{}, ErrNoOutstandingRenewal
	}
	plan := strings.TrimSpace(t.PlanID)
	if r.Plans != nil && sub.PlanID != "" {
		if code, codeErr := r.Plans.PlanCodeFor(ctx, sub.PlanID); codeErr == nil && code != "" {
			plan = code
		}
	}
	amount, currency, err := renewalPrice(ctx, r.Plans, sub.PlanID, plan, "")
	if err != nil {
		return RenewResult{}, err
	}
	pay, err := r.Collection.CollectPayment(ctx, CollectPaymentRequest{
		InvoiceID:     invoice,
		ReturnURL:     r.ReturnURL,
		Methods:       MethodsFor(currency),
		PublicBaseURL: r.PublicBaseURL,
	})
	if code := connect.CodeOf(err); code == connect.CodeFailedPrecondition || code == connect.CodeNotFound {
		return r.notCollectable(ctx, t, invoice, fromLedger, err)
	}
	if err != nil {
		return RenewResult{}, fmt.Errorf("billing: renew: collect payment of %s: %w", invoice, err)
	}
	if pay.AlreadyComplete || pay.PageURL == "" {
		again, getErr := r.Reader.GetSubscription(ctx, subID)
		if getErr != nil {
			log.WithError(getErr).Warn("billing: renew: read subscription after a completed renewal failed")
			return RenewResult{Status: RenewConfirming}, nil
		}
		if res, done, sErr := r.settled(ctx, t, again, invoice); done || sErr != nil {
			return res, sErr
		}
		return RenewResult{Status: RenewConfirming}, nil
	}
	if r.Ledger != nil && pay.SessionRef != "" {
		if err := r.Ledger.Create(ctx, Checkout{
			PromptID:              pay.SessionRef,
			CandidateID:           t.CandidateID,
			PlanID:                plan,
			Route:                 string(RouteCheckout),
			Status:                StatusPending,
			AmountCents:           amount,
			Currency:              currency,
			RedirectURL:           pay.PageURL,
			Kind:                  KindSubscription,
			BillingSubscriptionID: subID,
			BillingInvoiceID:      invoice,
		}); err != nil {
			return RenewResult{}, fmt.Errorf("billing: renew: record renewal checkout: %w", err)
		}
	}
	log.WithField("invoice_id", invoice).Info("billing: renew: renewal pay page opened")
	return RenewResult{Status: RenewRedirect, PageURL: pay.PageURL, SessionRef: pay.SessionRef}, nil
}

// notCollectable explains a CollectPayment refusal (FailedPrecondition or
// NotFound) from billing's state, read again: the subscription gone,
// cancelled or expired is ErrPlanEnded (the row is released); paid and
// reactivated meanwhile is restored. Still suspended, the invoice is the
// outstanding one when billing names it (a PIN prompt in flight,
// ErrRenewalInFlight) unless billing says it is void; one billing no
// longer names is not payable (ErrNoOutstandingRenewal). An invoice taken
// from an old pay link (billing names none) is in flight only when
// billing's answer says so, else not payable.
func (r *Renewer) notCollectable(ctx context.Context, t RenewTarget, invoice string, fromLedger bool, cause error) (RenewResult, error) {
	log := util.Log(ctx).WithField("candidate_id", t.CandidateID).
		WithField("subscription_id", t.BillingSubscriptionID).WithField("invoice_id", invoice)
	again, getErr := r.Reader.GetSubscription(ctx, t.BillingSubscriptionID)
	switch {
	case errors.Is(getErr, ErrSubscriptionNotFound):
		return r.gone(ctx, t)
	case getErr != nil:
		log.WithError(getErr).Warn("billing: renew: re-read after a refused collection failed")
	default:
		if res, done, sErr := r.settled(ctx, t, again, invoice); done || sErr != nil {
			return res, sErr
		}
		if current := strings.TrimSpace(again.LastRenewInvoiceID); current != "" && current != invoice {
			log.WithError(cause).Info("billing: renew: billing moved on to another renewal invoice")
			return RenewResult{}, fmt.Errorf("%w: %w", ErrNoOutstandingRenewal, cause)
		}
	}
	switch {
	case connect.CodeOf(cause) == connect.CodeNotFound || messageHas(cause, voidWords):
		return RenewResult{}, fmt.Errorf("%w: %w", ErrNoOutstandingRenewal, cause)
	case fromLedger && !messageHas(cause, inFlightWords):
		// An old pay link's invoice, billing's state silent and its answer
		// not about a payment in progress: not payable any more.
		log.WithError(cause).Info("billing: renew: the pay link's invoice is no longer payable")
		return RenewResult{}, fmt.Errorf("%w: %w", ErrNoOutstandingRenewal, cause)
	}
	log.WithError(cause).Info("billing: renew: renewal payment already in progress")
	return RenewResult{}, fmt.Errorf("%w: %w", ErrRenewalInFlight, cause)
}

// Words in billing's refusal message, the last resort when its state does
// not tell an unpayable invoice from a payment in progress.
var (
	voidWords     = []string{"void", "not payable", "cannot be paid", "uncollectible"}
	inFlightWords = []string{"phone", "in progress", "in flight", "pending", "approve", "few minutes"}
)

// messageHas reports whether billing's refusal message mentions any of words.
func messageHas(err error, words []string) bool {
	msg := strings.ToLower(err.Error())
	if ce := new(connect.Error); errors.As(err, &ce) {
		msg = strings.ToLower(ce.Message())
	}
	for _, w := range words {
		if strings.Contains(msg, w) {
			return true
		}
	}
	return false
}

// gone releases the paused row of a subscription billing no longer has.
func (r *Renewer) gone(ctx context.Context, t RenewTarget) (RenewResult, error) {
	if _, err := r.Mirror.ApplySubscriptionChange(ctx, SubscriptionChange{
		Kind: ChangeGone, CandidateKey: t.CandidateID, SubscriptionID: t.BillingSubscriptionID,
	}); err != nil {
		return RenewResult{}, fmt.Errorf("billing: renew: release a subscription billing no longer has: %w", err)
	}
	return RenewResult{}, ErrPlanEnded
}

// settled mirrors a subscription billing no longer holds suspended: ACTIVE
// with a period still to come is paid (done, RenewActive); CANCELLED or
// EXPIRED is ended (ErrPlanEnded). Anything else is not settled.
func (r *Renewer) settled(ctx context.Context, t RenewTarget, sub BillingSubscription, paidInvoice string) (RenewResult, bool, error) {
	ch := SubscriptionChange{
		CandidateKey:      t.CandidateID,
		SubscriptionID:    t.BillingSubscriptionID,
		PeriodEnd:         sub.CurrentPeriodEnd,
		CancelAtPeriodEnd: sub.CancelAtPeriodEnd,
		PaidInvoiceID:     paidInvoice,
	}
	switch {
	case sub.Suspended():
		return RenewResult{}, false, nil
	case subscriptionState(sub.State) == BillingStateActive && sub.CurrentPeriodEnd.After(r.now()):
		ch.Kind = ChangePaid
		if r.Plans != nil && sub.PlanID != "" {
			ch.PlanCode, _ = r.Plans.PlanCodeFor(ctx, sub.PlanID)
		}
		if _, err := r.Mirror.ApplySubscriptionChange(ctx, ch); err != nil {
			return RenewResult{}, true, fmt.Errorf("billing: renew: restore paid subscription: %w", err)
		}
		return RenewResult{Status: RenewActive, PeriodEnd: sub.CurrentPeriodEnd}, true, nil
	case subscriptionState(sub.State) == BillingStateCancelled || subscriptionState(sub.State) == BillingStateExpired:
		ch.Kind, ch.Ended = ChangeCancelled, true
		if _, err := r.Mirror.ApplySubscriptionChange(ctx, ch); err != nil {
			return RenewResult{}, true, fmt.Errorf("billing: renew: end subscription: %w", err)
		}
		return RenewResult{}, true, ErrPlanEnded
	default:
		return RenewResult{}, false, nil
	}
}
