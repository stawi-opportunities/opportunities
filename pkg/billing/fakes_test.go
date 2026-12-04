package billing_test

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// fakeCollection records CollectionService calls.
type fakeCollection struct {
	mu         sync.Mutex
	starts     []billing.StartSubscriptionRequest
	startRes   billing.StartSubscriptionResult
	startErr   error
	confirms   []string
	confirm    billing.ConfirmPaymentResult
	confirmErr error
	cancels    []string
	cancelErr  error
	// cancelState is the state CancelSubscription reports (default ACTIVE:
	// a soft cancel at period end).
	cancelState string
	collects    []billing.CollectPaymentRequest
	collect     billing.StartSubscriptionResult
	collectErr  error
}

func (f *fakeCollection) StartSubscription(_ context.Context, in billing.StartSubscriptionRequest) (billing.StartSubscriptionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.starts = append(f.starts, in)
	return f.startRes, f.startErr
}

func (f *fakeCollection) ConfirmPayment(_ context.Context, ref string) (billing.ConfirmPaymentResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirms = append(f.confirms, ref)
	return f.confirm, f.confirmErr
}

func (f *fakeCollection) CancelSubscription(_ context.Context, id string) (billing.CancelSubscriptionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels = append(f.cancels, id)
	state := f.cancelState
	if state == "" {
		state = "ACTIVE"
	}
	return billing.CancelSubscriptionResult{SubscriptionID: id, SubscriptionState: state}, f.cancelErr
}

func (f *fakeCollection) CollectPayment(_ context.Context, in billing.CollectPaymentRequest) (billing.StartSubscriptionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.collects = append(f.collects, in)
	return f.collect, f.collectErr
}

// fakeMirror keeps receipts and records changes in memory.
type fakeMirror struct {
	mu       sync.Mutex
	receipts map[string]bool
	changes  []billing.SubscriptionChange
	applyErr error
	released []string
	// refunds records ApplySubscriptionRefund calls; refundErr fails them;
	// refundedInvoices makes them once per invoice; unknownSubs have no
	// candidate.
	refunds          []billing.SubscriptionRefund
	refundErr        error
	refundedInvoices map[string]bool
	unknownSubs      map[string]bool
}

func newFakeMirror() *fakeMirror {
	return &fakeMirror{receipts: map[string]bool{}, refundedInvoices: map[string]bool{}, unknownSubs: map[string]bool{}}
}

func (m *fakeMirror) ApplySubscriptionChange(_ context.Context, ch billing.SubscriptionChange) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.applyErr != nil {
		return false, m.applyErr
	}
	if ch.Receipt.Key != "" {
		if m.receipts[ch.Receipt.Key] {
			return false, nil
		}
		m.receipts[ch.Receipt.Key] = true
	}
	m.changes = append(m.changes, ch)
	return true, nil
}

func (m *fakeMirror) ClaimReceipt(_ context.Context, r billing.Receipt) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.receipts[r.Key] {
		return false, nil
	}
	m.receipts[r.Key] = true
	return true, nil
}

func (m *fakeMirror) ReleaseReceipt(_ context.Context, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.receipts, key)
	m.released = append(m.released, key)
	return nil
}

func (m *fakeMirror) HasReceipt(_ context.Context, key string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.receipts[key], nil
}

func (m *fakeMirror) ListBillingSubscribers(context.Context, int) ([]billing.BillingSubscriber, error) {
	return nil, nil
}

func (m *fakeMirror) TouchBillingSynced(context.Context, string) error { return nil }

func (m *fakeMirror) MarkBillingNotFound(context.Context, string, string) (time.Time, error) {
	return time.Now(), nil
}

func (m *fakeMirror) ApplyFullRefund(context.Context, string) (billing.RefundOutcome, error) {
	return billing.RefundOutcome{}, errors.New("not used")
}

func (m *fakeMirror) ApplySubscriptionRefund(_ context.Context, rf billing.SubscriptionRefund) (billing.RefundOutcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.refunds = append(m.refunds, rf)
	if m.refundErr != nil {
		return billing.RefundOutcome{}, m.refundErr
	}
	if m.unknownSubs[rf.SubscriptionID] {
		return billing.RefundOutcome{}, billing.ErrCandidateUnknown
	}
	if m.refundedInvoices[rf.InvoiceID] {
		return billing.RefundOutcome{CandidateID: rf.CandidateKey, BillingSubscriptionID: rf.SubscriptionID}, nil
	}
	m.refundedInvoices[rf.InvoiceID] = true
	m.receipts[billing.RefundReceiptKey(rf.SubscriptionID)] = true
	return billing.RefundOutcome{Applied: true, EndedAccess: true, CandidateID: rf.CandidateKey,
		BillingSubscriptionID: rf.SubscriptionID}, nil
}

// memBindings is an in-memory PlanBindings.
type memBindings struct {
	mu   sync.Mutex
	rows []billing.PlanBinding
	// bindingErr fails BindingOf (a database error).
	bindingErr error
}

func (b *memBindings) CurrentBindings(_ context.Context, currency string) ([]billing.PlanBinding, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []billing.PlanBinding
	for _, r := range b.rows {
		if r.Current && r.Currency == currency {
			out = append(out, r)
		}
	}
	return out, nil
}

func (b *memBindings) ReplaceCurrent(_ context.Context, currency string, rows []billing.PlanBinding) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	for i := range b.rows {
		if b.rows[i].Currency == currency {
			b.rows[i].Current = false
		}
	}
	for _, r := range rows {
		r.Current = true
		r.CreatedAt = time.Now()
		b.rows = append(b.rows, r)
	}
	return nil
}

func (b *memBindings) BindingFor(_ context.Context, code, currency string) (billing.PlanBinding, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.rows {
		if r.Current && r.PlanCode == code && r.Currency == currency {
			return r, nil
		}
	}
	return billing.PlanBinding{}, billing.ErrPlanNotBound
}

func (b *memBindings) PlanCodeFor(_ context.Context, id string) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range b.rows {
		if r.BillingPlanID == id {
			return r.PlanCode, nil
		}
	}
	return "", nil
}

func (b *memBindings) BindingOf(_ context.Context, id string) (billing.PlanBinding, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.bindingErr != nil {
		return billing.PlanBinding{}, b.bindingErr
	}
	for _, r := range b.rows {
		if r.BillingPlanID == id {
			return r, nil
		}
	}
	return billing.PlanBinding{}, billing.ErrPlanNotBound
}
