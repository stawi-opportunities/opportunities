package billing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
)

// SubscriptionCheckout starts monthly seeker plans.
//
// By card, in US dollars, a plan is a subscription in service-billing that
// renews by itself: CollectionService.StartSubscription creates the
// (pending) subscription, its signup invoice and the hosted checkout session
// the payer is sent to.
//
// By mobile money a plan is bought one month at a time (WithMonths). A
// subscription renews at the amount of its published catalog version, so it
// cannot follow the day's exchange rate, and no month may be charged before
// the payer has seen its amount. Each month is therefore its own invoice, at
// that day's rate; paying early adds a month after the current one
// (Activator), and a reminder states the next amount before anything is
// paid.
//
// Both ways share one rule: a candidate has at most one payable checkout.
type SubscriptionCheckout struct {
	collection    CollectionClient
	bindings      PlanBindings
	site          string
	publicBaseURL string
	pending       PendingSubscriptions
	now           func() time.Time

	months   Gateway
	invoices InvoiceVoider
	sessions SessionReader
}

// InvoiceVoider voids an invoice nothing was paid on. *ConnectBilling
// implements it.
type InvoiceVoider interface {
	VoidInvoice(ctx context.Context, invoiceID string) error
}

// SessionReader reads a hosted checkout session. *HTTPCheckoutClient
// implements it.
type SessionReader interface {
	GetSession(ctx context.Context, refOrOrderRef string) (HostedSessionStatus, error)
}

// WithMonths sells plans by mobile money, one month at a time: gateway
// invoices each month and opens its checkout, invoices and sessions close
// one that is replaced. Without it mobile money is refused
// (ErrGatewayUnavailable).
func (s *SubscriptionCheckout) WithMonths(gateway Gateway, invoices InvoiceVoider, sessions SessionReader) *SubscriptionCheckout {
	if s != nil {
		s.months, s.invoices, s.sessions = gateway, invoices, sessions
	}
	return s
}

// PendingSubscriptions finds a candidate's open plan checkouts and closes
// those that are replaced. *Store implements it.
type PendingSubscriptions interface {
	// OpenPlanCheckouts lists the candidate's checkouts of monthly plans,
	// subscriptions and single months alike, that may still be paid.
	OpenPlanCheckouts(ctx context.Context, candidateID string, since time.Time) ([]Checkout, error)
	// LastCheckoutID is the candidate's newest checkout, "" for none.
	LastCheckoutID(ctx context.Context, candidateID string) (string, error)
	ResolveStatus(ctx context.Context, promptID string, status Status, subscriptionID, errMsg string) (Checkout, bool, error)
}

// ErrPaymentInProgress means an open plan checkout of the candidate
// is already paid, or a payment of it may still succeed (a prompt is on the
// payer's phone): no second subscription is started.
var ErrPaymentInProgress = errors.New("billing: an open subscription checkout is already paid")

// WithPending makes Start offer an open checkout of the same candidate,
// plan and currency (created within PendingReuseWindow) again, and close
// every other one that may still be paid, instead of leaving two payable:
// a double click, a second tab or a change of plan cannot lead to two paid
// subscriptions.
func (s *SubscriptionCheckout) WithPending(p PendingSubscriptions) *SubscriptionCheckout {
	if s != nil {
		s.pending = p
	}
	return s
}

// NewSubscriptionCheckout builds a SubscriptionCheckout. publicSiteURL is
// the product origin (return URL after payment).
func NewSubscriptionCheckout(collection CollectionClient, bindings PlanBindings, publicSiteURL string) *SubscriptionCheckout {
	return &SubscriptionCheckout{
		collection: collection,
		bindings:   bindings,
		site:       strings.TrimRight(strings.TrimSpace(publicSiteURL), "/"),
	}
}

// WithPublicBaseURL sets the externally visible checkout origin and optional
// path prefix (e.g. https://stawicv.com/pay) sent to billing when a
// subscription checkout is opened. Empty leaves checkout's deployment default.
func (s *SubscriptionCheckout) WithPublicBaseURL(base string) *SubscriptionCheckout {
	if s != nil {
		s.publicBaseURL = strings.TrimRight(strings.TrimSpace(base), "/")
	}
	return s
}

// ReturnURL is where the hosted checkout page sends the payer back: the
// dashboard, which polls the stashed prompt id (the session ref).
func (s *SubscriptionCheckout) ReturnURL() string {
	if s.site == "" {
		return ""
	}
	return s.site + "/dashboard/?billing=success"
}

// Start opens the first payment of a monthly plan. The result's PromptID
// is billing's checkout session ref: the ledger key the status poll and
// the reconciler use (GetSession by ref, then ConfirmPayment).
func (s *SubscriptionCheckout) Start(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	if s == nil || s.collection == nil || s.bindings == nil {
		return CheckoutResult{}, ErrGatewayUnavailable
	}
	if !req.Plan.Recurring() {
		return CheckoutResult{}, fmt.Errorf("billing: %s is not a monthly plan", req.Plan.ID)
	}
	price := req.price()
	if price.Currency != CurrencyUSD && (s.months == nil || s.pending == nil) {
		return CheckoutResult{}, fmt.Errorf("%w: mobile money months are not wired", ErrGatewayUnavailable)
	}
	res, reused, err := s.reusePending(ctx, req, price)
	if err != nil {
		return CheckoutResult{}, err
	}
	if reused {
		return res, nil
	}
	if price.Currency != CurrencyUSD {
		return s.startMonth(ctx, req)
	}
	// The subscription is billed, and renews, in the currency it starts in:
	// the binding of that currency's catalog version.
	binding, err := s.bindings.BindingFor(ctx, string(req.Plan.ID), price.Currency)
	if err != nil {
		if errors.Is(err, ErrPlanNotBound) {
			return CheckoutResult{}, fmt.Errorf("%w: %w", ErrGatewayUnavailable, err)
		}
		return CheckoutResult{}, err
	}
	profileID := strings.TrimSpace(req.ProfileID)
	if profileID == "" {
		profileID = strings.TrimSpace(req.CandidateID)
	}
	meta := map[string]string{
		"source":       "opportunities",
		"plan_id":      string(req.Plan.ID),
		"candidate_id": req.CandidateID,
	}
	if req.Country != "" {
		meta["country"] = req.Country
	}
	started, err := s.collection.StartSubscription(ctx, StartSubscriptionRequest{
		ProfileID:          profileID,
		PlanID:             binding.BillingPlanID,
		CatalogVersionID:   binding.CatalogVersionID,
		Currency:           binding.Currency,
		ReturnURL:          s.ReturnURL(),
		Methods:            price.Methods,
		PublicBaseURL:      s.publicBaseURL,
		ExternalEntityID:   req.CandidateID,
		ExternalEntityType: ExternalEntityTypeSeeker,
		Metadata:           meta,
	})
	if err != nil {
		return CheckoutResult{}, err
	}
	if started.SessionRef == "" || started.PageURL == "" {
		// A paid plan always has an upfront charge; already_complete would
		// mean billing activated it for free, which the catalog never sells.
		return CheckoutResult{
			Status: StatusFailed, Route: RouteCheckout, SubscriptionID: started.SubscriptionID,
			Error:       "billing returned no checkout page for the subscription",
			AmountMinor: binding.AmountCents, Currency: binding.Currency,
		}, nil
	}
	return CheckoutResult{
		Status:           StatusRedirect,
		Route:            RouteCheckout,
		PromptID:         started.SessionRef,
		SubscriptionID:   started.SubscriptionID,
		RedirectURL:      started.PageURL,
		Kind:             KindSubscription,
		BillingInvoiceID: started.InvoiceID,
		AmountMinor:      binding.AmountCents,
		Currency:         binding.Currency,
		SinglePayable:    true,
	}, nil
}

// startMonth opens the payment of one month of a plan by mobile money. The
// purchase is keyed by the candidate's newest checkout, so two taps that
// both found nothing open raise one invoice and share its checkout.
//
// Automatic renewals by PIN prompt would start here too, from a schedule
// instead of a tap.
func (s *SubscriptionCheckout) startMonth(ctx context.Context, req CheckoutRequest) (CheckoutResult, error) {
	last, err := s.pending.LastCheckoutID(ctx, req.CandidateID)
	if err != nil {
		return CheckoutResult{}, err
	}
	req.PurchaseKey = monthKey(req, last)
	res, err := s.months.CreateCheckout(ctx, req)
	if err != nil {
		return CheckoutResult{}, err
	}
	// Only an invoiced month is found again by OpenPlanCheckouts, so only
	// that one is the single payable checkout.
	res.SinglePayable = res.Kind == KindInvoice
	return res, nil
}

// monthKey names one purchase of a month: the candidate, the plan, the
// currency and the checkout it follows.
func monthKey(req CheckoutRequest, last string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{req.CandidateID, string(req.Plan.ID), req.price().Currency, last}, "|")))
	return hex.EncodeToString(sum[:12])
}

// reusePending leaves at most one plan checkout of the candidate payable.
// The newest pending one of the same plan and currency inside
// PendingReuseWindow is returned to be offered again, unless it costs more
// than the price shown now. Every other one that may still be paid (another
// plan or currency, or older) is closed first: its billing subscription is
// cancelled, or its month's invoice voided, and its ledger row failed,
// unless it is already paid (ErrPaymentInProgress). When the open checkouts
// cannot be read nothing is started: a second payable checkout could be
// opened.
func (s *SubscriptionCheckout) reusePending(ctx context.Context, req CheckoutRequest, price Price) (CheckoutResult, bool, error) {
	if s.pending == nil || strings.TrimSpace(req.CandidateID) == "" {
		return CheckoutResult{}, false, nil
	}
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	open, err := s.pending.OpenPlanCheckouts(ctx, req.CandidateID, now.Add(-SubscriptionPayableWindow))
	if err != nil {
		return CheckoutResult{}, false, err
	}
	var reuse *Checkout
	for i, c := range open {
		if c.Status == StatusPaid {
			return CheckoutResult{}, false, ErrPaymentInProgress
		}
		if reuse == nil && c.Status == StatusPending && c.PlanID == string(req.Plan.ID) &&
			normCurrency(c.Currency) == price.Currency && (price.Currency == CurrencyUSD || c.AmountCents <= price.AmountMinor) &&
			!c.CreatedAt.Before(now.Add(-PendingReuseWindow)) {
			reuse = &open[i]
		}
	}
	for _, c := range open {
		if reuse != nil && (c.PromptID == reuse.PromptID ||
			(c.BillingSubscriptionID != "" && c.BillingSubscriptionID == reuse.BillingSubscriptionID)) {
			continue // the one offered again, or another session of its subscription
		}
		if err := s.retire(ctx, c); err != nil {
			return CheckoutResult{}, false, err
		}
		util.Log(ctx).WithField("candidate_id", req.CandidateID).WithField("prompt_id", c.PromptID).
			WithField("from_plan", c.PlanID).WithField("to_plan", string(req.Plan.ID)).
			WithField("from", normCurrency(c.Currency)).WithField("to", price.Currency).
			Info("billing: open plan checkout replaced")
	}
	if reuse == nil {
		return CheckoutResult{}, false, nil
	}
	return CheckoutResult{
		Status:            StatusRedirect,
		Route:             RouteCheckout,
		PromptID:          reuse.PromptID,
		SubscriptionID:    reuse.BillingSubscriptionID,
		RedirectURL:       reuse.RedirectURL,
		Kind:              reuse.Kind,
		BillingInvoiceID:  reuse.BillingInvoiceID,
		BillingSessionRef: reuse.BillingSessionRef,
		AmountMinor:       reuse.AmountCents,
		Currency:          normCurrency(reuse.Currency),
		SinglePayable:     true,
	}, true, nil
}

// retire closes an open plan checkout that is being replaced, or returns
// ErrPaymentInProgress when it is paid or may be paid any moment.
func (s *SubscriptionCheckout) retire(ctx context.Context, c Checkout) error {
	closeIt := s.closeSubscription
	if c.IsInvoice() {
		closeIt = s.closeMonth
	}
	if err := closeIt(ctx, c); err != nil {
		return err
	}
	row, _, err := s.pending.ResolveStatus(ctx, c.PromptID, StatusFailed, "", replacedPrefix+"a newer checkout")
	if err != nil {
		return fmt.Errorf("billing: close replaced checkout %s: %w", c.PromptID, err)
	}
	if row.Status == StatusPaid {
		return ErrPaymentInProgress
	}
	return nil
}

// closeMonth voids the invoice of a month bought by mobile money that nobody
// has paid. While the PIN request is on the payer's phone the checkout
// session is processing and nothing is closed. The old pay page in another
// tab cannot be closed from here: a payment made there afterwards is
// receipted by billing on the voided invoice and held for a refund
// (OutcomeRefundDue).
func (s *SubscriptionCheckout) closeMonth(ctx context.Context, c Checkout) error {
	if s.invoices == nil || s.sessions == nil {
		return fmt.Errorf("%w: mobile money months are not wired", ErrGatewayUnavailable)
	}
	confirmed, err := s.collection.ConfirmPayment(ctx, c.SessionRef())
	switch {
	case connect.CodeOf(err) == connect.CodeFailedPrecondition, connect.CodeOf(err) == connect.CodeNotFound:
		// Nobody has paid it (see closeSubscription).
	case err != nil:
		return fmt.Errorf("billing: check open month checkout %s: %w", c.PromptID, err)
	case confirmed.InvoiceVoided():
		return nil
	default:
		return ErrPaymentInProgress // paid, or being settled
	}
	if c.Status == StatusPending {
		st, err := s.sessions.GetSession(ctx, c.SessionRef())
		if err != nil {
			return fmt.Errorf("billing: read open month checkout %s: %w", c.PromptID, err)
		}
		if st.Status == "processing" || st.Status == "completed" {
			return ErrPaymentInProgress
		}
	}
	if c.BillingInvoiceID == "" {
		return nil
	}
	err = s.invoices.VoidInvoice(ctx, c.BillingInvoiceID)
	if connect.CodeOf(err) == connect.CodeFailedPrecondition {
		return ErrPaymentInProgress // paid since it was checked
	}
	if err != nil && connect.CodeOf(err) != connect.CodeNotFound {
		return fmt.Errorf("billing: void replaced month %s: %w", c.PromptID, err)
	}
	return nil
}

// closeSubscription closes an open subscription checkout. Only
// a subscription billing still holds as PENDING (never paid) is cancelled;
// a paid one, one whose subscription is ACTIVE, or one that turns out paid
// meanwhile, is left to be confirmed (ErrPaymentInProgress) and no second
// checkout is started. Otherwise its billing subscription is cancelled
// (voiding its signup invoice; one already cancelled or gone counts as
// done).
//
// What can still be paid afterwards:
//   - a mobile money prompt on the phone: billing refuses to cancel while it
//     may be approved, so nothing is replaced yet (ErrPaymentInProgress); an
//     approval after that is receipted and held for a refund;
//   - by card, the provider's page (open for up to 24 hours), or the old pay
//     page in another tab: neither can be closed from here. Billing does not
//     activate a cancelled subscription, so the provider integration cancels
//     the subscription at the provider and refunds the charge.
func (s *SubscriptionCheckout) closeSubscription(ctx context.Context, c Checkout) error {
	confirmed, err := s.collection.ConfirmPayment(ctx, c.PromptID)
	switch {
	case connect.CodeOf(err) == connect.CodeFailedPrecondition, connect.CodeOf(err) == connect.CodeNotFound:
		// Billing answers FailedPrecondition ("checkout session is not
		// completed") for a session nobody has paid, the usual case when a
		// payer switches plan or currency, and NotFound for one checkout no
		// longer has: both are closed like a PENDING one.
		confirmed = ConfirmPaymentResult{}
	case err != nil:
		return fmt.Errorf("billing: check open subscription checkout %s: %w", c.PromptID, err)
	}
	state := subscriptionState(confirmed.SubscriptionState)
	if confirmed.Paid || state == BillingStateActive {
		return ErrPaymentInProgress
	}
	if subID := firstNonEmpty(c.BillingSubscriptionID, confirmed.SubscriptionID); subID != "" &&
		(state == "" || state == BillingStatePending) {
		cancelled, err := s.collection.CancelSubscription(ctx, subID)
		if connect.CodeOf(err) == connect.CodeFailedPrecondition {
			// Billing could not close the open checkout: a payment is in
			// flight (the mobile money prompt is on the payer's phone).
			// Billing answers an already cancelled subscription with
			// success, so this is never "done" here: the payer retries
			// once that payment resolves.
			return ErrPaymentInProgress
		}
		if !CancelDone(err) {
			return fmt.Errorf("billing: cancel replaced subscription %s: %w", subID, err)
		}
		if err == nil && subscriptionState(cancelled.SubscriptionState) == BillingStateActive {
			// Paid between the check and the cancel: billing only marked
			// it to end at its period end. Keep it; operators must clear
			// the end flag.
			util.Log(ctx).WithField("subscription_id", subID).WithField("prompt_id", c.PromptID).
				Error("billing: replaced subscription was paid meanwhile and is now set to end at its period end")
			return ErrPaymentInProgress
		}
	}
	return nil
}

// subscriptionState is a billing subscription state in short form
// ("SUBSCRIPTION_STATE_ACTIVE" and "active" read as ACTIVE).
func subscriptionState(raw string) string {
	st := strings.ToUpper(strings.TrimSpace(raw))
	st = strings.TrimPrefix(st, "SUBSCRIPTION_STATE_")
	return strings.TrimPrefix(st, "SUBSCRIPTION_")
}

// StartsDirect reports whether a checkout result is one whose payment the
// hosted checkout may start at once (SessionStarter): a monthly plan's
// checkout sent to the hosted page, fresh or reopened. Only these: a
// candidate has at most one open plan checkout (reusePending), so a double
// tap or a second tab starts the same session, which checkout starts once.
// One-time purchases open a new session per tap, so starting them could
// prompt the payer twice; they keep the page.
func StartsDirect(res CheckoutResult) bool {
	return res.Status == StatusRedirect && res.Route == RouteCheckout &&
		res.SinglePayable && strings.TrimSpace(res.RedirectURL) != ""
}
