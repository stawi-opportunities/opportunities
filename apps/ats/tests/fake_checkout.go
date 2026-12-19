package tests

import (
	"context"
	"fmt"
	"sync"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// FakeCheckout stands in for the hosted checkout (service-payment's
// pay.stawi.org, an external platform service): CreateCheckout opens a
// session and records it; CheckoutStatus answers what the test set with
// Pay or Fail (pending until then).
type FakeCheckout struct {
	mu       sync.Mutex
	n        int
	Sessions []billing.CheckoutRequest
	status   map[string]billing.Status
	refunds  map[string]string
	// Down makes every call fail (the checkout is unreachable).
	Down bool
	// OnCreate, when set, runs before a session is opened: it can hold the
	// request, or fail it.
	OnCreate func(ctx context.Context) error
}

// CreateCheckout opens a session for req.
func (f *FakeCheckout) CreateCheckout(ctx context.Context, req billing.CheckoutRequest) (billing.CheckoutResult, error) {
	if f.OnCreate != nil {
		if err := f.OnCreate(ctx); err != nil {
			return billing.CheckoutResult{}, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Down {
		return billing.CheckoutResult{}, fmt.Errorf("checkout unreachable")
	}
	f.n++
	id := fmt.Sprintf("chk_test_%d_%s", f.n, util.IDString())
	f.Sessions = append(f.Sessions, req)
	return billing.CheckoutResult{
		Status: billing.StatusRedirect, Route: billing.RouteCheckout, PromptID: id,
		RedirectURL: "https://pay.stawi.test/c/" + id,
	}, nil
}

// CheckoutStatus is the session's status as the test set it.
func (f *FakeCheckout) CheckoutStatus(_ context.Context, promptID string) (billing.StatusResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Down {
		return billing.StatusResult{}, fmt.Errorf("checkout unreachable")
	}
	st, ok := f.status[promptID]
	if !ok {
		st = billing.StatusPending
	}
	return billing.StatusResult{Status: st}, nil
}

// Pay marks promptID paid at the provider.
func (f *FakeCheckout) Pay(promptID string) { f.set(promptID, billing.StatusPaid) }

// Fail marks promptID failed at the provider.
func (f *FakeCheckout) Fail(promptID string) { f.set(promptID, billing.StatusFailed) }

func (f *FakeCheckout) set(promptID string, st billing.Status) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status == nil {
		f.status = map[string]billing.Status{}
	}
	f.status[promptID] = st
}

// Last is the most recent session opened.
func (f *FakeCheckout) Last() billing.CheckoutRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Sessions[len(f.Sessions)-1]
}

// Refund records a refund (billing.RefundFull or RefundPartial) on
// promptID's payment, as the checkout reports it.
func (f *FakeCheckout) Refund(promptID, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.refunds == nil {
		f.refunds = map[string]string{}
	}
	f.refunds[promptID] = state
}

// CheckoutRefund reports the refund the test recorded (none by default).
func (f *FakeCheckout) CheckoutRefund(_ context.Context, promptID string) (billing.RefundStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Down {
		return billing.RefundStatus{}, fmt.Errorf("checkout unreachable")
	}
	return billing.RefundStatus{State: f.refunds[promptID], Currency: "USD"}, nil
}

// Opened is how many checkout sessions were opened.
func (f *FakeCheckout) Opened() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.Sessions)
}
