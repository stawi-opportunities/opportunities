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

// PendingSubscriptions finds a candidate's open subscription checkout.
// *Store implements it.
type PendingSubscriptions interface {
	LatestPendingSubscription(ctx context.Context, candidateID, planID string, since time.Time) (Checkout, bool, error)
}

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
	if res, ok := s.reusePending(ctx, req, price.Currency); ok {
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
	res, err := s.collection.StartSubscription(ctx, StartSubscriptionRequest{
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
	if res.SessionRef == "" || res.PageURL == "" {
		// A paid plan always has an upfront charge; already_complete would
		// mean billing activated it for free, which the catalog never sells.
		return CheckoutResult{
			Status: StatusFailed, Route: RouteCheckout, SubscriptionID: res.SubscriptionID,
			Error:       "billing returned no checkout page for the subscription",
			AmountMinor: binding.AmountCents, Currency: binding.Currency,
		}, nil
	}
	return CheckoutResult{
		Status:           StatusRedirect,
		Route:            RouteCheckout,
		PromptID:         res.SessionRef,
		SubscriptionID:   res.SubscriptionID,
		RedirectURL:      res.PageURL,
		Kind:             KindSubscription,
		BillingInvoiceID: res.InvoiceID,
		AmountMinor:      binding.AmountCents,
		Currency:         binding.Currency,
	}, nil
}

// reusePending returns the candidate's open checkout of the plan in
// currency, if any. A lookup failure is logged and a new checkout is
// started (the paid mirror still refuses a second subscription).
func (s *SubscriptionCheckout) reusePending(ctx context.Context, req CheckoutRequest, currency string) (CheckoutResult, bool) {
	if s.pending == nil || strings.TrimSpace(req.CandidateID) == "" {
		return CheckoutResult{}, false
	}
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	c, ok, err := s.pending.LatestPendingSubscription(ctx, req.CandidateID, string(req.Plan.ID), now.Add(-PendingReuseWindow))
	if err != nil {
		util.Log(ctx).WithError(err).WithField("candidate_id", req.CandidateID).
			Warn("billing: pending subscription lookup failed; starting a new checkout")
		return CheckoutResult{}, false
	}
	if !ok || !strings.EqualFold(normCurrency(c.Currency), currency) {
		// None open, or open in the other currency (the payer switched to
		// card in USD): a new subscription in the currency asked for.
		return CheckoutResult{}, false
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
	}, true
}
