package billing_test

import (
	"context"
	"errors"
	"testing"

	billingv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/v1"
	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

type recordingRefundBilling struct {
	billing.BillingAPI
	req  *billingv1.RefundInvoicePaymentRequest
	resp *billingv1.RefundInvoicePaymentResponse
	err  error
}

func (f *recordingRefundBilling) RefundInvoicePayment(_ context.Context, req *billingv1.RefundInvoicePaymentRequest) (*billingv1.RefundInvoicePaymentResponse, error) {
	f.req = req
	return f.resp, f.err
}

func TestConnectBilling_RefundInvoiceSendsContractAndMapsResult(t *testing.T) {
	bill := &recordingRefundBilling{resp: &billingv1.RefundInvoicePaymentResponse{
		Refund:   &commonv1.StatusResponse{Id: "rf_1", Status: commonv1.STATUS_QUEUED},
		RefundId: "rf_1",
		PromptId: "pay_1",
		Amount:   &commonv1.Money{CurrencyCode: "USD", Units: 11},
		Invoice: &billingv1.Invoice{
			Id: "inv_1", State: billingv1.InvoiceState_INVOICE_PAID,
			CreditNotes: []*billingv1.CreditNote{{Id: "cn_1", CreditNoteNumber: "CRN-1"}},
		},
	}}
	cb, err := billing.NewConnectBilling(nil, bill, billing.Partition{TenantID: "t1", PartitionID: "p1"})
	require.NoError(t, err)

	got, err := cb.RefundInvoice(t.Context(), billing.InvoiceRefundRequest{
		InvoiceID: "inv_1", Reference: "scam_guarantee:refund:abc",
		Description: "scam-job guarantee", AmountMinor: 1100, Currency: "usd",
	})
	require.NoError(t, err)
	require.NotNil(t, bill.req)
	require.Equal(t, "inv_1", bill.req.GetInvoiceId())
	require.Equal(t, "scam_guarantee:refund:abc", bill.req.GetReference())
	require.Equal(t, "scam-job guarantee", bill.req.GetDescription())
	require.Equal(t, int64(11), bill.req.GetAmount().GetUnits())

	require.Equal(t, "queued", got.Status)
	require.Equal(t, "rf_1", got.RefundID)
	require.Equal(t, "pay_1", got.PromptID)
	require.Equal(t, "inv_1", got.InvoiceID)
	require.Equal(t, "cn_1", got.CreditNoteID)
	require.Equal(t, "CRN-1", got.CreditNoteNumber)
	require.Equal(t, int64(1100), got.AmountMinor)
	require.Equal(t, "USD", got.Currency)
}

func TestConnectBilling_RefundInvoiceRejectsMissingInputAndWrapsErrors(t *testing.T) {
	cb, err := billing.NewConnectBilling(nil, &recordingRefundBilling{err: errors.New("billing down")},
		billing.Partition{TenantID: "t1", PartitionID: "p1"})
	require.NoError(t, err)

	_, err = cb.RefundInvoice(t.Context(), billing.InvoiceRefundRequest{Reference: "r"})
	require.ErrorContains(t, err, "invoice id is required")
	_, err = cb.RefundInvoice(t.Context(), billing.InvoiceRefundRequest{InvoiceID: "inv"})
	require.ErrorContains(t, err, "reference is required")
	_, err = cb.RefundInvoice(t.Context(), billing.InvoiceRefundRequest{InvoiceID: "inv", Reference: "r", AmountMinor: 10, Currency: "US"})
	require.ErrorContains(t, err, "ISO-4217")
	_, err = cb.RefundInvoice(t.Context(), billing.InvoiceRefundRequest{InvoiceID: "inv", Reference: "r"})
	require.ErrorContains(t, err, "billing down")

	// A nil billing client surfaces as unavailable, never a success.
	nilCB, err := billing.NewConnectBilling(nil, nil, billing.Partition{TenantID: "t1", PartitionID: "p1"})
	require.NoError(t, err)
	_, err = nilCB.RefundInvoice(t.Context(), billing.InvoiceRefundRequest{InvoiceID: "inv", Reference: "r"})
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable)
}

func TestInvoiceRefundStatusesAreNotCompletedClaims(t *testing.T) {
	for status, want := range map[commonv1.STATUS]string{
		commonv1.STATUS_UNKNOWN: "unknown", commonv1.STATUS_QUEUED: "queued",
		commonv1.STATUS_IN_PROCESS: "in_process", commonv1.STATUS_FAILED: "failed",
		commonv1.STATUS_SUCCESSFUL: "successful",
	} {
		bill := &recordingRefundBilling{resp: &billingv1.RefundInvoicePaymentResponse{
			Refund: &commonv1.StatusResponse{Status: status},
		}}
		cb, err := billing.NewConnectBilling(nil, bill, billing.Partition{TenantID: "t1", PartitionID: "p1"})
		require.NoError(t, err)
		got, err := cb.RefundInvoice(t.Context(), billing.InvoiceRefundRequest{InvoiceID: "inv", Reference: "r"})
		require.NoError(t, err)
		require.Equal(t, want, got.Status)
	}
}
