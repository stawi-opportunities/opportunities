package billing

import (
	"context"
	"errors"
	"fmt"
	"strings"

	billingv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/v1"
	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
)

// InvoiceRefundRequest asks service-billing to return money paid on one
// issued invoice. Reference is billing's idempotency key: retrying the same
// reference returns the same refund (billing refuses the same reference with
// a different amount). AmountMinor is optional; zero refunds everything still
// refundable on the payment.
type InvoiceRefundRequest struct {
	InvoiceID   string
	Reference   string
	Description string
	// PromptID is the payment to refund; empty lets billing refund the
	// payment that paid the invoice.
	PromptID string
	// AmountMinor is in hundredths of the invoice currency; zero refunds
	// all still refundable.
	AmountMinor int64
	Currency    string
}

// InvoiceRefund is the provider-neutral result of RefundInvoicePayment.
// Status is queued, in_process, successful, failed or unknown. Only
// successful means the provider settled the refund; queued/in_process is
// pending and must not be presented as completed.
type InvoiceRefund struct {
	Status           string
	RefundID         string
	PromptID         string
	InvoiceID        string
	CreditNoteID     string
	CreditNoteNumber string
	AmountMinor      int64
	Currency         string
}

// InvoiceRefunder issues a refund against a paid billing invoice. The
// production implementation is *ConnectBilling (BillingService
// RefundInvoicePayment).
type InvoiceRefunder interface {
	RefundInvoice(ctx context.Context, in InvoiceRefundRequest) (InvoiceRefund, error)
}

var _ InvoiceRefunder = (*ConnectBilling)(nil)

// RefundInvoice implements InvoiceRefunder through BillingService
// RefundInvoicePayment. The call runs in the product's billing partition.
func (c *ConnectBilling) RefundInvoice(ctx context.Context, in InvoiceRefundRequest) (InvoiceRefund, error) {
	if err := c.needBilling(); err != nil {
		return InvoiceRefund{}, err
	}
	invoiceID := strings.TrimSpace(in.InvoiceID)
	ref := strings.TrimSpace(in.Reference)
	if invoiceID == "" {
		return InvoiceRefund{}, errors.New("billing: refund invoice: invoice id is required")
	}
	if ref == "" {
		return InvoiceRefund{}, errors.New("billing: refund invoice: reference is required")
	}
	req := &billingv1.RefundInvoicePaymentRequest{
		InvoiceId:   invoiceID,
		Reference:   ref,
		Description: strings.TrimSpace(in.Description),
		PromptId:    strings.TrimSpace(in.PromptID),
	}
	if in.AmountMinor > 0 {
		cur := strings.ToUpper(strings.TrimSpace(in.Currency))
		if len(cur) != 3 {
			return InvoiceRefund{}, fmt.Errorf("billing: refund invoice %s: amount currency must be ISO-4217", invoiceID)
		}
		req.Amount = moneyOf(in.AmountMinor, cur)
	}
	resp, err := c.billing.RefundInvoicePayment(c.partition.ctx(ctx), req)
	if err != nil {
		return InvoiceRefund{}, fmt.Errorf("billing: refund invoice %s: %w", invoiceID, err)
	}
	return invoiceRefundFromProto(invoiceID, resp), nil
}

func invoiceRefundFromProto(invoiceID string, resp *billingv1.RefundInvoicePaymentResponse) InvoiceRefund {
	out := InvoiceRefund{
		InvoiceID: invoiceID,
		PromptID:  strings.TrimSpace(resp.GetPromptId()),
		RefundID:  strings.TrimSpace(resp.GetRefundId()),
		Status:    refundStatusName(resp.GetRefund().GetStatus()),
	}
	if out.RefundID == "" {
		out.RefundID = strings.TrimSpace(resp.GetRefund().GetId())
	}
	if inv := resp.GetInvoice(); inv != nil {
		if inv.GetId() != "" {
			out.InvoiceID = inv.GetId()
		}
		// The refund credit note is added to the invoice once the provider
		// confirms the refund; keep the latest one if billing already has it.
		notes := inv.GetCreditNotes()
		if len(notes) > 0 {
			note := notes[len(notes)-1]
			out.CreditNoteID = strings.TrimSpace(note.GetId())
			out.CreditNoteNumber = strings.TrimSpace(note.GetCreditNoteNumber())
		}
	}
	if amount := resp.GetAmount(); amount != nil {
		out.AmountMinor = minorOf(amount)
		out.Currency = strings.ToUpper(strings.TrimSpace(amount.GetCurrencyCode()))
	}
	return out
}

func refundStatusName(status commonv1.STATUS) string {
	switch status {
	case commonv1.STATUS_QUEUED:
		return "queued"
	case commonv1.STATUS_IN_PROCESS:
		return "in_process"
	case commonv1.STATUS_FAILED:
		return "failed"
	case commonv1.STATUS_SUCCESSFUL:
		return "successful"
	default:
		return "unknown"
	}
}
