package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pitabwire/util"
)

// SubscriptionCheckout starts monthly seeker plans in service-billing:
// CollectionService.StartSubscription creates the (pending) subscription,
// its signup invoice and the hosted checkout session the payer is sent to.
type SubscriptionCheckout struct {
	collection CollectionClient
	bindings   PlanBindings
	site       string
	pending    PendingSubscriptions
	now        func() time.Time
}

// PendingSubscriptions finds a candidate's open subscription checkout and
// closes one that is replaced. *Store implements it.
type PendingSubscriptions interface {
	LatestPendingSubscription(ctx context.Context, candidateID, planID string, since time.Time) (Checkout, bool, error)
	ResolveStatus(ctx context.Context, promptID string, status Status, subscriptionID, errMsg string) (Checkout, bool, error)
}

// ErrPaymentInProgress means the candidate's open subscription checkout in
// another currency is already paid: it is being confirmed, so no second
// subscription is started.
var ErrPaymentInProgress = errors.New("billing: an open subscription checkout is already paid")

// WithPending makes Start offer an open checkout of the same candidate and
// plan (created within PendingReuseWindow) again instead of starting a
// second billing subscription, so a double click or a second tab cannot
// lead to two paid subscriptions.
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
	price, err := PriceIn(req.Plan, req.Country, req.Currency)
	if err != nil {
		return CheckoutResult{}, err
	}
	res, reused, err := s.reusePending(ctx, req, price.Currency)
	if err != nil {
		return CheckoutResult{}, err
	}
	if reused {
		return res, nil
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
	}, nil
}

// reusePending returns the candidate's open checkout of the plan in
// currency, if any. An open checkout in another currency (the payer
// switched to card in USD, or back) is closed first, so at most one
// subscription checkout is open: its billing subscription is cancelled and
// its ledger row failed, unless it is already paid (ErrPaymentInProgress).
// A lookup failure is logged and a new checkout is started (the paid
// mirror still refuses a second subscription).
func (s *SubscriptionCheckout) reusePending(ctx context.Context, req CheckoutRequest, currency string) (CheckoutResult, bool, error) {
	if s.pending == nil || strings.TrimSpace(req.CandidateID) == "" {
		return CheckoutResult{}, false, nil
	}
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	log := util.Log(ctx).WithField("candidate_id", req.CandidateID)
	c, ok, err := s.pending.LatestPendingSubscription(ctx, req.CandidateID, string(req.Plan.ID), now.Add(-PendingReuseWindow))
	if err != nil {
		log.WithError(err).Warn("billing: pending subscription lookup failed; starting a new checkout")
		return CheckoutResult{}, false, nil
	}
	if !ok {
		return CheckoutResult{}, false, nil
	}
	if !strings.EqualFold(normCurrency(c.Currency), currency) {
		if err := s.retire(ctx, c); err != nil {
			return CheckoutResult{}, false, err
		}
		log.WithField("prompt_id", c.PromptID).WithField("from", normCurrency(c.Currency)).WithField("to", currency).
			Info("billing: open subscription checkout replaced by one in another currency")
		return CheckoutResult{}, false, nil
	}
	return CheckoutResult{
		Status:           StatusRedirect,
		Route:            RouteCheckout,
		PromptID:         c.PromptID,
		SubscriptionID:   c.BillingSubscriptionID,
		RedirectURL:      c.RedirectURL,
		Kind:             KindSubscription,
		BillingInvoiceID: c.BillingInvoiceID,
		AmountMinor:      c.AmountCents,
		Currency:         normCurrency(c.Currency),
	}, true, nil
}

// retire closes an open subscription checkout that is being replaced: a
// paid one is left to be confirmed (ErrPaymentInProgress); otherwise its
// pending billing subscription is cancelled (voiding its signup invoice)
// and its ledger row is failed.
func (s *SubscriptionCheckout) retire(ctx context.Context, c Checkout) error {
	confirmed, err := s.collection.ConfirmPayment(ctx, c.PromptID)
	if err != nil {
		return fmt.Errorf("billing: check open subscription checkout %s: %w", c.PromptID, err)
	}
	if confirmed.Paid {
		return ErrPaymentInProgress
	}
	if subID := firstNonEmpty(c.BillingSubscriptionID, confirmed.SubscriptionID); subID != "" {
		if _, err := s.collection.CancelSubscription(ctx, subID); err != nil {
			return fmt.Errorf("billing: cancel replaced subscription %s: %w", subID, err)
		}
	}
	if _, _, err := s.pending.ResolveStatus(ctx, c.PromptID, StatusFailed, "", "replaced by a checkout in another currency"); err != nil {
		return fmt.Errorf("billing: close replaced checkout %s: %w", c.PromptID, err)
	}
	return nil
}
