package v1

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

func TestPaymentHistory_JoinsLedgerWithBillingDocuments(t *testing.T) {
	t.Parallel()
	day := func(d int) time.Time { return time.Date(2026, 12, d, 10, 0, 0, 0, time.UTC) }
	rows := []billing.Checkout{
		// Subscription signup the ledger records; billing settled it.
		{PromptID: "sess_sub", PlanID: "starter", Status: billing.StatusPending, AmountCents: 1000, Currency: "USD",
			CreatedAt: day(1), Kind: billing.KindSubscription, BillingInvoiceID: "inv_sub"},
		// One-time report, invoiced in billing and paid.
		{PromptID: "chk_rep", PlanID: "ats_report", Status: billing.StatusPaid, AmountCents: 26050, Currency: "KES",
			CreatedAt: day(3), Kind: billing.KindInvoice, BillingInvoiceID: "inv_rep"},
		// Legacy pass, never invoiced.
		{PromptID: "chk_old", PlanID: "pro", Status: billing.StatusFailed, AmountCents: 2000, CreatedAt: day(2)},
	}
	invoices := []billing.Invoice{
		{ID: "inv_sub", Number: "INV-0001", State: billing.InvoiceStatePaid, Currency: "USD", TotalMinor: 1000,
			IssuedAt: day(1), HostedURL: "https://bill/d/invoice/sub"},
		{ID: "inv_rep", Number: "INV-0003", State: billing.InvoiceStatePaid, Currency: "KES", TotalMinor: 26050, IssuedAt: day(3)},
		// A renewal billing charged on its own: no ledger row.
		{ID: "inv_ren", Number: "INV-0004", State: billing.InvoiceStatePaid, Currency: "USD", TotalMinor: 1000,
			IssuedAt: day(4), PaidAt: day(5), SubscriptionID: "sub_1"},
		// Owed renewal, a draft and a voided signup are not payments.
		{ID: "inv_due", Number: "INV-0005", State: billing.InvoiceStateOverdue, Currency: "USD", TotalMinor: 1000, IssuedAt: day(6)},
		{ID: "inv_draft", State: billing.InvoiceStateDraft, IssuedAt: day(7)},
		{ID: "inv_void", Number: "INV-0002", State: billing.InvoiceStateVoided, IssuedAt: day(2)},
		{ID: "inv_cred", Number: "INV-0006", State: billing.InvoiceStateCredited, Currency: "USD", TotalMinor: 500, IssuedAt: day(8)},
	}
	receipts := []billing.PaymentReceipt{
		{ID: "r1", Number: "RCT-0001", InvoiceID: "inv_sub", PaidAt: day(1), HostedURL: "https://bill/d/receipt/r1"},
		{ID: "r2", Number: "RCT-0002", InvoiceID: "inv_rep", PaidAt: day(3), HostedURL: "https://bill/d/receipt/r2"},
		{ID: "r3", Number: "RCT-0003", InvoiceID: "inv_ren", PaidAt: day(5), HostedURL: "https://bill/d/receipt/r3"},
	}

	got := paymentHistory(rows, invoices, receipts, 50)
	ids := make([]string, 0, len(got))
	for _, it := range got {
		ids = append(ids, it.ID)
	}
	require.Equal(t, []string{"inv_cred", "inv_due", "inv_ren", "chk_rep", "chk_old", "sess_sub"}, ids, "newest first, no drafts or voids")

	byID := map[string]invoiceItem{}
	for _, it := range got {
		byID[it.ID] = it
	}
	sub := byID["sess_sub"]
	require.Equal(t, "paid", sub.Status, "billing settled it before the ledger caught up")
	require.Equal(t, "inv_sub", sub.InvoiceID)
	require.Equal(t, "INV-0001", sub.Number)
	require.Equal(t, "RCT-0001", sub.ReceiptNumber)
	require.Equal(t, "https://bill/d/receipt/r1", sub.HostedURL, "the receipt's page is preferred")
	require.Equal(t, sub.HostedURL, sub.PDFURL, "the dashboard's download link")
	require.Equal(t, "starter", sub.PlanID)

	rep := byID["chk_rep"]
	require.Equal(t, 260.5, rep.Amount)
	require.Equal(t, "KES", rep.Currency)
	require.Equal(t, "RCT-0002", rep.ReceiptNumber)

	old := byID["chk_old"]
	require.Equal(t, "failed", old.Status)
	require.Equal(t, "USD", old.Currency)
	require.Empty(t, old.InvoiceID)
	require.Empty(t, old.HostedURL)

	ren := byID["inv_ren"]
	require.Equal(t, "paid", ren.Status)
	require.Equal(t, day(5).Format(time.RFC3339), ren.Date, "dated when paid")
	require.Equal(t, 10.0, ren.Amount)
	require.Equal(t, "https://bill/d/receipt/r3", ren.HostedURL)

	require.Equal(t, "pending", byID["inv_due"].Status)
	require.Empty(t, byID["inv_due"].ReceiptNumber)
	require.Equal(t, "failed", byID["inv_cred"].Status, "credited before any payment")
}

func TestPaymentHistory_LedgerAloneAndLimit(t *testing.T) {
	t.Parallel()
	rows := []billing.Checkout{
		{PromptID: "a", Status: billing.StatusPending, CreatedAt: time.Unix(100, 0)},
		{PromptID: "b", Status: billing.StatusRedirect, CreatedAt: time.Unix(300, 0)},
		{PromptID: "c", Status: billing.StatusPaid, CreatedAt: time.Unix(200, 0)},
	}
	got := paymentHistory(rows, nil, nil, 2)
	require.Len(t, got, 2)
	require.Equal(t, "b", got[0].ID)
	require.Equal(t, "pending", got[0].Status)
	require.Equal(t, "c", got[1].ID)
	require.Equal(t, "paid", got[1].Status)

	require.Empty(t, paymentHistory(nil, nil, nil, 50))
}

func TestPaymentHistory_HidesUnclaimedPurchaseInvoicesUnlessPaid(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	invoices := []billing.Invoice{
		// Checkout failed to open after the invoice was issued: no ledger row.
		{ID: "inv_orphan_pass", Number: "INV-0010", State: billing.InvoiceStateIssued, SourceType: billing.SourcePass,
			SourceRef: "chk_a", TotalMinor: 2000, IssuedAt: at},
		{ID: "inv_orphan_report", Number: "INV-0011", State: billing.InvoiceStateOverdue, SourceType: billing.SourceATSReport,
			SourceRef: "chk_b", TotalMinor: 500, IssuedAt: at},
		{ID: "inv_orphan_post", Number: "INV-0012", State: billing.InvoiceStatePartiallyPaid, SourceType: billing.SourceJobPost,
			SourceRef: "chk_c", TotalMinor: 900, IssuedAt: at},
		// A paid purchase whose ledger row fell outside the page still shows.
		{ID: "inv_paid_post", Number: "INV-0013", State: billing.InvoiceStatePaid, SourceType: billing.SourceJobPost,
			SourceRef: "chk_d", TotalMinor: 900, IssuedAt: at, PaidAt: at},
		// Another product's unpaid invoice (a renewal) is still owed.
		{ID: "inv_renewal_due", Number: "INV-0014", State: billing.InvoiceStateIssued, SubscriptionID: "sub_1",
			TotalMinor: 1000, IssuedAt: at},
	}

	got := paymentHistory(nil, invoices, nil, 50)

	ids := make([]string, 0, len(got))
	for _, it := range got {
		ids = append(ids, it.ID)
	}
	require.ElementsMatch(t, []string{"inv_paid_post", "inv_renewal_due"}, ids,
		"unpaid purchase invoices no checkout claimed are not owed")
}
