package v1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// SubscriptionRenewer pays a paused subscription's outstanding renewal.
// *billing.Renewer implements it.
type SubscriptionRenewer interface {
	Renew(ctx context.Context, t billing.RenewTarget) (billing.RenewResult, error)
}

// RenewDeps powers POST /billing/renew.
type RenewDeps struct {
	Candidates CandidateProfileReader
	// Renewer is nil when billing subscriptions are not configured: the
	// route then answers 503.
	Renewer SubscriptionRenewer
}

// renewResponse is the SPA envelope for POST /billing/renew. Status
// "redirect": send the browser to RedirectURL (stash PromptID to poll
// GET /billing/checkout/status on return, like a checkout). "active": the
// plan is restored (AccessUntil is the new period end). "confirming":
// billing has the payment and restores the plan within moments.
type renewResponse struct {
	Status      string `json:"status"`
	RedirectURL string `json:"redirect_url,omitempty"`
	PromptID    string `json:"prompt_id,omitempty"`
	AccessUntil string `json:"access_until,omitempty"`
}

// RenewHandler serves POST /billing/renew (auth'd): a paused subscriber
// pays the outstanding renewal of their subscription. Billing reactivates
// it on payment for a full month from that moment; the plan is restored
// by the billed event, the checkout status poll or the reconciler.
//
//	409 not_paused             no paused subscription
//	409 payment_in_progress    a payment of the renewal awaits approval
//	409 no_outstanding_invoice billing has no renewal to collect yet
//	409 plan_ended             billing cancelled or expired the plan
func RenewHandler(deps RenewDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		ctx := r.Context()
		profileID := httpmw.ProfileIDFromContext(ctx)
		log := util.Log(ctx).WithField("profile_id", profileID)
		if deps.Renewer == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "billing_unavailable",
				"renewals are not available right now — try again shortly")
			return
		}
		cand, err := loadCandidateByProfileID(ctx, deps.Candidates, profileID)
		if err != nil {
			log.WithError(err).Error("billing/renew: candidate lookup failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "candidate_lookup_failed", "could not load candidate")
			return
		}
		if cand == nil || !cand.HasBillingSubscription() || !billing.Paused(string(cand.Subscription)) {
			httpmw.ProblemJSON(w, http.StatusConflict, "not_paused", "you have no paused plan to renew")
			return
		}
		res, err := deps.Renewer.Renew(ctx, billing.RenewTarget{
			CandidateID:           cand.ID,
			PlanID:                cand.PlanID,
			BillingSubscriptionID: cand.BillingSubscriptionID,
		})
		switch {
		case errors.Is(err, billing.ErrRenewalInFlight):
			httpmw.ProblemJSON(w, http.StatusConflict, "payment_in_progress",
				"a payment for your renewal is waiting: approve the request on your phone, or try again in a few minutes")
			return
		case errors.Is(err, billing.ErrNoOutstandingRenewal):
			httpmw.ProblemJSON(w, http.StatusConflict, "no_outstanding_invoice",
				"your renewal is not ready to pay yet — try again in a few minutes")
			return
		case errors.Is(err, billing.ErrPlanEnded):
			// The row may have been restored meanwhile (a payment landed):
			// the stored plan, read again, has the last word.
			if now, rErr := loadCandidateByProfileID(ctx, deps.Candidates, profileID); rErr == nil &&
				now != nil && billing.Entitled(string(now.Subscription)) {
				out := renewResponse{Status: billing.RenewActive}
				if now.CurrentPeriodEnd != nil {
					out.AccessUntil = now.CurrentPeriodEnd.UTC().Format(time.RFC3339)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(out)
				return
			}
			httpmw.ProblemJSON(w, http.StatusConflict, "plan_ended",
				"this plan has ended — choose a plan to subscribe again")
			return
		case errors.Is(err, billing.ErrGatewayUnavailable):
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "billing_unavailable",
				"renewals are not available right now — try again shortly")
			return
		case err != nil:
			log.WithError(err).WithField("candidate_id", cand.ID).Error("billing/renew: renewal failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "renew_failed", "could not start the renewal — try again shortly")
			return
		}
		out := renewResponse{Status: res.Status, RedirectURL: res.PageURL, PromptID: res.SessionRef}
		if !res.PeriodEnd.IsZero() {
			out.AccessUntil = res.PeriodEnd.UTC().Format(time.RFC3339)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	}
}
