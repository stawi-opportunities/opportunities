package billing

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Refund states the hosted checkout reports for a completed session's
// payment (GET /internal/v1/sessions?order_ref=…&include=refunds).
const (
	RefundNone    = ""
	RefundPartial = "partial"
	RefundFull    = "full"
)

// RefundStatus is what was refunded on a checkout's payment.
type RefundStatus struct {
	// State is RefundNone, RefundPartial or RefundFull.
	State    string
	Amount   string
	Currency string
}

// RefundReader reads the refund on a checkout's payment. The production
// gateway implements it when its checkout client does; callers type-assert
// and skip refund checks when it does not.
type RefundReader interface {
	CheckoutRefund(ctx context.Context, promptID string) (RefundStatus, error)
}

// SessionRefundReader is a checkout client that can report refunds.
type SessionRefundReader interface {
	GetSessionRefund(ctx context.Context, orderRef string) (RefundStatus, error)
}

// ErrRefundsUnsupported: the gateway's checkout client reports no refunds.
var ErrRefundsUnsupported = errors.New("billing: checkout reports no refunds")

// CheckoutRefund implements RefundReader through the checkout client.
func (g *paymentGateway) CheckoutRefund(ctx context.Context, promptID string) (RefundStatus, error) {
	r, ok := g.checkout.(SessionRefundReader)
	if !ok || r == nil {
		return RefundStatus{}, ErrRefundsUnsupported
	}
	return r.GetSessionRefund(ctx, promptID)
}

// GetSessionRefund reads the refund on the session of a product order_ref
// (chk_*): the checkout service answers refund_state partial|full (empty:
// nothing refunded), refunded_amount and refund_currency.
func (c *HTTPCheckoutClient) GetSessionRefund(ctx context.Context, orderRef string) (RefundStatus, error) {
	if c == nil || c.BaseURL == "" {
		return RefundStatus{}, fmt.Errorf("checkout client not configured")
	}
	id := strings.TrimSpace(orderRef)
	if id == "" {
		return RefundStatus{}, fmt.Errorf("checkout: empty order ref")
	}
	var resp struct {
		Ref            string `json:"ref"`
		RefundState    string `json:"refund_state"`
		RefundedAmount string `json:"refunded_amount"`
		RefundCurrency string `json:"refund_currency"`
		Error          string `json:"error"`
	}
	path := "/internal/v1/sessions?order_ref=" + url.QueryEscape(id) + "&include=refunds"
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return RefundStatus{}, err
	}
	if resp.Error != "" {
		return RefundStatus{}, fmt.Errorf("checkout: %s", resp.Error)
	}
	if resp.Ref == "" {
		return RefundStatus{}, fmt.Errorf("checkout: session not found")
	}
	state := strings.ToLower(strings.TrimSpace(resp.RefundState))
	switch state {
	case RefundNone, RefundPartial, RefundFull:
	default:
		return RefundStatus{}, fmt.Errorf("checkout: unknown refund state %q", resp.RefundState)
	}
	return RefundStatus{State: state, Amount: resp.RefundedAmount, Currency: resp.RefundCurrency}, nil
}

// ListPaidSince returns paid checkouts paid at or after since, newest
// first, up to limit: the window a refund sweep checks.
func (s *Store) ListPaidSince(ctx context.Context, since time.Time, limit int) ([]Checkout, error) {
	if limit <= 0 {
		limit = 200
	}
	const q = `
SELECT prompt_id, candidate_id, plan_id, route, status, subscription_id,
       amount_cents, currency, country, redirect_url, error, created_at, updated_at,
       activated_at, paid_at
FROM candidate_checkouts
WHERE status = 'paid' AND paid_at >= $1
ORDER BY paid_at DESC
LIMIT $2
`
	rows, err := s.db.QueryContext(ctx, q, since, limit)
	if err != nil {
		return nil, fmt.Errorf("billing: list paid since: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Checkout
	for rows.Next() {
		c, scanErr := scanRow(rows)
		if scanErr != nil {
			return nil, fmt.Errorf("billing: scan paid checkout: %w", scanErr)
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("billing: list paid since rows: %w", err)
	}
	return out, nil
}
