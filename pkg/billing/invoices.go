package billing

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"time"

	billingv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/v1"
	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Billing invoices of one-time sales. A one-time purchase (CV ATS report,
// one-month pass, job post) is invoiced in service-billing before it is
// paid: CreateInvoice (idempotent on source_type + source_ref) issues it,
// CollectPayment opens the hosted checkout for it and ConfirmPayment settles
// it, which is when billing writes and delivers the numbered receipt. The
// product sends no receipt of its own.

// Source types of the invoices Stawi CV raises in billing.
const (
	SourceATSReport = "stawicv.ats_report"
	SourcePass      = "stawicv.pass"
	SourceJobPost   = "stawicv.job_post"
)

// IsPurchaseInvoiceSource reports whether an invoice's source type is one
// of Stawi CV's one-time purchases (each paid through a ledger checkout).
func IsPurchaseInvoiceSource(sourceType string) bool {
	switch sourceType {
	case SourceATSReport, SourcePass, SourceJobPost:
		return true
	default:
		return false
	}
}

// KindInvoice marks a checkout that pays a billing invoice of a one-time
// sale: its prompt id is the product's purchase id (the invoice's
// source_ref), billing_session_ref the checkout session billing opened.
// Activation confirms the payment with billing (ConfirmPayment) before the
// purchase is fulfilled.
const KindInvoice = "invoice"

// InvoiceRequest is a one-time sale to invoice in billing.
type InvoiceRequest struct {
	// SourceType and SourceRef identify the purchase; a retry with the same
	// pair returns the invoice already raised.
	SourceType string
	SourceRef  string
	ProfileID  string
	ContactID  string
	Currency   string
	// Description, ItemType and ItemRef describe the single line sold.
	Description string
	ItemType    string
	ItemRef     string
	// AmountMinor is the price in hundredths of the currency unit.
	AmountMinor int64
	Data        map[string]string
}

// Invoice is the part of a billing invoice the product shows.
type Invoice struct {
	ID             string
	Number         string
	State          string
	Currency       string
	TotalMinor     int64
	IssuedAt       time.Time
	PaidAt         time.Time
	HostedURL      string
	SourceType     string
	SourceRef      string
	SubscriptionID string
}

// PaymentReceipt is the part of a billing receipt the product shows.
type PaymentReceipt struct {
	ID          string
	Number      string
	InvoiceID   string
	AmountMinor int64
	Currency    string
	PaidAt      time.Time
	HostedURL   string
}

// Billing invoice states (billing.v1.InvoiceState, short form).
const (
	InvoiceStateDraft         = "DRAFT"
	InvoiceStateIssued        = "ISSUED"
	InvoiceStatePaid          = "PAID"
	InvoiceStateVoided        = "VOIDED"
	InvoiceStateOverdue       = "OVERDUE"
	InvoiceStatePartiallyPaid = "PARTIALLY_PAID"
	InvoiceStateCredited      = "CREDITED"
)

// InvoiceCollector invoices a one-time sale and opens the hosted checkout
// for it. *ConnectBilling implements it.
type InvoiceCollector interface {
	CreateInvoice(ctx context.Context, in InvoiceRequest) (Invoice, error)
	CollectPayment(ctx context.Context, in CollectPaymentRequest) (StartSubscriptionResult, error)
	// VoidInvoice cancels an invoice nothing was paid on (a purchase whose
	// checkout could not be opened).
	VoidInvoice(ctx context.Context, invoiceID string) error
}

// InvoiceHistory reads a customer's billing invoices and receipts.
// *ConnectBilling implements it.
type InvoiceHistory interface {
	CustomerInvoices(ctx context.Context, profileID string, limit int) ([]Invoice, []PaymentReceipt, error)
}

var (
	_ InvoiceCollector = (*ConnectBilling)(nil)
	_ InvoiceHistory   = (*ConnectBilling)(nil)
)

// CreateInvoice implements InvoiceCollector: one line, issued at once and
// due at once, with deliver set and deliver_invoice off, so billing sends
// the customer the receipt when the payment settles (and a credit note on
// a refund), not the invoice. Without deliver billing sends no document.
// in.Data cannot override deliver_invoice.
func (c *ConnectBilling) CreateInvoice(ctx context.Context, in InvoiceRequest) (Invoice, error) {
	if err := c.needBilling(); err != nil {
		return Invoice{}, err
	}
	currency := strings.ToUpper(strings.TrimSpace(in.Currency))
	if strings.TrimSpace(in.SourceType) == "" || strings.TrimSpace(in.SourceRef) == "" {
		return Invoice{}, errors.New("billing: create invoice: source type and ref are required")
	}
	if len(currency) != 3 || in.AmountMinor <= 0 {
		return Invoice{}, fmt.Errorf("billing: create invoice %s: a positive amount in an ISO-4217 currency is required", in.SourceRef)
	}
	resp, err := c.billing.CreateInvoice(c.partition.ctx(ctx), &billingv1.CreateInvoiceRequest{
		SourceType: in.SourceType,
		SourceRef:  in.SourceRef,
		ProfileId:  in.ProfileID,
		ContactId:  in.ContactID,
		Currency:   currency,
		Lines: []*billingv1.CreateInvoiceLine{{
			Description: in.Description,
			Quantity:    "1",
			UnitPrice:   moneyOf(in.AmountMinor, currency),
			ItemType:    in.ItemType,
			ItemRef:     in.ItemRef,
		}},
		PaymentTermsDays: 0,
		Issue:            true,
		Deliver:          true,
		Data:             structOf(invoiceData(in.Data)),
	})
	if err != nil {
		return Invoice{}, fmt.Errorf("billing: create invoice %s: %w", in.SourceRef, err)
	}
	return invoiceFromProto(resp.GetData()), nil
}

// VoidInvoice implements InvoiceCollector.
func (c *ConnectBilling) VoidInvoice(ctx context.Context, invoiceID string) error {
	if err := c.needBilling(); err != nil {
		return err
	}
	if strings.TrimSpace(invoiceID) == "" {
		return errors.New("billing: void invoice: invoice id is required")
	}
	if _, err := c.billing.VoidInvoice(c.partition.ctx(ctx), &billingv1.VoidInvoiceRequest{Id: invoiceID}); err != nil {
		return fmt.Errorf("billing: void invoice %s: %w", invoiceID, err)
	}
	return nil
}

// invoiceData is in.Data with billing's deliver_invoice opt-out set.
func invoiceData(in map[string]string) map[string]string {
	out := make(map[string]string, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	out["deliver_invoice"] = "false"
	return out
}

// historySearchLimit bounds a customer history read.
const historySearchLimit = 100

// CustomerInvoices implements InvoiceHistory: the customer's invoices and
// receipts in the product partition, newest first.
func (c *ConnectBilling) CustomerInvoices(ctx context.Context, profileID string, limit int) ([]Invoice, []PaymentReceipt, error) {
	if err := c.needBilling(); err != nil {
		return nil, nil, err
	}
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return nil, nil, nil
	}
	if limit <= 0 || limit > historySearchLimit {
		limit = historySearchLimit
	}
	req := profileSearch(profileID, limit)
	pctx := c.partition.ctx(ctx)

	invStream, err := c.billing.SearchInvoices(pctx, req)
	if err != nil {
		return nil, nil, fmt.Errorf("billing: search invoices: %w", err)
	}
	defer func() { _ = invStream.Close() }()
	var invoices []Invoice
	for {
		msg, rerr := invStream.Receive()
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return nil, nil, fmt.Errorf("billing: search invoices: %w", rerr)
		}
		for _, inv := range msg.GetData() {
			invoices = append(invoices, invoiceFromProto(inv))
		}
	}

	rctStream, err := c.billing.SearchReceipts(pctx, req)
	if err != nil {
		return nil, nil, fmt.Errorf("billing: search receipts: %w", err)
	}
	defer func() { _ = rctStream.Close() }()
	var receipts []PaymentReceipt
	for {
		msg, rerr := rctStream.Receive()
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return nil, nil, fmt.Errorf("billing: search receipts: %w", rerr)
		}
		for _, r := range msg.GetData() {
			receipts = append(receipts, receiptFromProto(r))
		}
	}

	sort.SliceStable(invoices, func(i, j int) bool { return invoices[i].IssuedAt.After(invoices[j].IssuedAt) })
	sort.SliceStable(receipts, func(i, j int) bool { return receipts[i].PaidAt.After(receipts[j].PaidAt) })
	return invoices, receipts, nil
}

// profileSearch is billing's search query for one customer's documents.
func profileSearch(profileID string, limit int) *commonv1.SearchRequest {
	q := `{"size":` + strconv.Itoa(limit) + `,"query":{"must":{"fields":[{"profile_id":{"eq":` +
		strconv.Quote(profileID) + `}}]}}}`
	return &commonv1.SearchRequest{Query: q}
}

// moneyOf is minor units (hundredths) as billing Money.
func moneyOf(minor int64, currency string) *commonv1.Money {
	return &commonv1.Money{
		CurrencyCode: currency,
		Units:        minor / minorPerMajor,
		Nanos:        int32((minor % minorPerMajor) * (1_000_000_000 / minorPerMajor)), //nolint:gosec // bounded by minorPerMajor
	}
}

// minorOf is billing Money in minor units (hundredths), rounded down.
func minorOf(m *commonv1.Money) int64 {
	if m == nil {
		return 0
	}
	return m.GetUnits()*minorPerMajor + int64(m.GetNanos())/(1_000_000_000/minorPerMajor)
}

func invoiceFromProto(inv *billingv1.Invoice) Invoice {
	return Invoice{
		ID:             inv.GetId(),
		Number:         inv.GetInvoiceNumber(),
		State:          strings.TrimPrefix(inv.GetState().String(), "INVOICE_"),
		Currency:       inv.GetCurrency(),
		TotalMinor:     minorOf(inv.GetTotalAmount()),
		IssuedAt:       timeOf(inv.GetIssuedAt()),
		PaidAt:         timeOf(inv.GetPaidAt()),
		HostedURL:      inv.GetHostedUrl(),
		SourceType:     inv.GetSourceType(),
		SourceRef:      inv.GetSourceRef(),
		SubscriptionID: inv.GetSubscriptionId(),
	}
}

func receiptFromProto(r *billingv1.Receipt) PaymentReceipt {
	return PaymentReceipt{
		ID:          r.GetId(),
		Number:      r.GetReceiptNumber(),
		InvoiceID:   r.GetInvoiceId(),
		AmountMinor: minorOf(r.GetAmount()),
		Currency:    r.GetAmount().GetCurrencyCode(),
		PaidAt:      timeOf(r.GetPaidAt()),
		HostedURL:   r.GetHostedUrl(),
	}
}

func timeOf(ts *timestamppb.Timestamp) time.Time {
	if ts == nil {
		return time.Time{}
	}
	return ts.AsTime().UTC()
}

// invoiceSource is the billing source type and line item type of a
// one-time product.
func invoiceSource(id PlanID) (sourceType, itemType string) {
	switch {
	case IsPostingProduct(id):
		return SourceJobPost, "job_post"
	case IsOneTimeProduct(id):
		return SourceATSReport, "cv_report"
	default:
		return SourcePass, "pass"
	}
}
