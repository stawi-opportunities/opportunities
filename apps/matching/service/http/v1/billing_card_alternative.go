package v1

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// --- GET /billing/checkout/alternative?ref= | ?plan= ------------------

// cardAlternativeResponse tells the web app how to start a card-in-USD
// checkout for one of the caller's own pending checkouts: Product is
// "plan" (POST /billing/checkout {plan_id, currency}) or "ats_report"
// (POST /me/tools/ats-report {currency}).
type cardAlternativeResponse struct {
	PromptID string `json:"prompt_id"`
	Product  string `json:"product"`
	PlanID   string `json:"plan_id"`
	Currency string `json:"currency"`
	Display  string `json:"display"`
}

// CardAlternativeHandler resolves the ref the hosted checkout hands back
// with (?checkout_alternative=card&checkout_ref=): our checkout id (chk_*,
// or billing's session ref for a subscription) or checkout's session ref,
// found only among the caller's own checkouts. It answers what to start to
// pay the same thing by card in USD, or 404 (not the caller's), 409 (paid,
// or no card in USD for it).
func CardAlternativeHandler(deps BillingLifecycleDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		ref := strings.TrimSpace(r.URL.Query().Get("ref"))
		plan := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("plan")))
		if (ref == "" && plan == "") || len(ref) > 128 || len(plan) > 64 {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "ref_required", "ref or plan is required")
			return
		}
		if deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "billing_unavailable", "checkout is not configured")
			return
		}
		profileID := httpmw.ProfileIDFromContext(ctx)
		var reader CandidateProfileReader
		if deps.Candidates != nil {
			reader = deps.Candidates
		}
		cand, err := loadCandidateByProfileID(ctx, reader, profileID)
		if err != nil {
			util.Log(ctx).WithError(err).WithField("profile_id", profileID).
				Error("billing/checkout/alternative: candidate lookup failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "candidate_lookup_failed", "could not load candidate")
			return
		}
		rows, err := deps.Store.ListByCandidate(ctx, ledgerKeysOf(cand, profileID), 50)
		if err != nil {
			util.Log(ctx).WithError(err).Warn("billing/checkout/alternative: list failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "list_failed", "could not load checkouts")
			return
		}
		var row billing.Checkout
		var ok bool
		if ref != "" {
			row, ok = checkoutByRef(rows, ref)
		} else {
			row, ok = latestPendingOfPlan(rows, plan)
		}
		if !ok {
			httpmw.ProblemJSON(w, http.StatusNotFound, "not_found", "no such checkout of yours")
			return
		}
		if row.Status == billing.StatusPaid {
			httpmw.ProblemJSON(w, http.StatusConflict, "already_paid", "this checkout is already paid")
			return
		}
		product, ok := billing.ProductByID(billing.PlanID(row.PlanID))
		kind := "plan"
		switch {
		case !ok || billing.IsPostingProduct(product.ID):
			ok = false
		case product.ID == billing.ATSReportProduct().ID:
			kind = "ats_report"
		}
		country := strings.TrimSpace(row.Country)
		if country == "" {
			country = EdgeCountry(r)
		}
		var usd billing.Price
		if ok {
			usd, err = billing.PriceIn(product, country, billing.CurrencyUSD)
			ok = err == nil
		}
		if !ok {
			httpmw.ProblemJSON(w, http.StatusConflict, "card_not_offered", "card in USD is not offered for this checkout")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cardAlternativeResponse{
			PromptID: row.PromptID,
			Product:  kind,
			PlanID:   row.PlanID,
			Currency: usd.Currency,
			Display:  billing.FormatPrice(usd.AmountMinor, usd.Currency),
		})
	}
}

// checkoutByRef finds a checkout by our id, by billing's session ref of an
// invoiced purchase, or by the hosted session ref in its pay page URL
// (…/c/<ref>).
func checkoutByRef(rows []billing.Checkout, ref string) (billing.Checkout, bool) {
	for _, c := range rows {
		if c.PromptID == ref || c.SessionRef() == ref {
			return c, true
		}
	}
	for _, c := range rows {
		page := strings.TrimRight(strings.SplitN(c.RedirectURL, "?", 2)[0], "/")
		if page != "" && strings.HasSuffix(page, "/c/"+ref) {
			return c, true
		}
	}
	return billing.Checkout{}, false
}

// latestPendingOfPlan is the caller's newest open (pending) checkout of a
// plan, for a hand-back that names the plan (a subscription whose billing
// session ref was not known when its link was made). Failed, refunded or
// replaced checkouts are skipped; a paid one met first is returned so the
// caller answers already_paid. rows are newest first.
func latestPendingOfPlan(rows []billing.Checkout, plan string) (billing.Checkout, bool) {
	for _, c := range rows {
		if !strings.EqualFold(c.PlanID, plan) {
			continue
		}
		if c.Status == billing.StatusPending || c.Status == billing.StatusPaid {
			return c, true
		}
	}
	return billing.Checkout{}, false
}
