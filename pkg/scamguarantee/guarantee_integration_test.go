//go:build integration

package scamguarantee_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/scamguarantee"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type fakeRefunder struct {
	mu    sync.Mutex
	calls []billing.InvoiceRefundRequest
	fn    func(ctx context.Context, req billing.InvoiceRefundRequest) (billing.InvoiceRefund, error)
}

func (f *fakeRefunder) RefundInvoice(ctx context.Context, req billing.InvoiceRefundRequest) (billing.InvoiceRefund, error) {
	f.mu.Lock()
	f.calls = append(f.calls, req)
	fn := f.fn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return billing.InvoiceRefund{Status: "successful", RefundID: "rf_default", InvoiceID: req.InvoiceID}, nil
}

func (f *fakeRefunder) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeRefunder) request(i int) billing.InvoiceRefundRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[i]
}

type fakeHistory struct {
	mu       sync.Mutex
	invoices []billing.Invoice
	err      error
	calls    int
}

func (f *fakeHistory) CustomerInvoices(context.Context, string, int) ([]billing.Invoice, []billing.PaymentReceipt, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.invoices, nil, f.err
}

func newGuaranteeDB(t *testing.T) *gorm.DB {
	t.Helper()
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	return g
}

func seedScamListing(t *testing.T, g *gorm.DB, slug, canonicalID string, confirmedAt, firstReported time.Time) {
	t.Helper()
	attrs := fmt.Sprintf(`{"moderation":{"removal":{"action":"removed","handled_by":"operator","reason":"flag_resolved_hide: confirmed scam","handled_at":"%s","first_reported_at":"%s"}}}`,
		confirmedAt.UTC().Format(time.RFC3339), firstReported.UTC().Format(time.RFC3339))
	require.NoError(t, g.Exec(`INSERT INTO opportunities
		(canonical_id, slug, kind, title, apply_url, status, hidden, hidden_reason, attributes,
		 first_seen_at, last_seen_at, updated_at)
		VALUES (?, ?, 'job', 'Cleaner', 'https://example.test/apply', 'active', true,
		        'flag_resolved_hide: confirmed scam', ?::jsonb, ?, ?, ?)`,
		canonicalID, slug, attrs, confirmedAt, confirmedAt, confirmedAt).Error)
}

func seedCandidate(t *testing.T, g *gorm.DB, id, profileID, plan, subscription, subscriptionID, billingSubID string, periodEnd *time.Time) {
	t.Helper()
	var billingEnd any
	if billingSubID != "" {
		billingEnd = periodEnd
	}
	require.NoError(t, g.Exec(`INSERT INTO candidate_profiles
		(id, profile_id, subscription, plan_id, subscription_id, billing_subscription_id, current_period_end, billing_period_end)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		id, profileID, subscription, plan, subscriptionID, billingSubID, periodEnd, billingEnd).Error)
}

func seedCheckout(t *testing.T, g *gorm.DB, promptID, candidateID, planID, kind, invoiceID, billingSubID string, amount int64, currency string, paidAt time.Time, paidPeriodEnd *time.Time) {
	t.Helper()
	require.NoError(t, g.Exec(`INSERT INTO candidate_checkouts
		(prompt_id, candidate_id, plan_id, route, status, amount_cents, currency, kind,
		 billing_subscription_id, billing_invoice_id, paid_at, paid_period_end)
		VALUES (?, ?, ?, 'CHECKOUT', 'paid', ?, ?, ?, ?, ?, ?, ?)`,
		promptID, candidateID, planID, amount, currency, kind, billingSubID, invoiceID, paidAt, paidPeriodEnd).Error)
}

func seedApplication(t *testing.T, g *gorm.DB, id, seekerID, opportunityID, source string, confirmed bool) {
	t.Helper()
	var status = "submitted"
	if !confirmed {
		status = "new"
	}
	var confirmedAt, submittedAt any
	if confirmed {
		confirmedAt = time.Now().UTC()
		submittedAt = time.Now().UTC()
	}
	require.NoError(t, g.Exec(`INSERT INTO applications
		(application_id, candidate_id, opportunity_id, match_id, status, current_stage, seeker_stage, channel,
		 source, source_ref, job_title, employer_name, job_url, job_source, metadata,
		 submission_confirmed_at, submitted_at)
		VALUES (?, ?, ?, ?, ?, 'applied', 'applied', 'online', ?, '', '', '', '', '', '{}'::jsonb, ?, ?)`,
		id, seekerID, opportunityID, "manual_"+id, status, source, confirmedAt, submittedAt).Error)
}

func newService(g *gorm.DB, refunder billing.InvoiceRefunder, history billing.InvoiceHistory, now func() time.Time) *scamguarantee.Service {
	svc := scamguarantee.NewService(func(context.Context, bool) *gorm.DB { return g }, refunder, history)
	svc.Now = now
	return svc
}

func TestProcessListing_RefundsQualifyingApplicantOnceAndRecordsHandling(t *testing.T) {
	g := newGuaranteeDB(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	seedScamListing(t, g, "scam-1", "can_1", now.Add(-30*time.Minute), now.Add(-2*time.Hour))
	periodEnd := now.AddDate(0, 0, 10)
	seedCandidate(t, g, "cand_1", "seeker_1", "managed", "paid", "", "sub_1", &periodEnd)
	seedCheckout(t, g, "chk_1", "cand_1", "managed", billing.KindSubscription, "inv_1", "sub_1", 9700, "USD", now.Add(-5*24*time.Hour), &periodEnd)
	seedApplication(t, g, "app_1", "seeker_1", "can_1", "external", true)

	refunder := &fakeRefunder{fn: func(_ context.Context, req billing.InvoiceRefundRequest) (billing.InvoiceRefund, error) {
		return billing.InvoiceRefund{
			Status: "successful", RefundID: "rf_1", InvoiceID: req.InvoiceID,
			CreditNoteID: "cn_1", CreditNoteNumber: "CRN-1", AmountMinor: 9700, Currency: "USD",
		}, nil
	}}
	svc := newService(g, refunder, nil, func() time.Time { return now })

	first, err := svc.ProcessListing(t.Context(), "scam-1")
	require.NoError(t, err)
	require.Equal(t, 1, first.CasesCreated)
	require.Equal(t, 1, first.CasesProcessed)
	require.Equal(t, 1, first.Refunded)
	require.Equal(t, 1, refunder.count())

	second, err := svc.ProcessListing(t.Context(), "scam-1")
	require.NoError(t, err)
	require.Zero(t, second.CasesCreated, "repeated confirmation creates no second case")
	require.Zero(t, second.CasesProcessed, "repeated confirmation processes nothing")
	require.Equal(t, 1, refunder.count(), "repeated confirmation never double-refunds")

	req := refunder.request(0)
	require.Equal(t, "inv_1", req.InvoiceID)
	require.Equal(t, "Scam-job guarantee refund for confirmed scam listing scam-1", req.Description)
	require.Contains(t, req.Reference, "scam_guarantee:refund:")

	cases, err := svc.ListCases(t.Context(), scamguarantee.CaseFilter{})
	require.NoError(t, err)
	require.Len(t, cases, 1)
	c := cases[0]
	require.Equal(t, scamguarantee.StatusRefunded, c.Status)
	require.Equal(t, "scam-1", c.ListingSlug)
	require.Equal(t, "can_1", c.ListingCanonicalID)
	require.Equal(t, "seeker_1", c.SeekerID)
	require.Equal(t, "cand_1", c.CandidateProfileID)
	require.Equal(t, "app_1", c.ApplicationID)
	require.Equal(t, "chk_1", c.PaymentRef)
	require.Equal(t, "inv_1", c.BillingInvoiceID)
	require.Equal(t, "rf_1", c.RefundID)
	require.Equal(t, "cn_1", c.CreditNoteID)
	require.Equal(t, "CRN-1", c.CreditNoteNumber)
	require.Equal(t, req.Reference, c.RefundReference)
	require.Contains(t, c.IdempotencyKey, "scam_guarantee:case:can_1:app_1")
	require.NotEmpty(t, c.Reason)
	require.NotNil(t, c.HandlingSeconds)
	require.EqualValues(t, 1800, *c.HandlingSeconds)
	require.True(t, now.Equal(*c.CompletedAt))

	m, err := svc.Metrics(t.Context(), now.Add(-24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, m.Total)
	require.Equal(t, 1, m.Refunded)
	require.Equal(t, 1, m.WithHandlingTime)
	require.EqualValues(t, 1800, m.MaxHandlingSeconds)
	require.InDelta(t, 1800, m.AvgHandlingSeconds, 0.01)
}

func TestProcessListing_ConcurrentConfirmationsRefundOnce(t *testing.T) {
	g := newGuaranteeDB(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	seedScamListing(t, g, "scam-race", "can_race", now.Add(-10*time.Minute), now.Add(-time.Hour))
	periodEnd := now.AddDate(0, 0, 10)
	seedCandidate(t, g, "cand_race", "seeker_race", "starter", "paid", "chk_race", "", &periodEnd)
	seedCheckout(t, g, "chk_race", "cand_race", "starter", billing.KindInvoice, "inv_race", "", 1100, "USD", now.Add(-time.Hour), nil)
	seedApplication(t, g, "app_race", "seeker_race", "can_race", "external", true)

	refunder := &fakeRefunder{}
	svc := newService(g, refunder, nil, func() time.Time { return now })
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = svc.ProcessListing(context.Background(), "scam-race")
		}()
	}
	wg.Wait()
	require.Equal(t, 1, refunder.count())
	cases, err := svc.ListCases(t.Context(), scamguarantee.CaseFilter{})
	require.NoError(t, err)
	require.Len(t, cases, 1)
	require.Equal(t, scamguarantee.StatusRefunded, cases[0].Status)
}

func TestProcessListing_QueuedRefundIsRecheckedAndCompletedBySweep(t *testing.T) {
	g := newGuaranteeDB(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	seedScamListing(t, g, "scam-queue", "can_queue", now.Add(-20*time.Minute), now.Add(-2*time.Hour))
	periodEnd := now.AddDate(0, 0, 10)
	seedCandidate(t, g, "cand_q", "seeker_q", "managed", "paid", "chk_q", "", &periodEnd)
	seedCheckout(t, g, "chk_q", "cand_q", "managed", billing.KindInvoice, "inv_q", "", 9700, "USD", now.Add(-time.Hour), nil)
	seedApplication(t, g, "app_q", "seeker_q", "can_queue", "external", true)

	refunder := &fakeRefunder{}
	refunder.fn = func(_ context.Context, req billing.InvoiceRefundRequest) (billing.InvoiceRefund, error) {
		if refunder.count() == 1 {
			return billing.InvoiceRefund{Status: "queued", RefundID: "rf_q", InvoiceID: req.InvoiceID}, nil
		}
		return billing.InvoiceRefund{Status: "successful", RefundID: "rf_q", InvoiceID: req.InvoiceID, CreditNoteID: "cn_q"}, nil
	}
	clock := now
	svc := newService(g, refunder, nil, func() time.Time { return clock })

	res, err := svc.ProcessListing(t.Context(), "scam-queue")
	require.NoError(t, err)
	require.Equal(t, 1, res.Queued)
	require.Equal(t, 1, refunder.count())

	cases, err := svc.ListCases(t.Context(), scamguarantee.CaseFilter{})
	require.NoError(t, err)
	require.Len(t, cases, 1)
	require.Equal(t, scamguarantee.StatusRefundQueued, cases[0].Status)
	require.NotNil(t, cases[0].RequestedAt)
	require.Nil(t, cases[0].CompletedAt)
	require.Equal(t, "rf_q", cases[0].RefundID)
	firstRef := cases[0].RefundReference

	// Before the recheck delay the sweep does not call billing again.
	clock = now.Add(5 * time.Minute)
	_, err = svc.Sweep(t.Context(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, refunder.count())

	// After the delay a sweep rechecks the same reference; only SUCCESSFUL
	// marks the case refunded.
	clock = now.Add(16 * time.Minute)
	res, err = svc.Sweep(t.Context(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, res.Refunded)
	require.Equal(t, 2, refunder.count())
	require.Equal(t, firstRef, refunder.request(1).Reference, "recheck reuses the idempotency reference")
	require.Equal(t, firstRef, refunder.request(0).Reference)

	cases, err = svc.ListCases(t.Context(), scamguarantee.CaseFilter{})
	require.NoError(t, err)
	require.Len(t, cases, 1)
	require.Equal(t, scamguarantee.StatusRefunded, cases[0].Status)
	require.Equal(t, "cn_q", cases[0].CreditNoteID)
	require.NotNil(t, cases[0].CompletedAt)
	require.EqualValues(t, 2160, *cases[0].HandlingSeconds)
}

func TestProcessListing_IgnoresNonApplicantsAndNoPaymentWithoutCallingBilling(t *testing.T) {
	g := newGuaranteeDB(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	seedScamListing(t, g, "scam-3", "can_3", now.Add(-15*time.Minute), now.Add(-time.Hour))
	periodEnd := now.AddDate(0, 0, 15)

	// Paid candidate with only an opened (unconfirmed) application: not an applicant.
	seedCandidate(t, g, "cand_opened", "seeker_opened", "starter", "paid", "chk_opened", "", &periodEnd)
	seedCheckout(t, g, "chk_opened", "cand_opened", "starter", billing.KindInvoice, "inv_opened", "", 1100, "USD", now.Add(-time.Hour), nil)
	seedApplication(t, g, "app_opened", "seeker_opened", "can_3", "external", false)

	// Free seeker with a confirmed application: applicant, no payment.
	seedCandidate(t, g, "cand_free", "seeker_free", "", "free", "", "", nil)
	seedApplication(t, g, "app_free", "seeker_free", "can_3", "external", true)

	// Paid seeker with a confirmed application but no checkout/payment row.
	seedCandidate(t, g, "cand_nopay", "seeker_nopay", "starter", "paid", "", "", &periodEnd)
	seedApplication(t, g, "app_nopay", "seeker_nopay", "can_3", "external", true)

	// Paid seeker with no application to this listing.
	seedCandidate(t, g, "cand_bystander", "seeker_bystander", "managed", "paid", "chk_bystander", "", &periodEnd)
	seedCheckout(t, g, "chk_bystander", "cand_bystander", "managed", billing.KindInvoice, "inv_bystander", "", 9700, "USD", now.Add(-time.Hour), nil)

	// Confirmed application to a different listing / non-Stawi catalogue id.
	seedApplication(t, g, "app_other", "seeker_bystander", "external:other", "external", true)

	refunder := &fakeRefunder{}
	svc := newService(g, refunder, nil, func() time.Time { return now })
	res, err := svc.ProcessListing(t.Context(), "scam-3")
	require.NoError(t, err)
	require.Equal(t, 2, res.CasesCreated)
	require.Equal(t, 2, res.NoPayment)
	require.Zero(t, res.Failures)
	require.Zero(t, refunder.count(), "no qualifying applicant/payment means no billing call")

	cases, err := svc.ListCases(t.Context(), scamguarantee.CaseFilter{})
	require.NoError(t, err)
	require.Len(t, cases, 2)
	for _, c := range cases {
		require.Equal(t, scamguarantee.StatusNoPayment, c.Status)
		require.NotNil(t, c.HandlingSeconds)
		require.NotEqual(t, "seeker_opened", c.SeekerID)
		require.NotEqual(t, "seeker_bystander", c.SeekerID)
	}
}

func TestProcessListing_RevokedDecisionNeverRefundsPendingCase(t *testing.T) {
	g := newGuaranteeDB(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	seedScamListing(t, g, "scam-revoke", "can_revoke", now.Add(-10*time.Minute), now.Add(-time.Hour))
	periodEnd := now.AddDate(0, 0, 10)
	seedCandidate(t, g, "cand_r", "seeker_r", "managed", "paid", "chk_r", "", &periodEnd)
	seedCheckout(t, g, "chk_r", "cand_r", "managed", billing.KindInvoice, "inv_r", "", 9700, "USD", now.Add(-time.Hour), nil)
	seedApplication(t, g, "app_r", "seeker_r", "can_revoke", "external", true)

	refunder := &fakeRefunder{}
	svc := newService(g, refunder, nil, func() time.Time { return now })
	// API-style confirmation records a pending case without refunding.
	rec, err := svc.RecordConfirmed(t.Context(), "scam-revoke")
	require.NoError(t, err)
	require.Equal(t, 1, rec.CasesCreated)
	require.Zero(t, refunder.count())

	// Moderator retracts the scam decision (unhide).
	require.NoError(t, g.Exec(`UPDATE opportunities SET hidden = false, hidden_reason = NULL, updated_at = ? WHERE slug = ?`,
		now.Add(time.Minute), "scam-revoke").Error)

	clock := now.Add(2 * time.Minute)
	svc.Now = func() time.Time { return clock }
	res, err := svc.Sweep(t.Context(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, res.Revoked)
	require.Zero(t, refunder.count(), "a retracted scam decision must not refund")

	cases, err := svc.ListCases(t.Context(), scamguarantee.CaseFilter{})
	require.NoError(t, err)
	require.Len(t, cases, 1)
	require.Equal(t, scamguarantee.StatusRevoked, cases[0].Status)
	require.NotNil(t, cases[0].CompletedAt)
	require.NotNil(t, cases[0].HandlingSeconds)

	// Re-confirming the same listing later does not resurrect the revoked
	// case or refund it.
	clock = now.Add(10 * time.Minute)
	require.NoError(t, g.Exec(`UPDATE opportunities SET hidden = true, hidden_reason = 'moderation: scam classifier (score=95; fee)', updated_at = ? WHERE slug = ?`,
		clock, "scam-revoke").Error)
	res, err = svc.ProcessListing(t.Context(), "scam-revoke")
	require.NoError(t, err)
	require.Zero(t, res.CasesCreated)
	require.Zero(t, res.CasesProcessed)
	require.Zero(t, refunder.count())
}

func TestProcessListing_CoveredByExistingRefundForSameMonthAndAutoRenewHistory(t *testing.T) {
	g := newGuaranteeDB(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	seedScamListing(t, g, "scam-a", "can_a", now.Add(-10*time.Minute), now.Add(-time.Hour))
	seedScamListing(t, g, "scam-b", "can_b", now.Add(-10*time.Minute), now.Add(-time.Hour))
	periodEnd := now.AddDate(0, 0, 10)
	seedCandidate(t, g, "cand_c", "seeker_c", "managed", "paid", "chk_c", "", &periodEnd)
	seedCheckout(t, g, "chk_c", "cand_c", "managed", billing.KindInvoice, "inv_c", "", 9700, "USD", now.Add(-time.Hour), nil)
	seedApplication(t, g, "app_a", "seeker_c", "can_a", "external", true)
	seedApplication(t, g, "app_b", "seeker_c", "can_b", "external", true)

	refunder := &fakeRefunder{}
	svc := newService(g, refunder, nil, func() time.Time { return now })
	resA, err := svc.ProcessListing(t.Context(), "scam-a")
	require.NoError(t, err)
	require.Equal(t, 1, resA.Refunded)
	require.Equal(t, 1, refunder.count())

	resB, err := svc.ProcessListing(t.Context(), "scam-b")
	require.NoError(t, err)
	require.Equal(t, 1, resB.Covered)
	require.Equal(t, 1, refunder.count(), "same seeker/month invoice is refunded once")

	// Auto-renewed subscription with no current checkout row: locate the
	// current paid invoice through billing invoice history.
	seedScamListing(t, g, "scam-auto", "can_auto", now.Add(-10*time.Minute), now.Add(-time.Hour))
	seedCandidate(t, g, "cand_auto", "seeker_auto", "starter", "paid", "", "sub_auto", &periodEnd)
	// Old ledger row from a previous month must not be picked as this month's payment.
	seedCheckout(t, g, "chk_old", "cand_auto", "starter", billing.KindSubscription, "inv_old", "sub_auto", 1100, "USD", now.AddDate(0, -3, 0), nil)
	seedApplication(t, g, "app_auto", "seeker_auto", "can_auto", "external", true)
	history := &fakeHistory{invoices: []billing.Invoice{
		{ID: "inv_auto_current", State: billing.InvoiceStatePaid, SubscriptionID: "sub_auto", Currency: "USD", TotalMinor: 1100, PaidAt: now.AddDate(0, 0, -4)},
		{ID: "inv_old", State: billing.InvoiceStatePaid, SubscriptionID: "sub_auto", Currency: "USD", TotalMinor: 1100, PaidAt: now.AddDate(0, -3, 0)},
	}}
	refunder2 := &fakeRefunder{}
	svc2 := newService(g, refunder2, history, func() time.Time { return now })
	resAuto, err := svc2.ProcessListing(t.Context(), "scam-auto")
	require.NoError(t, err)
	require.Equal(t, 1, resAuto.Refunded)
	require.Equal(t, "inv_auto_current", refunder2.request(0).InvoiceID)
	require.GreaterOrEqual(t, history.calls, 1)
}

func TestProcessListing_TransientErrorRetriesThenSucceeds(t *testing.T) {
	g := newGuaranteeDB(t)
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	seedScamListing(t, g, "scam-retry", "can_retry", now.Add(-10*time.Minute), now.Add(-time.Hour))
	periodEnd := now.AddDate(0, 0, 10)
	seedCandidate(t, g, "cand_t", "seeker_t", "managed", "paid", "chk_t", "", &periodEnd)
	seedCheckout(t, g, "chk_t", "cand_t", "managed", billing.KindInvoice, "inv_t", "", 9700, "USD", now.Add(-time.Hour), nil)
	seedApplication(t, g, "app_t", "seeker_t", "can_retry", "external", true)

	refunder := &fakeRefunder{}
	refunder.fn = func(_ context.Context, req billing.InvoiceRefundRequest) (billing.InvoiceRefund, error) {
		if refunder.count() == 1 {
			return billing.InvoiceRefund{}, errors.New("billing temporarily unavailable")
		}
		return billing.InvoiceRefund{Status: "successful", RefundID: "rf_t", InvoiceID: req.InvoiceID}, nil
	}
	clock := now
	svc := newService(g, refunder, nil, func() time.Time { return clock })

	res, err := svc.ProcessListing(t.Context(), "scam-retry")
	require.NoError(t, err)
	require.Equal(t, 1, res.CasesProcessed)
	require.Equal(t, 1, refunder.count())
	cases, err := svc.ListCases(t.Context(), scamguarantee.CaseFilter{})
	require.NoError(t, err)
	require.Len(t, cases, 1)
	require.Equal(t, scamguarantee.StatusPending, cases[0].Status)
	require.Equal(t, 1, cases[0].Attempts)
	require.Contains(t, cases[0].LastError, "temporarily unavailable")
	require.NotNil(t, cases[0].NextAttemptAt)

	clock = now.Add(2 * time.Minute)
	res, err = svc.Sweep(t.Context(), 10)
	require.NoError(t, err)
	require.Equal(t, 1, res.Refunded)
	require.Equal(t, 2, refunder.count())
	require.Equal(t, refunder.request(0).Reference, refunder.request(1).Reference)
}
