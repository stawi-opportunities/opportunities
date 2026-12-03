package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/util"
)

// ReasonNoSavedInstrument is billing's payment_failed reason when a renewal
// invoice cannot be charged automatically (e.g. mobile money): the payer
// must open the hosted checkout page for it.
const ReasonNoSavedInstrument = "no_saved_instrument"

// RenewalNotice is the "your renewal is due, pay here" reminder.
type RenewalNotice struct {
	CandidateID string
	ProfileID   string
	PlanCode    string
	// PeriodEnd is the end of the period the renewal pays for the start of.
	PeriodEnd time.Time
	// PayURL is the hosted checkout page of the renewal invoice.
	PayURL string
}

// RenewalLedger records a renewal checkout. *Store implements it.
type RenewalLedger interface {
	Create(ctx context.Context, c Checkout) error
}

// RenewalReminder sends a RenewalNotice through the product's notification
// path (the pass reminder email).
type RenewalReminder func(ctx context.Context, n RenewalNotice) error

// LifecycleHandler consumes service-billing SubscriptionLifecycleEvents
// (Frame queue subscriber) and mirrors them onto candidates:
//
//   - activated / billed: paid to data.currentPeriodEnd (once per invoice)
//   - payment_failed (no_saved_instrument): CollectPayment on the renewal
//     invoice and email its pay link (once per invoice)
//   - past_due: past_due tier
//   - cancelled: no renewal; access to the period end, then the plan ends
//
// Delivery is best-effort on billing's side; the reconciler's
// GetSubscription read repairs missed events. Malformed payloads and
// unknown events are acknowledged (logged, never retried); store and
// billing failures are returned so the queue redelivers.
type LifecycleHandler struct {
	Mirror     SubscriptionMirror
	Plans      PlanBindings
	Collection CollectionClient
	Remind     RenewalReminder
	// Ledger, when set, records each renewal pay page as a subscription
	// checkout (keyed by its session ref) so the status poll / reconciler
	// confirm it with billing and the refund watch covers renewals too.
	Ledger RenewalLedger
	// ReturnURL is where the renewal pay page returns the payer.
	ReturnURL string
	Now       func() time.Time
}

func (h *LifecycleHandler) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

// Handle implements the Frame queue subscriber handler.
func (h *LifecycleHandler) Handle(ctx context.Context, _ map[string]string, payload []byte) error {
	log := util.Log(ctx)
	var evt LifecycleEvent
	if err := json.Unmarshal(payload, &evt); err != nil {
		log.WithError(err).Warn("billing lifecycle: malformed payload; dropped")
		return nil
	}
	evt.SubscriptionID = strings.TrimSpace(evt.SubscriptionID)
	if evt.SubscriptionID == "" || evt.Event == "" {
		log.WithField("event", evt.Event).Warn("billing lifecycle: event without subscription id; dropped")
		return nil
	}
	if strings.TrimSpace(evt.ExternalEntityType) != ExternalEntityTypeSeeker {
		return nil // not a seeker subscription (every one we start carries the type)
	}
	log = log.WithField("event", evt.Event).WithField("subscription_id", evt.SubscriptionID).
		WithField("invoice_id", evt.InvoiceID)

	var err error
	switch evt.Event {
	case LifecycleActivated, LifecycleBilled:
		err = h.paid(ctx, evt)
	case LifecyclePaymentFailed:
		err = h.paymentFailed(ctx, evt)
	case LifecyclePastDue:
		_, err = h.Mirror.ApplySubscriptionChange(ctx, h.change(ctx, evt, ChangePastDue))
	case LifecycleCancelled:
		ch := h.change(ctx, evt, ChangeCancelled)
		ch.Receipt = Receipt{}
		state := strings.ToUpper(strings.TrimPrefix(evt.State, "SUBSCRIPTION_"))
		ended := state == BillingStateCancelled || state == BillingStateExpired
		ch.Ended = ended && (ch.PeriodEnd.IsZero() || !ch.PeriodEnd.After(h.now()))
		_, err = h.Mirror.ApplySubscriptionChange(ctx, ch)
	default:
		log.Debug("billing lifecycle: event not mirrored")
		return nil
	}
	if errors.Is(err, ErrCandidateUnknown) {
		log.Warn("billing lifecycle: no candidate for subscription; dropped")
		return nil
	}
	if err != nil {
		log.WithError(err).Warn("billing lifecycle: apply failed; will be redelivered")
		return fmt.Errorf("billing lifecycle %s %s: %w", evt.Event, evt.SubscriptionID, err)
	}
	return nil
}

// change builds the mirror change of evt with its per-invoice receipt.
func (h *LifecycleHandler) change(ctx context.Context, evt LifecycleEvent, kind ChangeKind) SubscriptionChange {
	ch := SubscriptionChange{
		Kind:              kind,
		CandidateKey:      strings.TrimSpace(evt.ExternalEntityID),
		ProfileID:         strings.TrimSpace(evt.ProfileID),
		SubscriptionID:    evt.SubscriptionID,
		PeriodEnd:         periodEndFromData(evt.Data),
		CancelAtPeriodEnd: boolFromData(evt.Data, "cancelAtPeriodEnd"),
		Receipt: Receipt{
			Key:            ReceiptKey(evt.Event, evt.SubscriptionID, evt.InvoiceID),
			Event:          evt.Event,
			SubscriptionID: evt.SubscriptionID,
			InvoiceID:      evt.InvoiceID,
		},
	}
	if h.Plans != nil && evt.PlanID != "" {
		code, err := h.Plans.PlanCodeFor(ctx, evt.PlanID)
		if err != nil {
			util.Log(ctx).WithError(err).Warn("billing lifecycle: plan code lookup failed; keeping the candidate's plan")
		}
		ch.PlanCode = code
	}
	return ch
}

func (h *LifecycleHandler) paid(ctx context.Context, evt LifecycleEvent) error {
	ch := h.change(ctx, evt, ChangePaid)
	// No receipt: billing emits billed twice for one hosted-page renewal
	// invoice (at confirm with the old period end, then from the renewal
	// sweep with the advanced one). The paid mirror is idempotent and only
	// moves the period forward, so every delivery is applied.
	ch.Receipt = Receipt{}
	if ch.PeriodEnd.IsZero() {
		// activated is emitted before billing pins the period; billing's
		// first period is one month from activation.
		at := evt.OccurredAt
		if at.IsZero() {
			at = h.now()
		}
		ch.PeriodEnd = at.UTC().AddDate(0, 1, 0)
	}
	_, err := h.Mirror.ApplySubscriptionChange(ctx, ch)
	return err
}

// paymentFailed sends the renewal pay link when billing cannot charge the
// renewal itself. The receipt is claimed before the side effects and
// released when they fail, so the reminder goes out once per invoice and a
// failure is retried by redelivery.
func (h *LifecycleHandler) paymentFailed(ctx context.Context, evt LifecycleEvent) error {
	log := util.Log(ctx).WithField("subscription_id", evt.SubscriptionID).WithField("invoice_id", evt.InvoiceID)
	reason := stringFromData(evt.Data, "lastRenewError")
	if reason != ReasonNoSavedInstrument {
		log.WithField("reason", reason).Info("billing lifecycle: renewal charge failed; billing retries it")
		return nil
	}
	if strings.TrimSpace(evt.InvoiceID) == "" {
		log.Warn("billing lifecycle: payment_failed without invoice; no pay link to send")
		return nil
	}
	if h.Collection == nil || h.Remind == nil {
		log.Warn("billing lifecycle: collection or reminder not wired; renewal reminder not sent")
		return nil
	}
	rc := Receipt{
		Key:            ReceiptKey(evt.Event, evt.SubscriptionID, evt.InvoiceID),
		Event:          evt.Event,
		SubscriptionID: evt.SubscriptionID,
		InvoiceID:      evt.InvoiceID,
		CandidateID:    evt.ExternalEntityID,
	}
	claimed, err := h.Mirror.ClaimReceipt(ctx, rc)
	if err != nil {
		return err
	}
	if !claimed {
		return nil // reminder already sent for this invoice
	}
	release := func(cause error) error {
		if relErr := h.Mirror.ReleaseReceipt(ctx, rc.Key); relErr != nil {
			log.WithError(relErr).Error("billing lifecycle: release reminder claim failed; this reminder is lost")
		}
		return cause
	}
	pay, err := h.Collection.CollectPayment(ctx, CollectPaymentRequest{
		InvoiceID: evt.InvoiceID,
		ReturnURL: h.ReturnURL,
		Methods:   SubscriptionMethods(),
	})
	if err != nil {
		return release(err)
	}
	if pay.AlreadyComplete || pay.PageURL == "" {
		log.Info("billing lifecycle: renewal invoice already paid; no reminder")
		return nil
	}
	plan := ""
	if h.Plans != nil {
		plan, _ = h.Plans.PlanCodeFor(ctx, evt.PlanID)
	}
	if h.Ledger != nil && pay.SessionRef != "" && strings.TrimSpace(evt.ExternalEntityID) != "" {
		row := Checkout{
			PromptID:              pay.SessionRef,
			CandidateID:           strings.TrimSpace(evt.ExternalEntityID),
			PlanID:                plan,
			Route:                 string(RouteCheckout),
			Status:                StatusPending,
			Currency:              strings.ToUpper(evt.Currency),
			RedirectURL:           pay.PageURL,
			Kind:                  KindSubscription,
			BillingSubscriptionID: evt.SubscriptionID,
			BillingInvoiceID:      evt.InvoiceID,
		}
		if p, ok := PlanByID(PlanID(plan)); ok {
			row.AmountCents = int64(p.USDCents)
			if row.Currency == "" {
				row.Currency = p.Currency
			}
		}
		if err := h.Ledger.Create(ctx, row); err != nil {
			return release(fmt.Errorf("billing lifecycle: record renewal checkout: %w", err))
		}
	}
	if err := h.Remind(ctx, RenewalNotice{
		CandidateID: evt.ExternalEntityID,
		ProfileID:   evt.ProfileID,
		PlanCode:    plan,
		PeriodEnd:   periodEndFromData(evt.Data),
		PayURL:      pay.PageURL,
	}); err != nil {
		return release(fmt.Errorf("billing lifecycle: send renewal reminder: %w", err))
	}
	log.Info("billing lifecycle: renewal reminder with pay link sent")
	return nil
}
