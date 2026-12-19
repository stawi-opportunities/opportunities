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
	CountDuplicateSubscriptionsUnrefunded(ctx context.Context) (int64, error)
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
	store   CheckoutStore
	subs    SubscriptionActivator
	oneTime OneTimeFulfiller

	// Billing subscription checkouts (KindSubscription): confirm the
	// payment with billing, read the period it bought, mirror it.
	collection CollectionClient
	billingSub SubscriptionReader
	mirror     SubscriptionMirror
}

// WithSubscriptions enables activation of billing subscription checkouts.
func (a *Activator) WithSubscriptions(collection CollectionClient, reader SubscriptionReader, mirror SubscriptionMirror) *Activator {
	if a != nil {
		a.collection, a.billingSub, a.mirror = collection, reader, mirror
	}
	return a
}

// WithInvoices enables activation of one-time purchases invoiced in
// billing (KindInvoice): the payment is confirmed with billing, which
// settles the invoice and issues its receipt, before the purchase is
// fulfilled. WithSubscriptions sets the same client.
func (a *Activator) WithInvoices(collection CollectionClient) *Activator {
	if a != nil {
		a.collection = collection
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
	// A notification may name billing's session of an invoiced purchase;
	// the claim and its record are keyed by the purchase.
	if row.PromptID != "" {
		promptID = row.PromptID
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
	if err := a.store.MarkActivated(actx, promptID, outcome); err != nil {
		return fmt.Errorf("billing: activate: %w", err)
	}
	return nil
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

	if row.IsSubscription() {
		return a.grantSubscription(ctx, row)
	}
	if row.IsInvoice() {
		refundDue, err := a.confirmInvoice(ctx, row)
		if err != nil {
			return "", err
		}
		if refundDue {
			return OutcomeRefundDue, nil
		}
	}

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

// ErrPaymentNotSettled means billing has not settled the checkout's
// invoice yet; activation is retried with backoff.
var ErrPaymentNotSettled = errors.New("billing: payment not settled yet")

// confirmInvoice confirms a one-time purchase's payment with billing:
// ConfirmPayment settles the invoice from billing's checkout session and
// issues the receipt billing delivers to the customer. Idempotent. It
// reports true when the invoice was voided before the payment landed (a
// month replaced by another checkout, then paid on its old page): billing
// receipts the money and holds it for a refund, and nothing is granted.
func (a *Activator) confirmInvoice(ctx context.Context, row Checkout) (bool, error) {
	if a.collection == nil {
		return false, fmt.Errorf("%w: billing invoices not wired", ErrGatewayUnavailable)
	}
	res, err := a.collection.ConfirmPayment(ctx, row.SessionRef())
	if err != nil {
		return false, err
	}
	if !res.Paid && res.InvoiceVoided() {
		util.Log(ctx).WithField("prompt_id", row.PromptID).WithField("candidate_id", row.CandidateID).
			WithField("invoice_id", firstNonEmpty(res.InvoiceID, row.BillingInvoiceID)).
			WithField("amount_minor", row.AmountCents).WithField("currency", row.Currency).
			Error("billing: a closed checkout was paid; nothing granted, refund due " +
				"(candidate_checkouts.activation_outcome='refund_due')")
		return true, nil
	}
	if !res.Paid {
		return false, fmt.Errorf("%w (invoice %s %s)", ErrPaymentNotSettled, firstNonEmpty(res.InvoiceID, row.BillingInvoiceID), res.InvoiceState)
	}
	return false, nil
}

// grantSubscription confirms a completed subscription checkout with
// billing (ConfirmPayment settles the signup invoice and activates the
// subscription) and mirrors the paid period onto the candidate. Billing is
// the source of truth: the period end is billing's currentPeriodEnd.
// Idempotent: ConfirmPayment and the mirror are both safe to repeat.
func (a *Activator) grantSubscription(ctx context.Context, row Checkout) (string, error) {
	if a.collection == nil || a.mirror == nil {
		return "", fmt.Errorf("%w: billing subscriptions not wired", ErrGatewayUnavailable)
	}
	log := util.Log(ctx).WithField("prompt_id", row.PromptID).WithField("candidate_id", row.CandidateID)
	res, err := a.collection.ConfirmPayment(ctx, row.PromptID)
	if err != nil {
		return "", err
	}
	if !res.Paid && res.InvoiceVoided() {
		// Paid after the checkout was closed (the payer switched plan or
		// currency, then approved the old request): billing receipts it and
		// holds it for a refund. Final: no retry can grant it, and the payer
		// may buy again.
		log.WithField("subscription_id", firstNonEmpty(res.SubscriptionID, row.BillingSubscriptionID)).
			WithField("invoice_id", firstNonEmpty(res.InvoiceID, row.BillingInvoiceID)).
			WithField("amount_minor", row.AmountCents).WithField("currency", row.Currency).
			Error("billing: a closed subscription checkout was paid; nothing granted, refund due " +
				"(candidate_checkouts.activation_outcome='refund_due')")
		return OutcomeRefundDue, nil
	}
	if !res.Paid {
		return "", fmt.Errorf("%w (invoice %s %s)", ErrPaymentNotSettled, res.InvoiceID, res.InvoiceState)
	}
	subID := firstNonEmpty(res.SubscriptionID, row.BillingSubscriptionID)
	if subID == "" {
		return "", errors.New("billing: confirmed subscription payment names no subscription")
	}
	ch := SubscriptionChange{
		Kind:           ChangePaid,
		CandidateKey:   row.CandidateID,
		SubscriptionID: subID,
		PlanCode:       row.PlanID,
	}
	if a.billingSub != nil {
		sub, getErr := a.billingSub.GetSubscription(ctx, subID)
		if getErr != nil {
			log.WithError(getErr).Warn("billing: read subscription after confirm failed; using one month from now")
		} else {
			ch.PeriodEnd, ch.CancelAtPeriodEnd = sub.CurrentPeriodEnd, sub.CancelAtPeriodEnd
		}
	}
	if ch.PeriodEnd.IsZero() {
		// Billing pins the first period at confirm time to now + 1 month.
		ch.PeriodEnd = time.Now().UTC().AddDate(0, 1, 0)
	}
	if !ch.PeriodEnd.After(time.Now()) {
		// A renewal settled but billing advances the period on its next
		// renewal sweep; retry (the billed event also brings it).
		return "", fmt.Errorf("%w: period not advanced yet (ends %s)", ErrPaymentNotSettled, ch.PeriodEnd.Format(time.RFC3339))
	}
	applied, err := a.mirror.ApplySubscriptionChange(ctx, ch)
	if errors.Is(err, ErrDuplicateSubscription) {
		// The candidate already holds another paid subscription (two
		// pending checkouts both paid): this one is not granted, it is
		// cancelled in billing and its checkout is flagged for a refund.
		if cErr := CancelDuplicateSubscription(ctx, a.collection, row.CandidateID, subID); cErr != nil {
			return "", cErr
		}
		return OutcomeDuplicateSubscription, nil
	}
	if err != nil {
		return "", fmt.Errorf("billing: mirror subscription %s: %w", subID, err)
	}
	log.WithField("subscription_id", subID).WithField("applied", applied).
		WithField("period_end", ch.PeriodEnd).Info("billing: subscription payment confirmed")
	return OutcomeApplied, nil
}
