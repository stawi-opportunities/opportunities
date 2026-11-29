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
)

// Route is the collection route label the API returns with a checkout.
type Route string

const (
	// RouteCheckout is the hosted checkout of service-payment (pay.stawi.org);
	// the deployment decides the provider behind it (Fincra).
	RouteCheckout Route = "CHECKOUT"
	// RouteFlutterwave is the label earlier releases returned and stored on
	// ledger rows. Deprecated: still accepted from clients and old rows for
	// one release; nothing returns it any more.
	RouteFlutterwave Route = "FLUTTERWAVE"
)

// NormalizeRoute maps a stored or client-sent label to the current one.
func NormalizeRoute(r Route) Route {
	if r == RouteFlutterwave || r == "" {
		return RouteCheckout
	}
	return r
}

// CheckoutRequest is the input to start a payment.
type CheckoutRequest struct {
	// CandidateID is the opportunities candidate row / JWT subject used in the ledger.
	CandidateID string
	// ProfileID is JWT sub (platform profile id). Checkout uses ONLY
	// profile-attached identity contacts via ProfileService.GetById —
	// never CV standalone contact_ids.
	// properties.au_name = display name. Empty → fall back to CandidateID.
	ProfileID string
	Plan      Plan
	// Country (ISO 3166-1 alpha-2) picks the charge currency (ChargeFor).
	// Currency is the payer's choice among ChargeOptions: "USD" pays by card
	// in USD (the card option where Fincra has no local card), "" the
	// country's default.
	Country  string
	Currency string
	Email    string
	Phone    string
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
	// Amount and Currency are what the payer is charged (ChargeFor).
	Amount   string
	Currency string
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
