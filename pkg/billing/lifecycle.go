package billing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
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
	// Price is the renewal's amount as people read it ("KES 1,429"), ""
	// when unknown.
	Price string
	// PayURL is the hosted checkout page of the renewal invoice.
	PayURL string
	// CheckoutRef is the checkout session's reference: PayURL is
	// https://pay.stawi.org/c/{CheckoutRef}, which a WhatsApp template's
	// dynamic URL button rebuilds from it.
	CheckoutRef string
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
//   - activated / billed: paid to data.currentPeriodEnd (a paused row is
//     restored at once); the invoice's checkout rows record that period
//   - payment_failed (no_saved_instrument): CollectPayment on the renewal
//     invoice and email its pay link (once per invoice)
//   - past_due (state ACTIVE in dunning, or SUSPENDED at the period end):
//     paused (free tier, plan kept) once the paid period has ended; never
//     earlier
//   - cancelled: no renewal; access to the period end, then the plan ends
//     (EXPIRED / CANCELLED with the period over ends a paused row too)
//   - refunded: the refunded paid period ends now (once per invoice) and
//     the subscription is cancelled in billing so it never renews
//   - suspended (reason dispute): a card dispute was opened; paid access
//     is withheld now (once per dispute) and while any dispute on the
//     subscription is open
//   - reinstated (reason dispute): the dispute was won or withdrawn; access
//     comes back when no other dispute is open, the subscription was not
//     refunded and its paid period still runs (a lost dispute arrives as
//     refunded). Either may arrive first: a dispute whose reinstated event
//     came before its suspended one is never paused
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
	// PublicBaseURL is the checkout origin and optional path prefix the payer
	// should be sent to (empty uses checkout's deployment default).
	PublicBaseURL string
	// Partition is the billing partition this product's subscriptions live
	// in. When set, an event of another tenant or partition is dropped.
	Partition Partition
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
	if !h.inPartition(evt) {
		log.WithField("event", evt.Event).WithField("subscription_id", evt.SubscriptionID).
			WithField("tenant_id", evt.TenantID).WithField("partition_id", evt.PartitionID).
			Warn("billing lifecycle: event of another billing partition; dropped")
		return nil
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
		// No receipt: billing emits past_due for the same renewal invoice
		// both in dunning (before the period ends: nothing changes) and when
		// it suspends at the period end. The pause is idempotent and only
		// applies once the paid period is over.
		ch := h.change(ctx, evt, ChangePastDue)
		ch.Receipt = Receipt{}
		_, err = h.Mirror.ApplySubscriptionChange(ctx, ch)
	case LifecycleCancelled:
		ch := h.change(ctx, evt, ChangeCancelled)
		ch.Receipt = Receipt{}
		state := strings.ToUpper(strings.TrimPrefix(evt.State, "SUBSCRIPTION_"))
		ended := state == BillingStateCancelled || state == BillingStateExpired
		ch.Ended = ended && (ch.PeriodEnd.IsZero() || !ch.PeriodEnd.After(h.now()))
		_, err = h.Mirror.ApplySubscriptionChange(ctx, ch)
	case LifecycleRefunded:
		err = h.refunded(ctx, evt)
	case LifecycleSuspended:
		err = h.dispute(ctx, evt, ChangeSuspended)
	case LifecycleReinstated:
		err = h.dispute(ctx, evt, ChangeReinstated)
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

// inPartition reports whether evt belongs to the configured billing
// partition (always true when none is configured). Billing stamps every
// event with its subscription's tenant and partition.
func (h *LifecycleHandler) inPartition(evt LifecycleEvent) bool {
	if h.Partition.GetTenantID() == "" && h.Partition.GetPartitionID() == "" {
		return true
	}
	return strings.TrimSpace(evt.TenantID) == h.Partition.GetTenantID() &&
		strings.TrimSpace(evt.PartitionID) == h.Partition.GetPartitionID()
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
	if !ch.PeriodEnd.IsZero() {
		// Billing stated the period this invoice's payment opened.
		ch.PaidInvoiceID = strings.TrimSpace(evt.InvoiceID)
	} else {
		// activated is emitted before billing pins the period; billing's
		// first period is one month from activation.
		at := evt.OccurredAt
		if at.IsZero() {
			at = h.now()
		}
		ch.PeriodEnd = at.UTC().AddDate(0, 1, 0)
	}
	_, err := h.Mirror.ApplySubscriptionChange(ctx, ch)
	if errors.Is(err, ErrDuplicateSubscription) {
		// A second subscription was paid while another is active: it is
		// not granted; cancel it so it never renews (retried on failure).
		return CancelDuplicateSubscription(ctx, h.Collection, ch.CandidateKey, ch.SubscriptionID)
	}
	return err
}

// refunded applies the full refund of one paid invoice: the same
// idempotent path as a refunded checkout (SubscriptionMirror) ends the
// period it paid for, then the subscription is cancelled in billing so it
// never renews. The cancel runs on every delivery (billing answers
// FailedPrecondition once it is no longer active, NotFound once it is
// gone: both are done), so a failed cancel is
// retried by redelivery even though the refund was already applied. A
// subscription with no candidate row is still cancelled.
func (h *LifecycleHandler) refunded(ctx context.Context, evt LifecycleEvent) error {
	log := util.Log(ctx).WithField("subscription_id", evt.SubscriptionID).WithField("invoice_id", evt.InvoiceID)
	if state := stringFromData(evt.Data, "refund_state"); !strings.EqualFold(state, RefundFull) {
		log.WithField("refund_state", state).Warn("billing lifecycle: refunded event that is not a full refund; ignored")
		return nil
	}
	if strings.TrimSpace(evt.InvoiceID) == "" {
		log.Warn("billing lifecycle: refunded event without invoice; dropped")
		return nil
	}
	out, err := h.Mirror.ApplySubscriptionRefund(ctx, SubscriptionRefund{
		CandidateKey:   strings.TrimSpace(evt.ExternalEntityID),
		ProfileID:      strings.TrimSpace(evt.ProfileID),
		SubscriptionID: evt.SubscriptionID,
		InvoiceID:      strings.TrimSpace(evt.InvoiceID),
		PeriodEnd:      timeFromData(evt.Data, "period_end"),
		RefundedAmount: stringFromData(evt.Data, "refunded_amount"),
	})
	switch {
	case errors.Is(err, ErrCandidateUnknown):
		// Nothing to end here, but the refunded subscription must still
		// never renew.
		log.Warn("billing lifecycle: refunded subscription has no candidate; cancelling it in billing only")
	case err != nil:
		return err
	}
	if out.Applied {
		log.WithField("candidate_id", out.CandidateID).WithField("ended_access", out.EndedAccess).
			WithField("refunded_amount", stringFromData(evt.Data, "refunded_amount")).
			Info("billing lifecycle: full refund of a subscription payment applied")
	}
	if h.Collection == nil {
		return fmt.Errorf("%w: cannot cancel refunded subscription %s", ErrGatewayUnavailable, evt.SubscriptionID)
	}
	if _, err := h.Collection.CancelSubscription(ctx, evt.SubscriptionID); !CancelDone(err) {
		return fmt.Errorf("billing lifecycle: cancel refunded subscription: %w", err)
	}
	return nil
}

// dispute mirrors a dispute opened (ChangeSuspended) or closed in the
// payer's favour (ChangeReinstated) onto the candidate, once per dispute:
// its receipt (DisputeOpenedKey / DisputeClosedKey) is inserted in the same
// transaction as the change, and the open disputes of the subscription are
// read from those receipts. A suspension for another reason is not
// mirrored.
func (h *LifecycleHandler) dispute(ctx context.Context, evt LifecycleEvent, kind ChangeKind) error {
	log := util.Log(ctx).WithField("event", evt.Event).WithField("subscription_id", evt.SubscriptionID)
	if reason := stringFromData(evt.Data, "reason"); !strings.EqualFold(reason, DisputeReason) {
		log.WithField("reason", reason).Info("billing lifecycle: suspension that is not a dispute; not mirrored")
		return nil
	}
	disputeID := stringFromData(evt.Data, "dispute_id")
	if disputeID == "" {
		log.Warn("billing lifecycle: dispute event without dispute id; dropped")
		return nil
	}
	// Billing names the disputed payment in the event's invoice_id (as on
	// subscription.refunded); data.invoice_id is accepted as a fallback.
	invoice := strings.TrimSpace(evt.InvoiceID)
	if invoice == "" {
		invoice = stringFromData(evt.Data, "invoice_id")
	}
	key := DisputeOpenedKey(evt.SubscriptionID, disputeID)
	if kind == ChangeReinstated {
		key = DisputeClosedKey(evt.SubscriptionID, disputeID)
	}
	ch := h.change(ctx, evt, kind)
	ch.DisputeID = disputeID
	ch.Receipt = Receipt{Key: key, Event: evt.Event, SubscriptionID: evt.SubscriptionID, InvoiceID: invoice}
	applied, err := h.Mirror.ApplySubscriptionChange(ctx, ch)
	if err != nil {
		return err
	}
	log.WithField("dispute_id", disputeID).WithField("invoice_id", invoice).WithField("access_changed", applied).
		Info("billing lifecycle: subscription dispute mirrored")
	return nil
}

// permanentCodes are billing / notification errors a redelivery cannot fix
// (the invoice is not collectable, gone, malformed, or not ours to touch).
var permanentCodes = map[connect.Code]bool{
	connect.CodeFailedPrecondition: true,
	connect.CodeNotFound:           true,
	connect.CodeInvalidArgument:    true,
	connect.CodePermissionDenied:   true,
}

// permanentError reports whether err is final: retrying the same event
// would fail the same way.
func permanentError(err error) bool {
	return err != nil && permanentCodes[connect.CodeOf(err)]
}

// paymentFailed sends the renewal pay link when billing cannot charge the
// renewal itself. The receipt is claimed before the side effects and
// released when they fail transiently, so the reminder goes out once per
// invoice and a transient failure is retried by redelivery. A permanent
// failure (permanentError) keeps the receipt and acknowledges the event:
// redelivering it would only hit billing again with the same answer. A
// refunded subscription gets no reminder (its renewal is being cancelled).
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
	refunded, err := h.Mirror.HasReceipt(ctx, RefundReceiptKey(evt.SubscriptionID))
	if err != nil {
		return err
	}
	if refunded {
		log.Info("billing lifecycle: subscription was refunded; no renewal reminder")
		return nil
	}
	claimed, err := h.Mirror.ClaimReceipt(ctx, rc)
	if err != nil {
		return err
	}
	if !claimed {
		return nil // reminder already sent for this invoice
	}
	release := func(cause error) error {
		if permanentError(cause) {
			log.WithError(cause).Error("billing lifecycle: renewal reminder failed permanently; not retried")
			return nil
		}
		if relErr := h.Mirror.ReleaseReceipt(ctx, rc.Key); relErr != nil {
			log.WithError(relErr).Error("billing lifecycle: release reminder claim failed; this reminder is lost")
		}
		return cause
	}
	plan := ""
	if h.Plans != nil {
		plan, _ = h.Plans.PlanCodeFor(ctx, evt.PlanID)
	}
	// The renewal is paid in the subscription's currency: its methods and
	// its ledger row follow the same resolution.
	amount, currency, err := renewalPrice(ctx, h.Plans, evt.PlanID, plan, evt.Currency)
	if err != nil {
		return release(err)
	}
	pay, err := h.Collection.CollectPayment(ctx, CollectPaymentRequest{
		InvoiceID:     evt.InvoiceID,
		ReturnURL:     h.ReturnURL,
		Methods:       MethodsFor(currency),
		PublicBaseURL: h.PublicBaseURL,
	})
	if err != nil {
		return release(err)
	}
	if pay.AlreadyComplete || pay.PageURL == "" {
		log.Info("billing lifecycle: renewal invoice already paid; no reminder")
		return nil
	}
	if h.Ledger != nil && pay.SessionRef != "" && strings.TrimSpace(evt.ExternalEntityID) != "" {
		row := Checkout{
			PromptID:              pay.SessionRef,
			CandidateID:           strings.TrimSpace(evt.ExternalEntityID),
			PlanID:                plan,
			Route:                 string(RouteCheckout),
			Status:                StatusPending,
			AmountCents:           amount,
			Currency:              currency,
			RedirectURL:           pay.PageURL,
			Kind:                  KindSubscription,
			BillingSubscriptionID: evt.SubscriptionID,
			BillingInvoiceID:      evt.InvoiceID,
		}
		if err := h.Ledger.Create(ctx, row); err != nil {
			if !permanentLedgerError(err) {
				return release(fmt.Errorf("billing lifecycle: record renewal checkout: %w", err))
			}
			// The pay link still works without the row: the billed event
			// mirrors the payment. Only its status poll and refund watch
			// are lost, so the reminder still goes out.
			log.WithError(err).Error("billing lifecycle: renewal checkout row rejected; sending the reminder without it")
		}
	}
	price := ""
	if amount > 0 {
		price = FormatPrice(amount, currency)
	}
	if err := h.Remind(ctx, RenewalNotice{
		Price:       price,
		CandidateID: evt.ExternalEntityID,
		ProfileID:   evt.ProfileID,
		PlanCode:    plan,
		PeriodEnd:   periodEndFromData(evt.Data),
		PayURL:      pay.PageURL,
		CheckoutRef: checkoutRef(pay.PageURL, pay.SessionRef),
	}); err != nil {
		return release(fmt.Errorf("billing lifecycle: send renewal reminder: %w", err))
	}
	log.Info("billing lifecycle: renewal reminder with pay link sent")
	return nil
}

// checkoutRef is the reference a hosted checkout page URL ends with
// ([/prefix]/c/{ref}), or sessionRef when the URL has another shape.
func checkoutRef(pageURL, sessionRef string) string {
	if u, err := url.Parse(pageURL); err == nil {
		path := strings.TrimSuffix(u.Path, "/")
		if i := strings.LastIndex(path, "/c/"); i >= 0 {
			if ref := path[i+len("/c/"):]; ref != "" && !strings.Contains(ref, "/") {
				return ref
			}
		}
	}
	return strings.TrimSpace(sessionRef)
}

// permanentLedgerError reports whether the ledger rejected the row itself
// (SQLSTATE class 22 data exception or 23 integrity violation): writing the
// same row again fails the same way. Connection and server errors are
// transient.
func permanentLedgerError(err error) bool {
	var st interface{ SQLState() string }
	if !errors.As(err, &st) {
		return false
	}
	code := st.SQLState()
	return strings.HasPrefix(code, "22") || strings.HasPrefix(code, "23")
}

// renewalPrice is the monthly price and currency a renewal is paid in:
// the binding of the billing plan the subscription is on (the catalog
// version it started on, so its own currency and price), else the event's
// currency, with the seeker plan's price when that is USD (0 when unknown:
// never worked out from today's rate). A
// binding lookup failure other than "not bound" is returned, so the event
// is retried rather than priced in a guessed currency.
func renewalPrice(ctx context.Context, plans PlanBindings, billingPlanID, planCode, eventCurrency string) (int64, string, error) {
	if plans != nil && billingPlanID != "" {
		b, err := plans.BindingOf(ctx, billingPlanID)
		switch {
		case err == nil && strings.TrimSpace(b.Currency) != "":
			return b.AmountCents, normCurrency(b.Currency), nil
		case err != nil && !errors.Is(err, ErrPlanNotBound):
			return 0, "", fmt.Errorf("billing lifecycle: renewal plan binding %s: %w", billingPlanID, err)
		}
	}
	currency := normCurrency(eventCurrency)
	if p, ok := PlanByID(PlanID(planCode)); ok {
		if currency == CurrencyUSD {
			return int64(p.USDCents), currency, nil
		}
	}
	return 0, currency, nil
}
