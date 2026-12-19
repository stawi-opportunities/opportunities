package billing

import "context"

// Status is the checkout lifecycle the UI understands.
type Status string

const (
	// StatusRedirect — hosted checkout page ready; SPA navigates to RedirectURL.
	StatusRedirect Status = "redirect"
	// StatusPending — URL not ready yet, or payment in flight. SPA polls status.
	StatusPending Status = "pending"
	// StatusPaid — provider confirmed success (activate subscription).
	StatusPaid Status = "paid"
	// StatusFailed — provider reported failure / cancel.
	StatusFailed Status = "failed"
	// StatusRefunded — a paid checkout whose money was given back (an
	// operator recorded the refund; see Store.MarkRefunded). Whatever it
	// bought is withdrawn.
	StatusRefunded Status = "refunded"
)

// Route labels how a checkout is collected. Opportunities always sends the
// payer to the hosted checkout page (pay.stawi.org), which offers the
// payment methods; the label names no provider.
type Route string

const (
	// RouteCheckout is the route every new checkout carries.
	RouteCheckout Route = "CHECKOUT"
	// RouteFlutterwave is the label older stored checkouts carry. It is read,
	// never written: Flutterwave is retired.
	RouteFlutterwave Route = "FLUTTERWAVE"
)

// CheckoutRequest is the input to start a hosted checkout.
type CheckoutRequest struct {
	// CandidateID is the opportunities candidate row / JWT subject used in the ledger.
	CandidateID string
	// ProfileID is JWT sub (platform profile id). Checkout uses ONLY
	// profile-attached identity contacts via ProfileService.GetById —
	// never CV standalone contact_ids.
	// properties.au_name = display name. Empty → fall back to CandidateID.
	ProfileID string
	Plan      Plan
	// Country is the payer's (ISO 3166-1 alpha-2, the edge's CF-IPCountry),
	// kept with the payment.
	Country string
	// Price is what to charge (ChoosePayerPrice). It is settled before the
	// checkout is opened and never worked out again for it. The zero Price
	// is the plan's price in US dollars.
	Price Price
	Email string
	Phone string
	// PurchaseKey, when set, makes opening the same purchase twice at once
	// (a double tap) open one checkout: see monthKey.
	PurchaseKey string
}

// price is the price to charge.
func (r CheckoutRequest) price() Price {
	if r.Price.Currency == "" {
		return usdPrice(r.Plan)
	}
	return r.Price
}

// CheckoutResult is the outcome of starting a payment.
type CheckoutResult struct {
	Status         Status
	Route          Route
	PromptID       string
	SubscriptionID string
	// RedirectURL is the hosted checkout page (StatusRedirect).
	RedirectURL string
	Error       string
	// Kind is KindSubscription when the checkout started a billing
	// subscription (SubscriptionID is then billing's subscription id), and
	// KindInvoice when it pays a billing invoice of a one-time purchase.
	Kind string
	// BillingInvoiceID is the signup invoice of a subscription checkout,
	// or the invoice of a one-time purchase (KindInvoice).
	BillingInvoiceID string
	// BillingSessionRef is billing's checkout session of a one-time
	// purchase (KindInvoice); PromptID stays the purchase id.
	BillingSessionRef string
	// AmountMinor and Currency are what the payer is charged (hundredths of
	// the currency unit); the ledger records them.
	AmountMinor int64
	Currency    string
	// SinglePayable marks a checkout that is the candidate's only payable
	// one, so its payment may be started at once (StartsDirect).
	SinglePayable bool
}

// StatusResult is the outcome of polling a payment.
type StatusResult struct {
	Status         Status
	RedirectURL    string
	SubscriptionID string
	Error          string
}

// Gateway abstracts the payment provider.
type Gateway interface {
	CreateCheckout(ctx context.Context, req CheckoutRequest) (CheckoutResult, error)
	CheckoutStatus(ctx context.Context, promptID string) (StatusResult, error)
}
