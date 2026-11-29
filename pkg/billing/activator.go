package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"
)

// SubscriptionActivator flips a candidate's subscription to paid. Satisfied
// in production by an adapter over repository.CandidateRepository's
// ActivateSubscription. The bool reports whether the candidate row actually
// changed, so the activator can log idempotent re-fires distinctly.
type SubscriptionActivator interface {
	ActivateSubscription(ctx context.Context, candidateID, subscriptionID, planID string) (changed bool, err error)
	// HoldsSubscription reports whether the candidate is already paid on
	// exactly this subscription id (an earlier activation took effect).
	HoldsSubscription(ctx context.Context, candidateID, subscriptionID string) (bool, error)
}

// CheckoutStore is the persistence surface the activator + reconciler need.
// *Store satisfies it.
type CheckoutStore interface {
	GetByPromptID(ctx context.Context, promptID string) (Checkout, error)
	ResolveStatus(ctx context.Context, promptID string, status Status, subscriptionID, errMsg string) (Checkout, bool, error)
	ClaimActivation(ctx context.Context, promptID string) (ActivationClaim, bool, error)
	ReleaseActivation(ctx context.Context, promptID string, claim ActivationClaim, cause error) error
	MarkActivated(ctx context.Context, promptID, outcome string) error
	HasNewerActivatedSubscription(ctx context.Context, c Checkout) (bool, error)
	ListPending(ctx context.Context, limit int) ([]Checkout, error)
	ListPaidUnactivated(ctx context.Context, limit int) ([]Checkout, error)
	ListRecentlyFailed(ctx context.Context, since time.Time, limit int) ([]Checkout, error)
	TouchChecked(ctx context.Context, promptID string) error
	CountStuckActivations(ctx context.Context) (int64, error)
	CountSupersededSince(ctx context.Context, t time.Time) (int64, error)
}

// OneTimeFulfiller runs post-payment work for non-subscription products
// (e.g. ATS report email). Must be idempotent for a given promptID.
type OneTimeFulfiller interface {
	FulfillOneTime(ctx context.Context, candidateID, productID, promptID string) error
}

// Activator resolves a checkout into a candidate subscription. It is the
// single idempotent path that both the webhook and the reconciler call:
//
//  1. move the checkout row to paid|failed (forward-only; see CanTransition)
//  2. claim the activation (ClaimActivation) so concurrent webhook,
//     status-poll and reconciler calls run the side effects at most once
//  3. on paid subscription plan, flip candidate_profiles.subscription free→paid
//     — unless a newer subscription checkout is already active (an older
//     payment must not downgrade it) or, on a retry, the candidate already
//     holds this subscription
//  4. on paid one-time product, call OneTimeFulfiller (no subscription flip)
//  5. record activated_at; on failure release the claim with backoff
//
// A notification for an already-resolved checkout is ignored, so replayed or
// late webhooks cannot re-grant access. The one exception is a paid checkout
// with no activated_at: its earlier activation failed, so it is retried.
type Activator struct {
	store    CheckoutStore
	subs     SubscriptionActivator
	oneTime  OneTimeFulfiller
	receipts ReceiptSender
}

// Receipt is the confirmation emailed for a paid checkout.
type Receipt struct {
	PromptID    string
	CandidateID string
	PlanID      string
	// AmountCents / Currency are what was charged (ledger units: hundredths
	// of the currency unit).
	AmountCents int64
	Currency    string
	PaidAt      time.Time
}

// ReceiptSender emails a receipt. It must be idempotent per PromptID: the
// activator sends again when an activation is retried after a crash.
type ReceiptSender interface {
	SendReceipt(ctx context.Context, r Receipt) error
}

// WithReceiptSender registers the receipt email of paid checkouts.
func (a *Activator) WithReceiptSender(r ReceiptSender) *Activator {
	if a != nil {
		a.receipts = r
	}
	return a
}

// NewActivator builds an Activator.
func NewActivator(store CheckoutStore, subs SubscriptionActivator) *Activator {
	return &Activator{store: store, subs: subs}
}

// WithOneTimeFulfiller registers fulfillment for one-time products (ats_report).
func (a *Activator) WithOneTimeFulfiller(f OneTimeFulfiller) *Activator {
	if a != nil {
		a.oneTime = f
	}
	return a
}

// Activate applies a resolved payment status to the checkout identified by
// promptID. subscriptionID may be empty (falls back to the stored value).
// Only StatusPaid triggers the candidate flip; StatusFailed just records
// the terminal state. Non-terminal statuses are a no-op.
func (a *Activator) Activate(ctx context.Context, promptID string, status Status, subscriptionID, errMsg string) error {
	log := util.Log(ctx).WithField("prompt_id", promptID)

	switch status {
	case StatusPaid, StatusFailed:
		// terminal — proceed
	default:
		return nil // pending/redirect carry no activation
	}

	row, changed, err := a.store.ResolveStatus(ctx, promptID, status, subscriptionID, errMsg)
	if errors.Is(err, ErrNotFound) {
		// A webhook for a checkout we never recorded (or a different
		// service's prompt). Not our row — ignore rather than error so a
		// shared webhook endpoint stays tolerant.
		log.Warn("billing: activate: no checkout row for prompt; ignoring")
		return nil
	}
	if err != nil {
		return fmt.Errorf("billing: activate update status: %w", err)
	}

	retry := !changed && row.Status == StatusPaid && status == StatusPaid && row.ActivatedAt == nil
	if !changed && !retry {
		log.WithField("current_status", string(row.Status)).
			WithField("notified_status", string(status)).
			Info("billing: checkout already resolved; ignoring duplicate or out-of-order notification")
		return nil
	}

	if status != StatusPaid {
		log.WithField("status", string(status)).Info("billing: checkout resolved non-paid")
		return nil
	}

	// Once claimed, finish regardless of the caller: the status poll passes
	// its HTTP request context, and a browser that disconnects after the
	// report email was sent must not leave the claim unrecorded (the next
	// retry would send it again).
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), activationTimeout)
	defer cancel()

	claim, claimed, err := a.store.ClaimActivation(actx, promptID)
	if err != nil {
		return fmt.Errorf("billing: activate: %w", err)
	}
	if !claimed {
		log.Info("billing: activation done, in progress elsewhere, backing off or exhausted; skipping")
		return nil
	}
	outcome, err := a.grant(actx, row, retry)
	if err != nil {
		if relErr := a.store.ReleaseActivation(actx, promptID, claim, err); relErr != nil {
			log.WithError(relErr).Error("billing: release activation claim failed")
		}
		return err
	}
	a.sendReceipt(actx, row)
	if err := a.store.MarkActivated(actx, promptID, outcome); err != nil {
		return fmt.Errorf("billing: activate: %w", err)
	}
	return nil
}

// sendReceipt emails the receipt of a granted checkout. Best effort: a
// failure is logged and never undoes the grant. It runs before the
// activation is recorded, so a crash in between sends it again on retry,
// which the sender deduplicates per prompt id.
func (a *Activator) sendReceipt(ctx context.Context, row Checkout) {
	if a.receipts == nil {
		return
	}
	paidAt := time.Now().UTC()
	if row.PaidAt != nil {
		paidAt = row.PaidAt.UTC()
	}
	err := a.receipts.SendReceipt(ctx, Receipt{
		PromptID: row.PromptID, CandidateID: row.CandidateID, PlanID: row.PlanID,
		AmountCents: row.AmountCents, Currency: row.Currency, PaidAt: paidAt,
	})
	if err != nil {
		util.Log(ctx).WithError(err).WithField("prompt_id", row.PromptID).
			Warn("billing: receipt email not sent")
	}
}

// activationTimeout bounds one activation (one-time fulfilment scores a CV
// and sends an email). Kept well under ActivationLease so a claim is never
// taken over while its holder is still within its own deadline.
const activationTimeout = 2 * time.Minute

// grant runs the entitlement side effects for a claimed, paid checkout and
// returns the outcome to record.
//
// One-time products are at-least-once: if the process dies after the
// fulfilment but before MarkActivated, the claim expires and the reconciler
// fulfils again (a second report email). Passes are protected by
// HoldsSubscription on retry and by ActivateSubscription's per-checkout
// idempotency.
func (a *Activator) grant(ctx context.Context, row Checkout, retry bool) (string, error) {
	log := util.Log(ctx).WithField("prompt_id", row.PromptID).WithField("candidate_id", row.CandidateID)

	// One-time products (ATS report) never flip subscription.
	if IsOneTimeProduct(PlanID(row.PlanID)) {
		log.WithField("product_id", row.PlanID).Info("billing: one-time product paid")
		if a.oneTime != nil {
			if ferr := a.oneTime.FulfillOneTime(ctx, row.CandidateID, row.PlanID, row.PromptID); ferr != nil {
				log.WithError(ferr).Error("billing: one-time fulfill failed")
				return "", fmt.Errorf("billing: one-time fulfill: %w", ferr)
			}
		}
		return OutcomeApplied, nil
	}

	// One checkout buys one month. The checkout's own prompt id is the
	// idempotency key of the grant (stored as subscription_id): provider
	// ids may be absent, differ between the webhook and the status poll,
	// or repeat across purchases.
	subID := row.PromptID
	plan := row.PlanID

	newer, err := a.store.HasNewerActivatedSubscription(ctx, row)
	if err != nil {
		return "", fmt.Errorf("billing: activate: %w", err)
	}
	if newer {
		// A later purchase is already live. This payment still buys a
		// month — passes stack — but must not switch the plan back to the
		// older choice.
		log.WithField("plan_id", row.PlanID).
			Warn("billing: paid checkout activated after a later purchase; adding its month, keeping the current plan")
		plan = ""
	}

	if retry {
		// Rows granted by earlier releases were keyed by the provider's
		// subscription id instead of the prompt id; check both.
		for _, key := range []string{subID, row.SubscriptionID} {
			if key == "" {
				continue
			}
			holds, hErr := a.subs.HoldsSubscription(ctx, row.CandidateID, key)
			if hErr != nil {
				return "", fmt.Errorf("billing: activate: %w", hErr)
			}
			if holds {
				// The earlier activation took effect but activated_at was
				// not recorded. Re-running it would add a second month.
				log.WithField("subscription_id", key).Info("billing: pass already granted; recording activation only")
				return OutcomeAlreadyHeld, nil
			}
		}
	}

	subChanged, err := a.subs.ActivateSubscription(ctx, row.CandidateID, subID, plan)
	if err != nil {
		return "", fmt.Errorf("billing: activate subscription: %w", err)
	}
	log.WithField("plan_id", row.PlanID).
		WithField("changed", subChanged).
		WithField("retry", retry).
		Info("billing: subscription activated")
	return OutcomeApplied, nil
}
