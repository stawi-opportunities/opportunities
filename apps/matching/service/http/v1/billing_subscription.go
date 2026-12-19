package v1

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// LifecycleCandidates is the candidate store cancel / change-plan /
// history use. *repository.CandidateRepository implements it.
type LifecycleCandidates interface {
	CandidateProfileReader
	ScheduleCancelAtPeriodEnd(ctx context.Context, candidateID string) (time.Time, error)
	ApplySubscriptionChange(ctx context.Context, ch billing.SubscriptionChange) (bool, error)
	ChangePlan(ctx context.Context, candidateID, newPlanID string, immediate bool) error
}

var _ LifecycleCandidates = (*repository.CandidateRepository)(nil)

// BillingLifecycleDeps powers cancel / change-plan / history.
type BillingLifecycleDeps struct {
	Candidates LifecycleCandidates
	Store      *billing.Store
	// Collection cancels billing subscriptions (renewal). nil: a billing
	// subscriber's cancel is refused (503) rather than only flagged locally.
	Collection billing.CollectionClient
	// Invoices reads the caller's billing invoices and receipts for the
	// payment history (numbers and hosted document links). nil: the
	// history is the local checkout ledger alone.
	Invoices billing.InvoiceHistory
}

// --- POST /billing/cancel -----------------------------------------------

type cancelInput struct {
	Reason string `json:"reason"`
	Detail string `json:"detail"`
}

type cancelResponse struct {
	Success bool `json:"success"`
	// EffectiveDate and AccessUntil are both the period end: access stays
	// until then; cancelling refunds nothing.
	EffectiveDate string `json:"effective_date"`
	AccessUntil   string `json:"access_until"`
}

// CancelHandler cancels the renewal of the caller's plan.
//
// A monthly subscription is cancelled in service-billing at the end of its
// period (CollectionService.CancelSubscription): it is not charged again
// and access stays until current_period_end. A one-month pass (bought
// before subscriptions) never renews, so cancelling it turns off the "buy
// another month" reminders; access also stays until the pass ends. Either
// way the period-end sweep ends the plan after that. Cancelling never
// refunds. A refund is asked for under the 14-day money-back policy
// (/refunds/) and issued by support. Billing's subscription.refunded
// event then ends the refunded subscription period; the reconciler's
// refund watch ends a refunded pass (docs/billing/provisioning.md,
// Refunds).
func CancelHandler(deps BillingLifecycleDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		ctx := r.Context()
		log := util.Log(ctx)
		profileID := httpmw.ProfileIDFromContext(ctx)
		if deps.Candidates == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "subscription store unavailable")
			return
		}
		cand, err := loadCandidateByProfileID(ctx, deps.Candidates, profileID)
		if err != nil {
			log.WithError(err).WithField("profile_id", profileID).Error("billing/cancel: candidate lookup failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "candidate_lookup_failed", "could not load candidate")
			return
		}
		if cand == nil {
			httpmw.ProblemJSON(w, http.StatusConflict, "not_subscribed", "no active pass to cancel")
			return
		}

		// Reason is optional analytics — parse best-effort.
		body, _ := io.ReadAll(io.LimitReader(r.Body, 8*1024))
		var in cancelInput
		_ = json.Unmarshal(body, &in)

		if cand.HasBillingSubscription() && billing.HoldsPlan(string(cand.Subscription)) {
			cancelBillingSubscription(w, r, deps, cand, in.Reason)
			return
		}

		end, err := deps.Candidates.ScheduleCancelAtPeriodEnd(ctx, cand.ID)
		if errors.Is(err, repository.ErrNoActivePass) || errors.Is(err, repository.ErrCandidateNotFound) {
			httpmw.ProblemJSON(w, http.StatusConflict, "not_subscribed", "no active pass to cancel")
			return
		}
		if err != nil {
			log.WithError(err).WithField("candidate_id", cand.ID).Error("billing/cancel: update failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "cancel_failed", "could not cancel — try again shortly")
			return
		}
		log.WithField("candidate_id", cand.ID).WithField("reason", in.Reason).
			Info("billing/cancel: pass reminders turned off")
		until := end.UTC().Format(time.RFC3339)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cancelResponse{
			Success:       true,
			EffectiveDate: until,
			AccessUntil:   until,
		})
	}
}

// cancelBillingSubscription cancels a billing subscription's renewal and
// mirrors the cancel flag at once (the cancelled lifecycle event and the
// reconciler confirm it later). A paused subscription ends at once.
func cancelBillingSubscription(w http.ResponseWriter, r *http.Request, deps BillingLifecycleDeps, cand *domain.CandidateProfile, reason string) {
	ctx := r.Context()
	log := util.Log(ctx).WithField("candidate_id", cand.ID).WithField("subscription_id", cand.BillingSubscriptionID)
	if deps.Collection == nil {
		httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "billing_unavailable", "subscriptions are not available right now — try again shortly")
		return
	}
	// A paused subscription is over now (billing cancels a suspended one at
	// once, or no longer has it); an active one runs to its period end.
	paused := billing.Paused(string(cand.Subscription))
	ch := billing.SubscriptionChange{
		Kind:           billing.ChangeCancelled,
		CandidateKey:   cand.ID,
		SubscriptionID: cand.BillingSubscriptionID,
		Ended:          paused,
	}
	if _, err := deps.Collection.CancelSubscription(ctx, cand.BillingSubscriptionID); err != nil {
		if !paused || !errors.Is(err, billing.ErrSubscriptionNotFound) {
			log.WithError(err).Error("billing/cancel: billing cancel failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "cancel_failed", "could not cancel — try again shortly")
			return
		}
		// Billing has no such subscription: nothing will renew it; release
		// the paused plan so a new one can be bought.
		log.WithError(err).Warn("billing/cancel: billing has no such subscription; releasing the paused plan")
		ch = billing.SubscriptionChange{Kind: billing.ChangeGone, CandidateKey: cand.ID, SubscriptionID: cand.BillingSubscriptionID}
	}
	if _, err := deps.Candidates.ApplySubscriptionChange(ctx, ch); err != nil {
		if paused {
			// The seeker is told it ended now: it must have, or they stay
			// paused with nothing to renew. Retrying is safe.
			log.WithError(err).Error("billing/cancel: paused plan not ended locally")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "cancel_failed", "could not cancel — try again shortly")
			return
		}
		// Billing has cancelled it; the lifecycle event / reconciler mirror it.
		log.WithError(err).Warn("billing/cancel: local cancel flag not written")
	}
	log.WithField("reason", reason).Info("billing/cancel: subscription renewal cancelled")
	until := ""
	if cand.CurrentPeriodEnd != nil {
		until = cand.CurrentPeriodEnd.UTC().Format(time.RFC3339)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(cancelResponse{Success: true, EffectiveDate: until, AccessUntil: until})
}

// --- POST /billing/change-plan ------------------------------------------

type changePlanInput struct {
	PlanID string `json:"plan_id"`
}

type changePlanResponse struct {
	Success        bool    `json:"success"`
	NewPlan        string  `json:"new_plan"`
	ProratedAmount float64 `json:"prorated_amount"`
	ProratedCredit float64 `json:"prorated_credit"`
	// AccessUntil is when the current pass ends (changing plan does not
	// extend it).
	AccessUntil string `json:"access_until"`
}

// ChangePlanHandler handles same-tier plan metadata updates for paid users.
// Upgrades that raise price (e.g. starter → managed) must go through checkout —
// free entitlement upgrades without payment are rejected.
func ChangePlanHandler(deps BillingLifecycleDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		ctx := r.Context()
		profileID := httpmw.ProfileIDFromContext(ctx)
		if deps.Candidates == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "unavailable", "subscription store unavailable")
			return
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, 8*1024))
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "body_read_failed", "could not read body")
			return
		}
		var in changePlanInput
		if err := json.Unmarshal(body, &in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "invalid JSON")
			return
		}
		planID, ok := billing.NormalizePlan(in.PlanID)
		if !ok {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_plan", "plan must be starter, pro, or managed")
			return
		}

		cand, err := loadCandidateByProfileID(ctx, deps.Candidates, profileID)
		if err != nil {
			util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("billing/change-plan: candidate lookup failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "candidate_lookup_failed", "could not load candidate")
			return
		}
		if cand == nil || cand.Subscription != domain.SubscriptionPaid {
			httpmw.ProblemJSON(w, http.StatusConflict, "not_subscribed", "active subscription required to change plan")
			return
		}
		if cand.HasBillingSubscription() {
			// Billing prices the subscription; a local plan switch would
			// charge one plan and grant another.
			httpmw.ProblemJSON(w, http.StatusConflict, "change_unavailable",
				"cancel the renewal and subscribe to the other plan when this month ends")
			return
		}
		if strings.EqualFold(cand.PlanID, string(planID)) {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "same_plan", "already on that plan")
			return
		}
		// Block free upgrades: starter → managed must use checkout until proration exists.
		cur, _ := billing.NormalizePlan(cand.PlanID)
		if cur == billing.PlanStarter && (planID == billing.PlanManaged || planID == billing.PlanPro) {
			httpmw.ProblemJSON(w, http.StatusPaymentRequired, "checkout_required",
				"upgrade to Managed requires a new checkout — open Billing and pay for Managed")
			return
		}

		if err := deps.Candidates.ChangePlan(ctx, cand.ID, string(planID), true); err != nil {
			if errors.Is(err, repository.ErrNoActivePass) || errors.Is(err, repository.ErrCandidateNotFound) {
				httpmw.ProblemJSON(w, http.StatusConflict, "not_subscribed", "active subscription required to change plan")
				return
			}
			util.Log(ctx).WithError(err).WithField("candidate_id", cand.ID).Error("billing/change-plan: update failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "change_failed", "could not change plan — try again shortly")
			return
		}

		until := ""
		if cand.CurrentPeriodEnd != nil {
			until = cand.CurrentPeriodEnd.UTC().Format(time.RFC3339)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(changePlanResponse{
			Success:     true,
			NewPlan:     string(planID),
			AccessUntil: until,
		})
	}
}

// --- GET /billing/invoices  (subscription payment history) --------------

type invoiceItem struct {
	ID       string  `json:"id"`
	Date     string  `json:"date"`
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
	Status   string  `json:"status"` // paid | pending | failed
	PlanID   string  `json:"plan_id,omitempty"`
	// InvoiceID / Number are billing's invoice and its number (empty for
	// payments billing never invoiced); ReceiptNumber is the receipt of a
	// paid invoice. HostedURL is the customer page of the receipt (else the
	// invoice); PDFURL repeats it for the dashboard's download link.
	InvoiceID     string `json:"invoice_id,omitempty"`
	Number        string `json:"number,omitempty"`
	ReceiptNumber string `json:"receipt_number,omitempty"`
	HostedURL     string `json:"hosted_url,omitempty"`
	PDFURL        string `json:"pdf_url,omitempty"`
}

// invoiceHistoryLimit is how many payments the history shows.
const invoiceHistoryLimit = 50

// InvoicesHandler lists the candidate's payment history: the checkout
// ledger, joined with the billing invoices and receipts of the caller's
// profile (renewals billing charged on its own appear from billing alone).
// Billing unreachable: the ledger alone, without numbers or links.
func InvoicesHandler(deps BillingLifecycleDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		profileID := httpmw.ProfileIDFromContext(ctx)
		if deps.Store == nil {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode([]invoiceItem{})
			return
		}
		var reader CandidateProfileReader
		if deps.Candidates != nil {
			reader = deps.Candidates
		}
		cand, err := loadCandidateByProfileID(ctx, reader, profileID)
		if err != nil {
			util.Log(ctx).WithError(err).WithField("profile_id", profileID).Error("billing/invoices: candidate lookup failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "candidate_lookup_failed", "could not load candidate")
			return
		}
		rows, err := deps.Store.ListByCandidate(ctx, ledgerKeysOf(cand, profileID), invoiceHistoryLimit)
		if err != nil {
			util.Log(ctx).WithError(err).Warn("billing/invoices: list failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "list_failed", "could not load history")
			return
		}
		var invoices []billing.Invoice
		var receipts []billing.PaymentReceipt
		if deps.Invoices != nil {
			invoices, receipts, err = deps.Invoices.CustomerInvoices(ctx, profileID, 2*invoiceHistoryLimit)
			if err != nil {
				util.Log(ctx).WithError(err).WithField("profile_id", profileID).
					Warn("billing/invoices: billing documents unavailable; serving the ledger alone")
				invoices, receipts = nil, nil
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(paymentHistory(rows, invoices, receipts, invoiceHistoryLimit))
	}
}

// paymentHistory merges the checkout ledger with billing's invoices and
// receipts, newest first, up to limit. A ledger row takes the number and
// links of the invoice it paid; an invoice no row paid (a renewal) is
// listed on its own, unless it is a draft or voided, or an unpaid purchase
// invoice (its checkout never opened).
func paymentHistory(rows []billing.Checkout, invoices []billing.Invoice, receipts []billing.PaymentReceipt, limit int) []invoiceItem {
	receiptOf := make(map[string]billing.PaymentReceipt, len(receipts))
	for _, rc := range receipts {
		if prev, ok := receiptOf[rc.InvoiceID]; !ok || rc.PaidAt.After(prev.PaidAt) {
			receiptOf[rc.InvoiceID] = rc
		}
	}
	byID := make(map[string]billing.Invoice, len(invoices))
	for _, inv := range invoices {
		byID[inv.ID] = inv
	}
	type dated struct {
		at   time.Time
		item invoiceItem
	}
	all := make([]dated, 0, len(rows)+len(invoices))
	used := make(map[string]bool, len(rows))
	for _, c := range rows {
		item := invoiceItem{
			ID:       c.PromptID,
			Date:     c.CreatedAt.UTC().Format(time.RFC3339),
			Amount:   float64(c.AmountCents) / 100.0,
			Currency: firstNonEmptyStr(c.Currency, "USD"),
			Status:   ledgerHistoryStatus(c.Status),
			PlanID:   c.PlanID,
		}
		if inv, ok := byID[c.BillingInvoiceID]; ok && c.BillingInvoiceID != "" {
			used[inv.ID] = true
			withDocuments(&item, inv, receiptOf)
			if inv.State == billing.InvoiceStatePaid {
				item.Status = "paid" // billing settled it before the ledger caught up
			}
		}
		all = append(all, dated{at: c.CreatedAt, item: item})
	}
	for _, inv := range invoices {
		if used[inv.ID] || inv.State == billing.InvoiceStateDraft || inv.State == billing.InvoiceStateVoided {
			continue
		}
		if billing.IsPurchaseInvoiceSource(inv.SourceType) && inv.State != billing.InvoiceStatePaid {
			// A purchase invoice no checkout claimed was never put in front
			// of the payer (its checkout failed to open): not owed.
			continue
		}
		at := inv.IssuedAt
		if !inv.PaidAt.IsZero() {
			at = inv.PaidAt
		}
		item := invoiceItem{
			ID:       inv.ID,
			Date:     at.UTC().Format(time.RFC3339),
			Amount:   float64(inv.TotalMinor) / 100.0,
			Currency: firstNonEmptyStr(inv.Currency, "USD"),
			Status:   invoiceHistoryStatus(inv.State),
		}
		withDocuments(&item, inv, receiptOf)
		all = append(all, dated{at: at, item: item})
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].at.After(all[j].at) })
	if len(all) > limit {
		all = all[:limit]
	}
	out := make([]invoiceItem, 0, len(all))
	for _, d := range all {
		out = append(out, d.item)
	}
	return out
}

// withDocuments adds the invoice's number and the receipt (else invoice)
// link to a history item.
func withDocuments(item *invoiceItem, inv billing.Invoice, receiptOf map[string]billing.PaymentReceipt) {
	item.InvoiceID, item.Number = inv.ID, inv.Number
	item.HostedURL = inv.HostedURL
	if rc, ok := receiptOf[inv.ID]; ok {
		item.ReceiptNumber = rc.Number
		if rc.HostedURL != "" {
			item.HostedURL = rc.HostedURL
		}
	}
	item.PDFURL = item.HostedURL
}

// ledgerHistoryStatus is a checkout's history status.
func ledgerHistoryStatus(st billing.Status) string {
	switch st {
	case billing.StatusPaid:
		return "paid"
	case billing.StatusFailed:
		return "failed"
	default:
		return "pending"
	}
}

// invoiceHistoryStatus is a billing invoice's history status: paid, owed
// (pending) or cancelled by credit notes before any payment (failed).
func invoiceHistoryStatus(state string) string {
	switch state {
	case billing.InvoiceStatePaid:
		return "paid"
	case billing.InvoiceStateCredited:
		return "failed"
	default:
		return "pending"
	}
}

// --- GET /billing/usage-history ----------------------------------------

// UsageHistoryHandler returns a minimal weekly usage series for the billing panel.
// When match metrics are unavailable, returns an empty list (UI handles empty).
func UsageHistoryHandler(matches MatchSummarizer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		// Matches are keyed by the JWT sub (profile_id, the match key).
		candidateID := httpmw.ProfileIDFromContext(ctx)
		type week struct {
			Week      string `json:"week"`
			Delivered int    `json:"delivered"`
			Queued    int    `json:"queued"`
		}
		out := []week{}
		if matches != nil {
			queued, delivered, err := matches.SubscriptionSummary(ctx, candidateID, matching.ReadyFilter{})
			if err == nil {
				// Single current-week snapshot until we store weekly history.
				out = append(out, week{
					Week:      time.Now().UTC().Format("2006-01-02"),
					Delivered: delivered,
					Queued:    queued,
				})
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}

func firstNonEmptyStr(vs ...string) string {
	for _, v := range vs {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
