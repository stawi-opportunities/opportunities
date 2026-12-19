package v1

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// --- GET /billing/plans (public) ---------------------------------------

// billingPlan mirrors ui/app/src/api/billing.ts BillingPlan.
// Amount is major units (11 = US$11); USDCents is minor units (1100 = US$11).
// Pricing pages must format with usd_cents/100 (or amount as-is) — never amount/100.
// Price is what the caller is charged by default; Prices lists every way
// they may pay, the default first. About is roughly what the US dollar price
// is in the caller's own currency, for a card payment.
type billingPlan struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Interval    string         `json:"interval"`
	Amount      int            `json:"amount"`
	Currency    string         `json:"currency"`
	USDCents    int            `json:"usd_cents"`
	Price       billingPrice   `json:"price"`
	Prices      []billingPrice `json:"prices"`
	About       string         `json:"about,omitempty"`
}

// billingPrice mirrors ui/app/src/api/billing.ts BillingPrice: a charge in
// one currency. AmountMinor is hundredths of the currency unit; Display is
// the amount as the payer reads it ("KES 1,433", "US$11").
// Preferred marks the price in the signed-in caller's preferred currency
// (when their country is offered it). RateID names the exchange rate of a
// local amount: a checkout that sends it back is charged exactly this
// amount, or answers price_changed.
type billingPrice struct {
	AmountMinor int64    `json:"amount_minor"`
	Currency    string   `json:"currency"`
	Display     string   `json:"display"`
	Methods     []string `json:"methods"`
	Preferred   bool     `json:"preferred,omitempty"`
	RateID      string   `json:"rate_id,omitempty"`
}

func priceOf(p billing.Price) billingPrice {
	return billingPrice{
		AmountMinor: p.AmountMinor,
		Currency:    p.Currency,
		Display:     billing.FormatPrice(p.AmountMinor, p.Currency),
		Methods:     p.Methods,
		RateID:      p.Rate.RateID,
	}
}

// planOf prices p for a caller in country. Price is what a checkout that
// names no currency charges (billing.ChoosePayerPrice): the caller's
// preferred currency when their country is offered it and a method can
// collect it from them, else the country's default when one can, else USD
// by card. Prices keep the country default first.
func planOf(p billing.Plan, country, preferred string, reach billing.PayerReach) billingPlan {
	options := reach.PriceOptions(p, country)
	prices := make([]billingPrice, len(options))
	for i, o := range options {
		prices[i] = priceOf(o)
	}
	def := prices[0]
	if choice, err := billing.ChoosePayerPrice(p, country, billing.PriceAsk{Preferred: preferred}, reach); err == nil {
		for i := range prices {
			if prices[i].Currency == choice.Currency {
				prices[i].Preferred = choice.Preferred
				def = prices[i]
			}
		}
	}
	about := ""
	if len(options) == 1 {
		// Beside an exact local price a rough one would only confuse.
		about = reach.Rates.About(country, int64(p.USDCents))
	}
	return billingPlan{
		ID:          string(p.ID),
		Name:        p.Name,
		Description: p.Description,
		Interval:    p.Interval,
		Amount:      p.Amount,
		Currency:    p.Currency,
		USDCents:    p.USDCents,
		Price:       def,
		Prices:      prices,
		About:       about,
	}
}

// billingPlansResponse mirrors ui/app/src/api/billing.ts BillingPlansResponse.
// Currency is the caller's default charge currency; ATSReport is the
// one-time CV report and Posts the job post products (one post of each
// length on sale) priced for the caller. PreferredCurrency is the signed-in
// caller's preferred currency when their country is offered it (and then
// Currency too), else empty.
type billingPlansResponse struct {
	Country           string        `json:"country"`
	Currency          string        `json:"currency"`
	PreferredCurrency string        `json:"preferred_currency,omitempty"`
	Route             string        `json:"route"`
	Plans             []billingPlan `json:"plans"`
	ATSReport         billingPlan   `json:"ats_report"`
	Posts             []billingPlan `json:"posts"`
}

// CurrencyPreference is the signed-in caller's preferred currency: "" when
// they have none or it cannot be read (pricing then falls back to the
// country default; a failed read never fails the request).
// *preferences.Store implements it.
type CurrencyPreference interface {
	PreferredCurrency(ctx context.Context, profileID string) string
}

// PlansDeps bundles what the plans handler needs; the zero value serves
// everyone the country prices.
type PlansDeps struct {
	// Preferences reads the signed-in caller's preferred currency. The
	// route is public: wrap it in httpmw.OptionalCandidateAuth so a caller
	// with a token is known. nil: country prices only.
	Preferences CurrencyPreference
	// Phones and Markets decide whether the local price is one a method can
	// collect from the caller (see payerReach). Markets' rates also give the
	// approximate local value of a card price.
	Phones  PayerPhones
	Markets billing.Markets
}

// PayerPhones reads the phone numbers on the signed-in caller's own
// profile (nil when none or unreadable). *preferences.Store implements it.
type PayerPhones interface {
	PayerPhones(ctx context.Context, profileID string) []string
}

// payerReach is what decides which methods can charge the caller in
// country: the phones on their profile (anonymous when profileID is empty),
// where mobile money collects now and at what rates. rateID is the rate of
// the amount they were shown, if any.
func payerReach(ctx context.Context, country, profileID, rateID string, phones PayerPhones, markets billing.Markets) billing.PayerReach {
	reach := billing.PayerReach{Anonymous: profileID == "", Market: markets.For(ctx, country, rateID)}
	if _, ok := reach.LocalRate(country); ok && profileID != "" && phones != nil {
		reach.Phones = phones.PayerPhones(ctx, profileID)
	}
	return reach
}

// writePriceChanged answers a purchase whose shown local amount can no
// longer be charged (billing.ErrPriceChanged): nothing was started, and the
// body holds the price to show before the buyer confirms. The detail starts
// with the code: clients may keep only the first bytes of a problem.
func writePriceChanged(w http.ResponseWriter, price billing.Price) {
	httpmw.ProblemJSONExtra(w, http.StatusConflict, "price_changed",
		"price_changed: the price is now "+billing.FormatPrice(price.AmountMinor, price.Currency),
		map[string]any{"price": priceOf(price)})
}

// currencyNotOffered is the detail of a refused currency.
func currencyNotOffered(country string) string {
	if local := billing.LocalCurrency(country); local != "" {
		return "pay in " + local + " by mobile money, or by card in USD"
	}
	return "pay by card in USD"
}

// preferredCurrency is the signed-in caller's preferred currency ("" for
// an anonymous caller or none).
func preferredCurrency(ctx context.Context, prefs CurrencyPreference) string {
	if prefs == nil {
		return ""
	}
	profileID, ok := httpmw.ProfileIDFromContextOptional(ctx)
	if !ok {
		return ""
	}
	return prefs.PreferredCurrency(ctx, profileID)
}

// EdgeCountry is the payer's country as the edge reports it (CF-IPCountry,
// ISO 3166-1 alpha-2). Cloudflare sets the header and overwrites any value
// a client sends, and the API is reachable only through the Cloudflare
// tunnel, so it can be trusted to price a checkout.
func EdgeCountry(r *http.Request) string {
	return strings.ToUpper(strings.TrimSpace(r.Header.Get("CF-IPCountry")))
}

// PlansHandler serves GET /billing/plans. Public — anonymous callers get
// the plan catalog priced for their country (CF-IPCountry); a signed-in
// caller (bearer token) gets the same, with their preferred currency as
// the default where their country is offered it. Also returns the payment
// route (always the hosted checkout).
func PlansHandler(deps PlansDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		country := EdgeCountry(r)
		preferred := preferredCurrency(r.Context(), deps.Preferences)
		profileID, _ := httpmw.ProfileIDFromContextOptional(r.Context())
		reach := payerReach(r.Context(), country, profileID, "", deps.Phones, deps.Markets)
		plans := billing.Catalog()
		priced := func(p billing.Plan) billingPlan {
			return planOf(p, country, preferred, reach)
		}
		ats := priced(billing.ATSReportProduct())
		out := billingPlansResponse{
			Country:   country,
			Route:     string(billing.RouteCheckout),
			Plans:     make([]billingPlan, 0, len(plans)),
			ATSReport: ats,
		}
		for _, p := range plans {
			out.Plans = append(out.Plans, priced(p))
		}
		for _, p := range billing.Posting().Products() {
			out.Posts = append(out.Posts, priced(p.Plan))
		}
		out.Currency = ats.Price.Currency
		if len(out.Plans) > 0 {
			out.Currency = out.Plans[0].Price.Currency
		}
		if len(out.Plans) > 0 && out.Plans[0].Price.Preferred {
			out.PreferredCurrency = out.Plans[0].Price.Currency
		}
		w.Header().Set("Content-Type", "application/json")
		// Priced per caller country (and, signed in, per caller): shared
		// caches must not serve one caller's prices to another.
		w.Header().Set("Cache-Control", "private")
		w.Header().Set("Vary", "CF-IPCountry, Authorization")
		_ = json.NewEncoder(w).Encode(out)
	}
}

// --- POST /billing/checkout (auth'd) -----------------------------------

// CheckoutDeps bundles what the checkout handler needs.
type CheckoutDeps struct {
	Gateway billing.Gateway
	// Store persists the pending checkout. nil → the handler still calls
	// the gateway but skips persistence (degraded: the reconciler/poller
	// can't see the checkout). Production always wires it.
	Store *billing.Store
	// Candidates resolves (creating when missing) the caller's job-seeker
	// row, whose id keys the ledger and activation. Holders of a pass that
	// does not end within billing.RenewalOpensBefore are refused a new
	// checkout so the dashboard never re-prompts payment after success.
	// nil: the ledger is keyed by the profile id (tests only).
	Candidates CandidateEnsurer
	// Subscriptions starts monthly plans in service-billing. nil: monthly
	// plans are sold as one-month passes on Gateway (billing subscriptions
	// not configured on this deploy).
	Subscriptions *billing.SubscriptionCheckout
	// Preferences reads the caller's preferred currency, the default of a
	// checkout that names none (when their country is offered it). nil:
	// the country default.
	Preferences CurrencyPreference
	// Phones and Markets pick the currency a method can collect from the
	// caller (billing.ChoosePayerPrice). The zero Markets: mobile money
	// counts as unavailable and everyone pays by card in USD.
	Phones  PayerPhones
	Markets billing.Markets
	// Starter starts a monthly plan's payment on the hosted checkout as
	// soon as the payer taps Upgrade (billing.StartsDirect): the mobile
	// money prompt goes out, or the card processor's page opens, without
	// a tap on the checkout page. CheckoutPublicBaseURL is the checkout
	// page origin its session refs are read from ("" = any host). nil:
	// the payer starts the payment on the checkout page.
	Starter               billing.SessionStarter
	CheckoutPublicBaseURL string
}

// CandidateEnsurer returns the job-seeker row for a profile, creating it
// when missing. *repository.CandidateRepository implements it.
type CandidateEnsurer interface {
	EnsureByProfileID(ctx context.Context, profileID string) (*domain.CandidateProfile, error)
}

// checkoutInput is the SPA body for POST /billing/checkout. Currency is
// optional: "USD" pays by card in USD where the caller's country offers it
// (the prices of /billing/plans); empty is the caller's preferred currency
// where their country is offered it, else the country's default.
type checkoutInput struct {
	PlanID   string `json:"plan_id"`
	Email    string `json:"email"`
	Phone    string `json:"phone"`
	Currency string `json:"currency"`
	// RateID is the rate_id of the local price the caller was shown. With
	// it the amount shown is charged, or the answer is price_changed and
	// nothing starts. Without it a local payment is never started at once:
	// the caller sees its amount on the pay page first.
	RateID string `json:"rate_id"`
}

// checkoutResponse is the SPA envelope for POST /billing/checkout.
// Happy path: status=redirect + redirect_url → browser goes to the hosted checkout page.
type checkoutResponse struct {
	Status         string `json:"status"`
	Route          string `json:"route"`
	RedirectURL    string `json:"redirect_url"`
	PromptID       string `json:"prompt_id"`
	SubscriptionID string `json:"subscription_id"`
	PlanID         string `json:"plan_id"`
	Error          string `json:"error"`
	// AmountMinor / Currency are what the payer is charged; Amount is the
	// same in major units.
	AmountMinor int64   `json:"amount_minor"`
	Amount      float64 `json:"amount"`
	Currency    string  `json:"currency"`
	Country     string  `json:"country"`
}

// CheckoutHandler serves POST /billing/checkout (auth'd).
//
// Required steps:
//  1. Validate plan
//  2. Gateway.CreateCheckout (hosted checkout session)
//  3. Persist checkout ledger row (best-effort)
//  4. Return {status, redirect_url, prompt_id} for the SPA
func CheckoutHandler(deps CheckoutDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			httpmw.ProblemJSON(w, http.StatusMethodNotAllowed, "method_not_allowed", "use POST")
			return
		}
		ctx := r.Context()
		log := util.Log(ctx)
		// JWT sub = platform profile_id (person). Job-seeker is a linked role.
		profileID := httpmw.ProfileIDFromContext(ctx)

		// Product-local job-seeker id for ledger/activation (not the profile).
		candidateID := profileID
		if deps.Candidates != nil {
			cand, cerr := deps.Candidates.EnsureByProfileID(ctx, profileID)
			if cerr != nil || cand == nil {
				log.WithError(cerr).WithField("profile_id", profileID).
					Error("billing/checkout: candidate lookup failed")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "candidate_lookup_failed", "could not load candidate")
				return
			}
			candidateID = cand.ID
			if cand.HasBillingSubscription() && billing.Paused(string(cand.Subscription)) {
				// Paying the paused subscription's renewal restores it; a
				// second subscription would charge the payer twice.
				httpmw.ProblemJSON(w, http.StatusConflict, "plan_paused",
					"your plan is paused; renew it from your dashboard to continue")
				return
			}
			if cand.HasBillingSubscription() && billing.Suspended(string(cand.Subscription)) {
				// A card dispute is open on the subscription: access comes
				// back when it is resolved; a new purchase would sidestep it.
				httpmw.ProblemJSON(w, http.StatusConflict, "plan_suspended",
					"your plan is on hold while a card dispute on your payment is open")
				return
			}
			if cand.HasBillingSubscription() && billing.Entitled(string(cand.Subscription)) {
				httpmw.ProblemJSON(w, http.StatusConflict, "already_subscribed",
					"your plan renews every month; manage it under Billing on your dashboard")
				return
			}
			if billing.Entitled(string(cand.Subscription)) && !billing.RenewalOpen(cand.CurrentPeriodEnd, time.Now()) {
				httpmw.ProblemJSON(w, http.StatusConflict, "already_subscribed",
					"your pass is active; you can buy the next month in the last week of this one")
				return
			}
		}

		body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024))
		if err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "body_read_failed", "could not read request body")
			return
		}
		var in checkoutInput
		if err := json.Unmarshal(body, &in); err != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_json", "request body is not valid JSON")
			return
		}

		plan, ok := billing.PlanByID(billing.PlanID(strings.ToLower(strings.TrimSpace(in.PlanID))))
		if !ok {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "invalid_plan", "plan must be one of: starter, pro, managed")
			return
		}

		// Platform invariant: JWT sub === profile_id (CandidateFromContext).
		// Checkout calls ProfileService.GetById(profile_id); contacts[].detail
		// holds email/phone. Do not invent contact fields here.
		country := EdgeCountry(r)
		preferred := ""
		if strings.TrimSpace(in.Currency) == "" {
			preferred = preferredCurrency(ctx, deps.Preferences)
		}
		rateID := strings.TrimSpace(in.RateID)
		reach := payerReach(ctx, country, profileID, rateID, deps.Phones, deps.Markets)
		choice, perr := billing.ChoosePayerPrice(plan, country,
			billing.PriceAsk{Currency: in.Currency, Preferred: preferred, RateID: rateID}, reach)
		price := choice.Price
		if errors.Is(perr, billing.ErrPriceChanged) {
			writePriceChanged(w, price)
			return
		}
		if perr != nil {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "currency_not_offered", currencyNotOffered(country))
			return
		}
		creq := billing.CheckoutRequest{
			CandidateID: candidateID, // product-local job seeker (activation key)
			ProfileID:   profileID,   // JWT sub → ProfileService contacts
			Plan:        plan,
			Country:     country,
			Price:       price,
		}
		var res billing.CheckoutResult
		subscription := plan.Recurring() && deps.Subscriptions != nil
		if subscription {
			// By card, a subscription in billing; by mobile money, one month.
			res, err = deps.Subscriptions.Start(ctx, creq)
		} else {
			res, err = deps.Gateway.CreateCheckout(ctx, creq)
		}
		if errors.Is(err, billing.ErrPaymentInProgress) {
			httpmw.ProblemJSON(w, http.StatusConflict, "payment_in_progress",
				"a payment is already in progress: approve or decline the request on your phone, then try again; if you have paid, your plan starts in a moment")
			return
		}
		if errors.Is(err, billing.ErrGatewayUnavailable) {
			log.WithError(err).WithField("currency", price.Currency).Warn("billing/checkout: billing unavailable")
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "billing_unavailable", "payment provider is not configured")
			return
		}
		if err != nil {
			log.WithError(err).WithField("profile_id", profileID).
				WithField("candidate_id", candidateID).
				Error("billing/checkout: gateway create failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "checkout_failed", "could not start checkout")
			return
		}

		amountMinor, currency := charged(res, price)
		// Ledger powers webhook activation + status poll. Without a store row
		// activation is impossible — fail the request (never return redirect only).
		if res.PromptID != "" {
			if deps.Store == nil {
				log.WithField("prompt_id", res.PromptID).
					Error("billing/checkout: gateway ok but checkout store is nil")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "checkout_store_unavailable",
					"could not record checkout — try again shortly")
				return
			}
			persistStatus := res.Status
			if persistStatus == billing.StatusRedirect {
				persistStatus = billing.StatusPending
			}
			if perr := deps.Store.Create(ctx, billing.Checkout{
				PromptID:              res.PromptID,
				CandidateID:           candidateID,
				PlanID:                string(plan.ID),
				Route:                 string(res.Route),
				Status:                persistStatus,
				SubscriptionID:        ledgerSubscriptionOf(res),
				AmountCents:           amountMinor,
				Currency:              currency,
				Country:               country,
				RedirectURL:           res.RedirectURL,
				Error:                 res.Error,
				Kind:                  res.Kind,
				BillingInvoiceID:      res.BillingInvoiceID,
				BillingSessionRef:     res.BillingSessionRef,
				BillingSubscriptionID: billingSubscriptionOf(res),
			}.PricedAt(price)); perr != nil {
				log.WithError(perr).WithField("prompt_id", res.PromptID).
					Error("billing/checkout: persist pending checkout failed")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "checkout_persist_failed",
					"could not record checkout — try again shortly")
				return
			}
		}

		if currency == billing.CurrencyUSD || rateID != "" {
			startDirect(ctx, deps, res)
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(checkoutResponse{
			Status:         string(res.Status),
			Route:          string(res.Route),
			RedirectURL:    res.RedirectURL,
			PromptID:       res.PromptID,
			SubscriptionID: res.SubscriptionID,
			PlanID:         string(plan.ID),
			Error:          res.Error,
			AmountMinor:    amountMinor,
			Amount:         float64(amountMinor) / 100,
			Currency:       currency,
			Country:        country,
		})
	}
}

// startDirect asks the hosted checkout to start the payment of a monthly
// plan's checkout now, from the payer's own tap (billing.StartsDirect).
// Best effort: whatever checkout answers, the payer is sent to the same
// page, which shows the started payment, or lets them start it.
func startDirect(ctx context.Context, deps CheckoutDeps, res billing.CheckoutResult) {
	if deps.Starter == nil || !billing.StartsDirect(res) {
		return
	}
	log := util.Log(ctx).WithField("prompt_id", res.PromptID)
	ref, ok := billing.HostedSessionRef(res.RedirectURL, deps.CheckoutPublicBaseURL)
	if !ok {
		log.Warn("billing/checkout: pay page is not a checkout session page; payment not started")
		return
	}
	log = log.WithField("session_ref", ref)
	started, err := deps.Starter.StartSession(ctx, ref)
	if errors.Is(err, billing.ErrStartNotConfigured) {
		return // StartSession logged it once
	}
	if err != nil {
		log.WithError(err).Warn("billing/checkout: could not start the payment; the pay page starts it")
		return
	}
	log.WithField("outcome", started.Outcome).Info("billing/checkout: payment started on the hosted checkout")
}

// charged is what a checkout charges: the gateway's amount, else the price
// it was asked for.
func charged(res billing.CheckoutResult, price billing.Price) (int64, string) {
	if res.AmountMinor > 0 && strings.TrimSpace(res.Currency) != "" {
		return res.AmountMinor, strings.ToUpper(strings.TrimSpace(res.Currency))
	}
	return price.AmountMinor, price.Currency
}

// billingSubscriptionOf is the billing subscription a checkout started.
func billingSubscriptionOf(res billing.CheckoutResult) string {
	if res.Kind == billing.KindSubscription {
		return res.SubscriptionID
	}
	return ""
}

// ledgerSubscriptionOf is the provider id the ledger's subscription_id
// keeps for a hosted (non-billing) checkout.
func ledgerSubscriptionOf(res billing.CheckoutResult) string {
	if res.Kind == billing.KindSubscription {
		return ""
	}
	return res.SubscriptionID
}

// --- GET /billing/checkout/status (auth'd) -----------------------------

// CheckoutStatusDeps bundles what the status poller needs.
type CheckoutStatusDeps struct {
	Gateway billing.Gateway
	Store   *billing.Store
	// Activator is optional. When set, a poll that observes a terminal
	// state drives activation inline, so a candidate who never receives a
	// webhook is activated the moment the dashboard polls a paid status.
	Activator *billing.Activator
	// Candidates resolves the caller's job-seeker row: a checkout belongs
	// to the caller when its candidate_id is that row's id or, for older
	// ledger rows, the caller's profile id. nil: profile id only.
	Candidates CandidateProfileReader
}

// checkoutStatusResponse mirrors ui/app/src/api/billing.ts CheckoutStatusResponse.
type checkoutStatusResponse struct {
	Status         string `json:"status"`
	RedirectURL    string `json:"redirect_url"`
	SubscriptionID string `json:"subscription_id"`
	Error          string `json:"error"`
}

// CheckoutStatusHandler serves GET /billing/checkout/status?prompt_id=...
// Authenticated. It verifies the checkout belongs to the calling candidate
// (so one candidate can't poll another's payment), polls the gateway for
// the live status, and — when terminal and an Activator is wired — flips
// the subscription inline.
func CheckoutStatusHandler(deps CheckoutStatusDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		log := util.Log(ctx)
		profileID := httpmw.ProfileIDFromContext(ctx)

		promptID := strings.TrimSpace(r.URL.Query().Get("prompt_id"))
		if promptID == "" {
			httpmw.ProblemJSON(w, http.StatusBadRequest, "missing_prompt_id", "prompt_id query parameter is required")
			return
		}

		// Ownership is enforced via the stored checkout below, so the store is
		// REQUIRED: without it we'd poll the provider by a guessable prompt_id
		// with no owner check, leaking another candidate's checkout (IDOR).
		// Refuse rather than fall through. main.go also declines to register
		// this route when the store is unavailable.
		if deps.Store == nil {
			httpmw.ProblemJSON(w, http.StatusServiceUnavailable, "status_unavailable", "checkout store not configured")
			return
		}

		// Resolve the stored checkout to enforce ownership + provide a
		// fallback status if the gateway is unavailable.
		var stored billing.Checkout
		haveStored := false
		if deps.Store != nil {
			c, err := deps.Store.GetByPromptID(ctx, promptID)
			switch {
			case errors.Is(err, billing.ErrNotFound):
				httpmw.ProblemJSON(w, http.StatusNotFound, "checkout_not_found", "no checkout for that prompt_id")
				return
			case err != nil:
				log.WithError(err).WithField("prompt_id", promptID).Error("billing/status: lookup failed")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "checkout_lookup_failed", "could not load checkout")
				return
			}
			cand, cerr := loadCandidateByProfileID(ctx, deps.Candidates, profileID)
			if cerr != nil {
				log.WithError(cerr).WithField("profile_id", profileID).Error("billing/status: candidate lookup failed")
				httpmw.ProblemJSON(w, http.StatusBadGateway, "candidate_lookup_failed", "could not load candidate")
				return
			}
			if !slices.Contains(ledgerKeysOf(cand, profileID), c.CandidateID) {
				// Don't leak existence to other candidates.
				httpmw.ProblemJSON(w, http.StatusNotFound, "checkout_not_found", "no checkout for that prompt_id")
				return
			}
			stored, haveStored = c, true
		}

		sessionRef := promptID
		if haveStored {
			sessionRef = stored.SessionRef()
		}
		st, err := deps.Gateway.CheckoutStatus(ctx, sessionRef)
		if err != nil {
			// Degrade to the stored status rather than 5xx — the UI keeps
			// polling and a transient provider blip shouldn't error the page.
			if haveStored {
				log.WithError(err).WithField("prompt_id", promptID).
					Warn("billing/status: gateway poll failed; serving stored status")
				writeStatus(w, checkoutStatusResponse{
					Status:         string(stored.Status),
					RedirectURL:    PayPageForStatus(stored.Status, stored.RedirectURL),
					SubscriptionID: stored.SubscriptionID,
					Error:          stored.Error,
				})
				return
			}
			log.WithError(err).WithField("prompt_id", promptID).Error("billing/status: gateway poll failed")
			httpmw.ProblemJSON(w, http.StatusBadGateway, "status_failed", "could not load checkout status")
			return
		}

		// Drive activation inline on a terminal status (idempotent).
		if deps.Activator != nil && (st.Status == billing.StatusPaid || st.Status == billing.StatusFailed) {
			if actErr := deps.Activator.Activate(ctx, promptID, st.Status, st.SubscriptionID, st.Error); actErr != nil {
				log.WithError(actErr).WithField("prompt_id", promptID).
					Warn("billing/status: inline activation failed (reconciler will retry)")
			}
		}

		redirect := st.RedirectURL
		if redirect == "" && haveStored {
			redirect = stored.RedirectURL
		}
		// Prefer provider subscription id; fall back to ledger.
		subID := st.SubscriptionID
		if haveStored && stored.IsInvoice() {
			subID = "" // the session's payment prompt is no subscription
		}
		if subID == "" && haveStored {
			subID = stored.SubscriptionID
		}
		writeStatus(w, checkoutStatusResponse{
			Status:         string(st.Status),
			RedirectURL:    PayPageForStatus(st.Status, redirect),
			SubscriptionID: subID,
			Error:          st.Error,
		})
	}
}

// PayPageForStatus is the pay page a status answer may carry: only while
// the checkout still waits for its payment. A paid or failed checkout's pay
// page is its receipt, which returns the payer to the dashboard; handing it
// back made the dashboard open it again, an endless loop.
func PayPageForStatus(status billing.Status, redirect string) string {
	if status == billing.StatusPending || status == billing.StatusRedirect {
		return redirect
	}
	return ""
}

func writeStatus(w http.ResponseWriter, resp checkoutStatusResponse) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}
