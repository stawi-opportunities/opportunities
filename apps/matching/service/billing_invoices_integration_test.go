//go:build integration

package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// fakeHistory is billing's invoices and receipts of one profile.
type fakeHistory struct {
	profiles []string
	invoices []billing.Invoice
	receipts []billing.PaymentReceipt
	err      error
}

func (f *fakeHistory) CustomerInvoices(_ context.Context, profileID string, _ int) ([]billing.Invoice, []billing.PaymentReceipt, error) {
	f.profiles = append(f.profiles, profileID)
	return f.invoices, f.receipts, f.err
}

// GET /billing/invoices over a real ledger: rows carry billing's numbers
// and receipt links, renewals come from billing alone, and billing being
// down still serves the ledger.
func TestInvoicesHandler_JoinsLedgerWithBillingDocuments(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	store := billing.NewStore(db)
	const sub = "prof_hist"
	require.NoError(t, store.Create(ctx, billing.Checkout{
		PromptID: "chk_rep", CandidateID: sub, PlanID: string(billing.ProductATSReport), Status: billing.StatusPending,
		AmountCents: 200, Currency: "USD", Kind: billing.KindInvoice, BillingInvoiceID: "inv_rep", BillingSessionRef: "sess_rep",
	}))
	_, _, err := store.ResolveStatus(ctx, "chk_rep", billing.StatusPaid, "", "")
	require.NoError(t, err)

	paid := time.Now().UTC().Add(time.Hour)
	hist := &fakeHistory{
		invoices: []billing.Invoice{
			{ID: "inv_rep", Number: "INV-2026-000007", State: billing.InvoiceStatePaid, Currency: "USD", TotalMinor: 200, IssuedAt: paid},
			{ID: "inv_ren", Number: "INV-2026-000009", State: billing.InvoiceStatePaid, Currency: "USD", TotalMinor: 1000,
				IssuedAt: paid, PaidAt: paid, SubscriptionID: "sub_1"},
		},
		receipts: []billing.PaymentReceipt{
			{ID: "r1", Number: "RCT-2026-000003", InvoiceID: "inv_rep", PaidAt: paid, HostedURL: "https://billing.test/d/receipt/r1"},
		},
	}
	h := httpmw.NewCandidateAuth(nil)(httpv1.InvoicesHandler(httpv1.BillingLifecycleDeps{Store: store, Invoices: hist}))
	get := func() []map[string]any {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/billing/invoices", nil)
		r.Header.Set("X-Candidate-ID", sub)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var out []map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		return out
	}

	got := get()
	require.Equal(t, []string{sub}, hist.profiles, "billing is read for the caller's profile")
	require.Len(t, got, 2)
	require.Equal(t, "inv_ren", got[0]["id"], "the renewal billing charged on its own")
	require.Equal(t, "INV-2026-000009", got[0]["number"])
	report := got[1]
	require.Equal(t, "chk_rep", report["id"], "the ledger row keeps its id")
	require.Equal(t, "paid", report["status"])
	require.Equal(t, 2.0, report["amount"])
	require.Equal(t, "inv_rep", report["invoice_id"])
	require.Equal(t, "INV-2026-000007", report["number"])
	require.Equal(t, "RCT-2026-000003", report["receipt_number"])
	require.Equal(t, "https://billing.test/d/receipt/r1", report["hosted_url"])
	require.Equal(t, "https://billing.test/d/receipt/r1", report["pdf_url"])

	hist.err = errors.New("billing down")
	got = get()
	require.Len(t, got, 1, "billing down: the ledger alone")
	require.Equal(t, "chk_rep", got[0]["id"])
	require.NotContains(t, got[0], "hosted_url")
}
