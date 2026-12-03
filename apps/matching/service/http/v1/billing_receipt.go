package v1

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// CandidateByID reads a job-seeker row by its product id.
// *repository.CandidateRepository implements it.
type CandidateByID interface {
	GetByID(ctx context.Context, id string) (*domain.CandidateProfile, error)
}

// ReceiptMailer emails the receipt of a paid checkout through
// service-notification, from the product partition's support address (the
// sender-partition notification client). Each receipt carries the stable
// notification id "receipt_<prompt id>", so a retried activation is stored,
// and sent, once.
type ReceiptMailer struct {
	Candidates    CandidateByID
	Notify        notificationv1connect.NotificationServiceClient
	Template      string
	PublicSiteURL string
	// Send overrides delivery (tests); nil sends with notify.Send.
	Send func(ctx context.Context, msg notify.Message) error
}

var _ billing.ReceiptSender = (*ReceiptMailer)(nil)

// ErrReceiptRecipient means the checkout's candidate has no profile to mail.
var ErrReceiptRecipient = errors.New("receipt: no recipient profile")

// ReceiptNotificationID is the notification id of a checkout's receipt.
func ReceiptNotificationID(promptID string) string {
	return "receipt_" + promptID
}

// SendReceipt implements billing.ReceiptSender.
func (m *ReceiptMailer) SendReceipt(ctx context.Context, r billing.PaymentReceipt) error {
	profileID := r.CandidateID
	var paidUntil string
	if m.Candidates != nil {
		cand, err := m.Candidates.GetByID(ctx, r.CandidateID)
		if err != nil {
			return fmt.Errorf("receipt: load candidate: %w", err)
		}
		if cand != nil {
			if strings.TrimSpace(cand.ProfileID) != "" {
				profileID = cand.ProfileID
			}
			if r.Subscription && cand.CurrentPeriodEnd != nil {
				paidUntil = cand.CurrentPeriodEnd.UTC().Format("2 January 2006")
			}
		}
	}
	if strings.TrimSpace(profileID) == "" {
		return ErrReceiptRecipient
	}

	itemName := "Stawi CV plan (1 month)"
	if p, ok := billing.ProductByID(billing.PlanID(r.PlanID)); ok {
		itemName = p.Name
		if p.Recurring() {
			itemName += " plan (1 month)"
		}
	}
	site := strings.TrimRight(m.PublicSiteURL, "/")
	msg := notify.Message{
		ID:        ReceiptNotificationID(r.PromptID),
		Template:  m.Template,
		ProfileID: profileID,
		Variables: map[string]any{
			"candidate_id":  r.CandidateID,
			"item_name":     itemName,
			"amount":        billing.FormatPrice(r.AmountMinor, r.Currency),
			"paid_on":       r.PaidAt.UTC().Format("2 January 2006"),
			"reference":     r.PromptID,
			"renews":        r.Subscription,
			"access_until":  paidUntil,
			"dashboard_url": site + "/dashboard/#billing",
		},
	}
	if m.Send != nil {
		return m.Send(ctx, msg)
	}
	return notify.Send(ctx, m.Notify, msg)
}
