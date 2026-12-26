package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/business/cvreport"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/cv"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// ATSReportDeps wires paid ATS report checkout + fulfillment.
type ATSReportDeps struct {
	DB      *sql.DB
	Scorer  *cv.Scorer
	Gateway billing.Gateway
	Store   *billing.Store
	Matches *matching.Store
	Notify  notificationv1connect.NotificationServiceClient
	// Template is the service-notification template for the report email.
	// Empty → DefaultTemplateATSReport.
	Template string
	// PublicSiteURL for return links in email.
	PublicSiteURL string
	// FreeTier limits an unpaid buyer's report to their free shortlist
	// unless free_tier.json atsReportFullMatches is true (nil fails closed).
	FreeTier *freetier.Gate
	// Phones and Markets pick a currency a method can collect from the
	// buyer (billing.ChoosePayerPrice); see CheckoutDeps.
	Phones  PayerPhones
	Markets billing.Markets
	// Starter starts a card-only checkout's payment at once on the payer's
	// tap (billing.StartDirectCheckout). nil: the checkout page starts it.
	Starter billing.SessionStarter
	// CheckoutPublicBaseURL reads session refs from checkout page URLs when
	// a result carries no BillingSessionRef (see CheckoutDeps).
	CheckoutPublicBaseURL string
}

func (d ATSReportDeps) reports() *cvreport.Service {
	return &cvreport.Service{DB: d.DB, Scorer: d.Scorer}
}

// DefaultTemplateATSReport is the notification template id for the paid report.
const DefaultTemplateATSReport = "template.opportunities.cv.ats_report"

// ATSReportCheckoutHandler serves POST /me/tools/ats-report.
// Starts a one-time hosted checkout at the plans.json price; after payment, fulfillment emails
// a comprehensive ATS report vs the candidate's matched preference jobs.
func ATSReportCheckoutHandler(deps ATSReportDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		ctx := r.Context()
		log := util.Log(ctx)
		candidateID := httpmw.CandidateFromContext(ctx)

		if deps.Gateway == nil || deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "billing_unavailable",
				"checkout is not configured")
			return
		}

		// Require some CV signal before charging.
		// Read the way the report will read it, so nobody pays for a report
		// that cannot be written.
		seekerCV, cerr := deps.reports().Read(ctx, candidateID)
		if cerr != nil {
			log.WithError(cerr).Error("ats-report: read CV failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "cv_read_failed", "could not read your CV; please try again")
			return
		}
		if !seekerCV.Scorable() {
			httpmw.ProblemJSON(w, http.StatusConflict, "cv_required",
				"upload or complete your CV on the Details tab before purchasing a report")
			return
		}

		// Optional body {"currency":"USD"}: card in USD; empty pays the local
		// price where mobile money can charge the caller, and rate_id is the
		// rate of the local price they were shown.
		var in struct {
			Currency string `json:"currency"`
			RateID   string `json:"rate_id"`
		}
		if body, rerr := io.ReadAll(io.LimitReader(r.Body, 4*1024)); rerr == nil && len(strings.TrimSpace(string(body))) > 0 {
			if jerr := json.Unmarshal(body, &in); jerr != nil {
				httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
				return
			}
		}
		product := billing.ATSReportProduct()
		country := EdgeCountry(r)
		rateID := strings.TrimSpace(in.RateID)
		reach := payerReach(ctx, country, candidateID, rateID, deps.Phones, deps.Markets)
		choice, perr := billing.ChoosePayerPrice(product, country, billing.PriceAsk{Currency: in.Currency, RateID: rateID}, reach)
		price := choice.Price
		if errors.Is(perr, billing.ErrPriceChanged) {
			writePriceChanged(w, price)
			return
		}
		if perr != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "currency_not_offered", currencyNotOffered(country))
			return
		}
		res, err := deps.Gateway.CreateCheckout(ctx, billing.CheckoutRequest{
			CandidateID: candidateID,
			ProfileID:   candidateID,
			Plan:        product,
			Country:     country,
			Price:       price,
		})
		if err != nil {
			log.WithError(err).Error("ats-report: create checkout failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "checkout_failed", "could not start checkout")
			return
		}
		if res.PromptID == "" {
			httpmw.ProblemJSON(w, http.StatusBadGateway, "checkout_failed",
				strings.TrimSpace(res.Error)+" — could not start checkout")
			return
		}

		amountMinor, currency := charged(res, price)
		persistStatus := res.Status
		if persistStatus == billing.StatusRedirect {
			persistStatus = billing.StatusPending
		}
		if perr := deps.Store.Create(ctx, billing.Checkout{
			PromptID:    res.PromptID,
			CandidateID: candidateID,
			PlanID:      string(product.ID),
			Route:       string(res.Route),
			Status:      persistStatus,
			AmountCents: amountMinor,
			Currency:    currency,
			Country:     country,
			RedirectURL: res.RedirectURL,
			Error:       res.Error,
			// Invoiced in billing: the session the payment is read from.
			Kind:              res.Kind,
			BillingInvoiceID:  res.BillingInvoiceID,
			BillingSessionRef: res.BillingSessionRef,
		}.PricedAt(price)); perr != nil {
			log.WithError(perr).Error("ats-report: persist checkout failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "checkout_persist_failed",
				"could not record checkout")
			return
		}
		billing.StartDirectCheckout(ctx, deps.Starter, deps.CheckoutPublicBaseURL, res)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":           true,
			"product_id":   string(product.ID),
			"amount_usd":   product.Amount,
			"usd_cents":    product.USDCents,
			"currency":     currency,
			"amount_minor": amountMinor,
			"display":      billing.FormatPrice(amountMinor, currency),
			"status":       string(res.Status),
			"redirect_url": res.RedirectURL,
			"prompt_id":    res.PromptID,
			"message":      "Complete payment to receive your ATS report by email.",
		})
	}
}

// ATSReportFulfiller implements billing.OneTimeFulfiller for ats_report.
type ATSReportFulfiller struct {
	Deps ATSReportDeps
}

// FulfillOneTime generates the match-aware ATS report and emails HTML.
func (f *ATSReportFulfiller) FulfillOneTime(ctx context.Context, candidateID, productID, promptID string) error {
	if productID != string(billing.ProductATSReport) {
		return nil
	}
	log := util.Log(ctx).WithField("candidate_id", candidateID).WithField("prompt_id", promptID)
	deps := f.Deps
	if deps.Scorer == nil {
		return nil
	}

	overall, seekerCV, err := deps.reports().Report(ctx, candidateID)
	if err != nil {
		return fmt.Errorf("ats report: %w", err)
	}
	if overall == nil {
		log.Warn("ats-report fulfill: no CV text")
		return nil
	}

	jobs, limited, locked, err := ATSReportJobs(ctx, deps, candidateID, 15)
	if err != nil {
		return err
	}
	report := cv.BuildMatchAwareReport(overall, seekerCV.Text, jobs)
	if limited {
		report.LimitToFreeTier(locked)
	}
	htmlDoc := cv.RenderMatchAwareHTML(report)

	// Persist last report score on profile for UI badge.
	if deps.DB != nil {
		raw, _ := json.Marshal(report)
		_, _ = deps.DB.ExecContext(ctx, `
UPDATE candidate_profiles SET
  cv_score = $2,
  cv_report_json = $3::jsonb,
  cv_scored_at = NOW(),
  cv_scored_version = $4,
  updated_at = NOW()
WHERE `+domain.CandidateKeyWhere,
			candidateID, overall.OverallScore, string(raw), overall.CVVersion)
	}

	if deps.Notify == nil {
		log.Warn("ats-report fulfill: notify client nil — report generated but not emailed")
		return nil
	}
	profileID := notify.ProfileID(ctx, deps.DB, candidateID)
	tpl := strings.TrimSpace(deps.Template)
	if tpl == "" {
		tpl = DefaultTemplateATSReport
	}
	// service-notification templates render variables; include full HTML as
	// attachment body + summary fields. If the template only supports body
	// vars, operators map report_html / report_attachment_html accordingly.
	vars := map[string]any{
		"overall_score": overall.OverallScore,
		"jobs_scored":   report.JobsScored,
		"target_role":   overall.TargetRole,
		// A trusted (_html) variable: rendered as markup, so sanitised here
		// (the report is built from CV and AI output). The email variant
		// carries inline styles the sanitiser keeps; the attachment is the
		// full document.
		"report_html":            notify.SanitizeHTML(cv.RenderMatchAwareEmailHTML(report)),
		"report_attachment_html": htmlDoc,
		"attachment_filename":    "stawicv-ats-report.html",
		"prompt_id":              promptID,
	}
	// No score, no WhatsApp template: service-notification sends the email.
	if score := notify.WANumber(float64(overall.OverallScore)); score != "" {
		vars[notify.WAKeyScore] = score
	}
	if limited {
		vars["locked_count"] = locked
	} else {
		vars["avg_match_fit"] = report.AvgMatchFit
	}
	if deps.PublicSiteURL != "" {
		vars["dashboard_url"] = strings.TrimRight(deps.PublicSiteURL, "/") + "/dashboard/#cv"
	}
	err = notify.Send(ctx, deps.Notify, notify.Message{
		Template:    tpl,
		ProfileID:   profileID,
		Variables:   vars,
		Priority:    notificationv1.PRIORITY_HIGH,
		PrioritySet: true,
	})
	if err != nil {
		log.WithError(err).Error("ats-report fulfill: email failed")
		return err
	}
	log.WithField("score", overall.OverallScore).WithField("jobs", report.JobsScored).
		Info("ats-report fulfill: emailed")
	return nil
}

// ATSReportJobs loads the matched jobs the ATS report covers. For an unpaid
// buyer (unless atsReportFullMatches) that is only their free shortlist,
// without scores or apply links (limited), plus how many are locked.
func ATSReportJobs(ctx context.Context, deps ATSReportDeps, candidateID string, limit int) (jobs []cv.MatchedJob, limited bool, locked int, err error) {
	view, err := deps.FreeTier.View(ctx, candidateID, candidateID)
	if err != nil {
		return nil, false, 0, fmt.Errorf("ats report: free tier: %w", err)
	}
	if view.Paid || view.Limits.ATSReportFullMatches {
		return loadMatchedJobs(ctx, deps, candidateID, limit, nil), false, 0, nil
	}
	jobs = loadMatchedJobs(ctx, deps, candidateID, limit, view.Unlocked())
	kept := jobs[:0]
	for _, j := range jobs {
		if view.Allows(j.OpportunityID) {
			j.Score, j.ApplyURL = 0, ""
			kept = append(kept, j)
		}
	}
	return kept, true, view.LockedCount, nil
}

// loadMatchedJobs reads the candidate's top matches; only, when non-nil,
// limits them to those opportunities.
func loadMatchedJobs(ctx context.Context, deps ATSReportDeps, candidateID string, limit int, only []string) []cv.MatchedJob {
	out := make([]cv.MatchedJob, 0, limit)
	if deps.Matches != nil {
		page, err := deps.Matches.ListByCandidate(ctx, matching.ListByCandidateParams{
			CandidateID:       candidateID,
			Limit:             limit,
			OnlyOpportunities: only,
		})
		if err == nil {
			n := 0
			for _, m := range page.Items {
				if n >= limit {
					break
				}
				title, company, snippet := opportunitySnippet(ctx, deps.DB, m.OpportunityID)
				out = append(out, cv.MatchedJob{
					OpportunityID: m.OpportunityID,
					Title:         title,
					Company:       company,
					Score:         m.Score,
					ApplyURL:      m.ApplyURL,
					Snippet:       snippet,
				})
				n++
			}
			return out
		}
	}
	// Fallback SQL if Match store unavailable. Like ListByCandidate, it
	// leaves out closed listings and those the candidate marked "not for me"
	// (the filter needs the candidate bound: feedback RLS).
	if deps.DB == nil {
		return out
	}
	err := matching.InCandidateFeedbackScope(ctx, deps.DB, candidateID, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `
SELECT m.opportunity_id, m.score,
       COALESCE(o.title,''), COALESCE(o.issuing_entity,''), COALESCE(o.apply_url,''),
       COALESCE(o.description,'')
FROM candidate_matches m
JOIN opportunities o ON o.canonical_id = m.opportunity_id AND `+matching.OpenListingSQL("o")+`
WHERE m.candidate_id = $1 AND m.status NOT IN ('dismissed', 'retired')`+matching.NotForMeFilter("$1", "m.opportunity_id")+`
ORDER BY m.score DESC
LIMIT $2`, candidateID, limit)
		if err != nil {
			return err
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var id, title, company, apply, desc string
			var score float64
			if err := rows.Scan(&id, &score, &title, &company, &apply, &desc); err != nil {
				continue
			}
			out = append(out, cv.MatchedJob{
				OpportunityID: id,
				Title:         title,
				Company:       company,
				Score:         score,
				ApplyURL:      apply,
				Snippet:       title + "\n" + stripHTMLLite(desc),
			})
		}
		return rows.Err()
	})
	if err != nil {
		util.Log(ctx).WithError(err).WithField("candidate_id", candidateID).Warn("ats-report: matched jobs unavailable")
	}
	return out
}

func opportunitySnippet(ctx context.Context, db *sql.DB, opportunityID string) (title, company, snippet string) {
	if db == nil || opportunityID == "" {
		return "", "", ""
	}
	var desc string
	err := db.QueryRowContext(ctx, `
SELECT COALESCE(title,''), COALESCE(issuing_entity,''), COALESCE(description,'')
FROM opportunities WHERE canonical_id = $1 LIMIT 1`, opportunityID).Scan(&title, &company, &desc)
	if err != nil {
		return "", "", ""
	}
	plain := stripHTMLLite(desc)
	if len(plain) > 2000 {
		plain = plain[:2000]
	}
	return title, company, title + "\n" + company + "\n" + plain
}
