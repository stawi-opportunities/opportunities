package v1

import (
	"context"
	"errors"
	"fmt"
	"strconv"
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
// service-notification. The sender is the partition's support address
// (hello@stawicv.com for the Stawi CV partitions). Each receipt carries the
// stable notification id "receipt_<prompt id>", so a retried activation is
// stored, and sent, once.
type ReceiptMailer struct {
	Candidates    CandidateByID
	Notify        notificationv1connect.NotificationServiceClient
	Template      string
	PublicSiteURL string
	// Send overrides delivery (tests); nil sends with notify.Send.
	Send func(ctx context.Context, msg notify.Message) error
}

// ErrReceiptRecipient means the checkout's candidate has no profile to mail.
var ErrReceiptRecipient = errors.New("receipt: no recipient profile")

// ReceiptNotificationID is the notification id of a checkout's receipt.
func ReceiptNotificationID(promptID string) string {
	return "receipt_" + promptID
}

// SendReceipt implements billing.ReceiptSender.
func (m *ReceiptMailer) SendReceipt(ctx context.Context, r billing.Receipt) error {
	profileID := r.CandidateID
	var accessUntil string
	if m.Candidates != nil {
		cand, err := m.Candidates.GetByID(ctx, r.CandidateID)
		if err != nil {
			return fmt.Errorf("receipt: load candidate: %w", err)
		}
		if cand != nil {
			if strings.TrimSpace(cand.ProfileID) != "" {
				profileID = cand.ProfileID
			}
			if !billing.IsOneTimeProduct(billing.PlanID(r.PlanID)) && cand.CurrentPeriodEnd != nil {
				accessUntil = cand.CurrentPeriodEnd.UTC().Format("2 January 2006")
			}
		}
	}
	if strings.TrimSpace(profileID) == "" {
		return ErrReceiptRecipient
	}

	// Withdrawn plans (Managed) are not named in the receipt.
	itemName := "Stawi CV pass (1 month)"
	if p, ok := billing.ProductByID(billing.PlanID(r.PlanID)); ok {
		itemName = p.Name
		if !billing.IsOneTimeProduct(p.ID) {
			itemName += " pass (1 month)"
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
			"amount":        FormatMinor(r.AmountCents),
			"currency":      r.Currency,
			"paid_on":       r.PaidAt.UTC().Format("2 January 2006"),
			"reference":     r.PromptID,
			"access_until":  accessUntil,
			"dashboard_url": site + "/dashboard/#billing",
		},
	}
	if m.Send != nil {
		return m.Send(ctx, msg)
	}
	return notify.Send(ctx, m.Notify, msg)
}

// FormatMinor formats ledger units (hundredths) as an amount with thousands
// separators, without decimals when the amount is whole: 130000 -> "1,300",
// 250 -> "2.50".
func FormatMinor(minor int64) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	whole := strconv.FormatInt(minor/100, 10)
	var b strings.Builder
	for i, c := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	out := b.String()
	if minor%100 != 0 {
		out = fmt.Sprintf("%s.%02d", out, minor%100)
	}
	if neg {
		return "-" + out
	}
	return out
}
