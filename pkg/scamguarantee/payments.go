package scamguarantee

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

type paymentLookup struct {
	Found              bool
	PaymentRef         string
	InvoiceID          string
	AmountMinor        int64
	Currency           string
	CandidateProfileID string
	Reason             string
	Manual             bool
}

type candidateBillingState struct {
	ID                    string
	ProfileID             string
	PlanID                string
	Subscription          string
	SubscriptionID        string
	BillingSubscriptionID string
	CurrentPeriodEnd      sql.NullTime
	BillingPeriodEnd      sql.NullTime
}

type checkoutRow struct {
	PromptID              string
	PlanID                string
	Kind                  string
	Currency              string
	AmountCents           int64
	BillingInvoiceID      string
	BillingSubscriptionID string
	RefundState           string
	PaidAt                sql.NullTime
	PaidPeriodEnd         sql.NullTime
	RefundAppliedAt       sql.NullTime
	CreatedAt             sql.NullTime
}

func loadCandidateBillingState(ctx context.Context, db *gorm.DB, seekerID string) (*candidateBillingState, error) {
	var rows []struct {
		ID                    string
		ProfileID             string
		PlanID                string
		Subscription          string
		SubscriptionID        string
		BillingSubscriptionID string
		CurrentPeriodEnd      sql.NullTime
		BillingPeriodEnd      sql.NullTime
	}
	err := db.WithContext(ctx).Raw(`SELECT id, COALESCE(profile_id, '') AS profile_id,
			COALESCE(plan_id, '') AS plan_id, COALESCE(subscription, '') AS subscription,
			COALESCE(subscription_id, '') AS subscription_id,
			COALESCE(billing_subscription_id, '') AS billing_subscription_id,
			current_period_end, billing_period_end
		FROM candidate_profiles
		WHERE deleted_at IS NULL AND (profile_id = ? OR id = ?)
		ORDER BY CASE WHEN profile_id = ? THEN 0 ELSE 1 END, created_at ASC
		LIMIT 1`, seekerID, seekerID, seekerID).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("scamguarantee: load candidate %s: %w", seekerID, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	r := rows[0]
	return &candidateBillingState{
		ID: r.ID, ProfileID: r.ProfileID, PlanID: r.PlanID, Subscription: r.Subscription,
		SubscriptionID: r.SubscriptionID, BillingSubscriptionID: r.BillingSubscriptionID,
		CurrentPeriodEnd: r.CurrentPeriodEnd, BillingPeriodEnd: r.BillingPeriodEnd,
	}, nil
}

func loadCheckoutRows(ctx context.Context, db *gorm.DB, keys ...string) ([]checkoutRow, error) {
	unique := make([]string, 0, len(keys))
	for _, k := range keys {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		seen := false
		for _, u := range unique {
			if u == k {
				seen = true
				break
			}
		}
		if !seen {
			unique = append(unique, k)
		}
	}
	if len(unique) == 0 {
		return nil, nil
	}
	var rows []checkoutRow
	err := db.WithContext(ctx).Raw(`SELECT prompt_id, plan_id, COALESCE(kind, '') AS kind,
			COALESCE(currency, '') AS currency, amount_cents,
			COALESCE(billing_invoice_id, '') AS billing_invoice_id,
			COALESCE(billing_subscription_id, '') AS billing_subscription_id,
			COALESCE(refund_state, '') AS refund_state,
			paid_at, paid_period_end, refund_applied_at, created_at
		FROM candidate_checkouts
		WHERE candidate_id IN ? AND status = 'paid'
		  AND plan_id IN ('starter', 'managed', 'pro')
		ORDER BY COALESCE(paid_at, created_at) DESC, created_at DESC
		LIMIT 50`, unique).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("scamguarantee: load paid plan checkouts: %w", err)
	}
	return rows, nil
}

func rowNotRefunded(r checkoutRow) bool {
	return !r.RefundAppliedAt.Valid && strings.ToLower(strings.TrimSpace(r.RefundState)) != billing.RefundFull
}

func paymentFromRow(r checkoutRow, candidateID string) paymentLookup {
	if !rowNotRefunded(r) {
		return paymentLookup{Reason: "plan payment already refunded"}
	}
	base := paymentLookup{
		PaymentRef:         r.PromptID,
		AmountMinor:        r.AmountCents,
		Currency:           r.Currency,
		CandidateProfileID: candidateID,
	}
	if strings.TrimSpace(r.BillingInvoiceID) == "" {
		base.Manual = true
		base.Reason = "paid plan checkout has no billing invoice; refund via support manually"
		return base
	}
	base.Found = true
	base.InvoiceID = strings.TrimSpace(r.BillingInvoiceID)
	return base
}

func paidTime(r checkoutRow) time.Time {
	if r.PaidAt.Valid && !r.PaidAt.Time.IsZero() {
		return r.PaidAt.Time.UTC()
	}
	if r.CreatedAt.Valid {
		return r.CreatedAt.Time.UTC()
	}
	return time.Time{}
}

func (s *Service) lookupPayment(ctx context.Context, db *gorm.DB, c *Case, now time.Time) (paymentLookup, error) {
	cand, err := loadCandidateBillingState(ctx, db, c.SeekerID)
	if err != nil {
		return paymentLookup{}, err
	}
	if cand == nil {
		return paymentLookup{Reason: "no candidate profile or paid plan"}, nil
	}
	plan, ok := billing.NormalizePlan(cand.PlanID)
	if !ok || (plan != billing.PlanStarter && plan != billing.PlanManaged) {
		return paymentLookup{Reason: "candidate is not on a monthly plan"}, nil
	}
	if !billing.Entitled(cand.Subscription) {
		return paymentLookup{Reason: "candidate has no active paid plan this month"}, nil
	}
	if cand.CurrentPeriodEnd.Valid && !cand.CurrentPeriodEnd.Time.After(now) {
		return paymentLookup{Reason: "candidate's paid period has ended"}, nil
	}

	rows, err := loadCheckoutRows(ctx, db, cand.ID, cand.ProfileID, c.SeekerID)
	if err != nil {
		return paymentLookup{}, err
	}

	if strings.TrimSpace(cand.BillingSubscriptionID) != "" {
		return s.lookupSubscriptionPayment(ctx, db, cand, rows, now)
	}
	return s.lookupPassPayment(ctx, db, cand, rows, now)
}

func paymentWindow(cand *candidateBillingState, now time.Time) time.Time {
	end := now.AddDate(0, 1, 0)
	if cand.BillingPeriodEnd.Valid && !cand.BillingPeriodEnd.Time.IsZero() {
		end = cand.BillingPeriodEnd.Time.UTC()
	} else if cand.CurrentPeriodEnd.Valid && !cand.CurrentPeriodEnd.Time.IsZero() {
		end = cand.CurrentPeriodEnd.Time.UTC()
	}
	// A month's payment can be made up to 7 days before the month starts
	// (early renewal); add one day of slack.
	return end.AddDate(0, -1, 0).Add(-8 * 24 * time.Hour)
}

func (s *Service) lookupSubscriptionPayment(ctx context.Context, db *gorm.DB, cand *candidateBillingState, rows []checkoutRow, now time.Time) (paymentLookup, error) {
	sub := strings.TrimSpace(cand.BillingSubscriptionID)
	earliest := paymentWindow(cand, now)

	for _, r := range rows {
		if r.Kind != billing.KindSubscription && r.BillingSubscriptionID != sub {
			continue
		}
		if strings.TrimSpace(r.BillingSubscriptionID) != "" && strings.TrimSpace(r.BillingSubscriptionID) != sub {
			continue
		}
		current := false
		if r.PaidPeriodEnd.Valid && !r.PaidPeriodEnd.Time.Before(now.Add(-24*time.Hour)) {
			current = true
		} else if paid := paidTime(r); !paid.IsZero() && !paid.Before(earliest) && !paid.After(now.Add(24*time.Hour)) {
			current = true
		}
		if !current {
			continue
		}
		return paymentFromRow(r, cand.ID), nil
	}

	if s.Invoices == nil {
		return paymentLookup{
			Manual: true,
			Reason: "active billing subscription has no current ledger invoice and invoice history is unavailable",
		}, nil
	}
	profileID := strings.TrimSpace(cand.ProfileID)
	if profileID == "" {
		profileID = strings.TrimSpace(cand.ID)
	}
	invoices, _, err := s.Invoices.CustomerInvoices(ctx, profileID, 100)
	if err != nil {
		return paymentLookup{}, fmt.Errorf("scamguarantee: read billing invoices for %s: %w", profileID, err)
	}
	for _, inv := range invoices { // newest first
		if strings.TrimSpace(inv.SubscriptionID) != sub {
			continue
		}
		paidAt := inv.PaidAt.UTC()
		if paidAt.After(now.Add(24 * time.Hour)) {
			continue
		}
		if !paidAt.IsZero() && paidAt.Before(earliest) {
			continue
		}
		state := strings.ToUpper(strings.TrimSpace(inv.State))
		if state != billing.InvoiceStatePaid {
			return paymentLookup{Reason: "current subscription invoice is " + strings.ToLower(state) + ", not an unrefunded paid payment"}, nil
		}
		ref := strings.TrimSpace(inv.SourceRef)
		if ref == "" {
			ref = inv.ID
		}
		return paymentLookup{
			Found: true, PaymentRef: ref, InvoiceID: inv.ID,
			AmountMinor: inv.TotalMinor, Currency: inv.Currency, CandidateProfileID: cand.ID,
		}, nil
	}
	return paymentLookup{Reason: "no paid billing invoice found for the current subscription period"}, nil
}

func (s *Service) lookupPassPayment(ctx context.Context, db *gorm.DB, cand *candidateBillingState, rows []checkoutRow, now time.Time) (paymentLookup, error) {
	passID := strings.TrimSpace(cand.SubscriptionID)
	if passID != "" {
		for _, r := range rows {
			if r.PromptID == passID {
				if r.Kind == billing.KindSubscription {
					continue
				}
				return paymentFromRow(r, cand.ID), nil
			}
		}
	}
	earliest := paymentWindow(cand, now)
	for _, r := range rows {
		if r.Kind == billing.KindSubscription {
			continue
		}
		paid := paidTime(r)
		if paid.IsZero() || paid.Before(earliest) || paid.After(now.Add(24*time.Hour)) {
			continue
		}
		return paymentFromRow(r, cand.ID), nil
	}
	if passID != "" {
		return paymentLookup{Reason: "current pass payment not found in the checkout ledger"}, nil
	}
	return paymentLookup{Reason: "no paid monthly plan payment for the current month"}, nil
}
