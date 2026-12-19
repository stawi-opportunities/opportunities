// Package billing implements the candidate-facing payments + subscription
// surface for the matching service: the plan catalog, checkout creation
// against the antinvestor payment service, a checkout ledger, and the
// activation path that flips candidate_profiles.subscription free→paid on
// a confirmed payment.
//
// The package depends on a small internal Gateway interface rather than
// the antinvestor Connect client directly, so the handlers + reconciler
// are unit-testable without a live payment provider. The production
// Gateway (NewPaymentGateway) wraps the real PaymentServiceClient.
package billing

import "strings"

// PlanID is the candidate-facing subscription tier. Mirrors
// ui/app/src/utils/plans.ts PlanId — there is no "free" tier; "free" on a
// candidate row means "has not paid yet".
type PlanID string

const (
	PlanStarter PlanID = "starter"
	// PlanPro is legacy — no longer sold. Kept so existing rows and tests
	// still normalize; entitlements map to Managed (auto-apply + unlimited).
	PlanPro     PlanID = "pro"
	PlanManaged PlanID = "managed"
	// ProductATSReport is a one-time $2 CV ATS report (not a subscription).
	// Scored against the candidate's matched preference jobs; emailed as HTML.
	ProductATSReport PlanID = "ats_report"
)

// Recurrence says how a catalog item is billed.
type Recurrence string

const (
	// RecurrenceMonthly items are subscriptions kept in service-billing:
	// the first month is paid on the hosted checkout page and the plan then
	// renews every month until cancelled.
	RecurrenceMonthly Recurrence = "monthly"
	// RecurrenceOneTime items are paid once on the hosted checkout page and
	// never renew (CV ATS report, job posts).
	RecurrenceOneTime Recurrence = "one_time"
)

// Plan is one catalog entry. The amounts are the source of truth the
// checkout handler charges against — the UI's plans.ts prices are display
// copy and must agree with these, but the server never trusts a
// client-supplied amount.
type Plan struct {
	ID          PlanID `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Interval    string `json:"interval"`
	// Amount is the major-unit price for display (10 = US$10, 200 = US$200).
	// Callers must not treat this as cents — use USDCents for charge/display math.
	Amount int `json:"amount"`
	// Currency is the display/charge currency code.
	Currency string `json:"currency"`
	// USDCents is the authoritative charge amount in USD cents
	// (1000 = US$10, 20000 = US$200). Prefer this for any /100 formatting.
	USDCents int `json:"usd_cents"`
	// Recurrence is how the item is billed. Empty means one-time: only the
	// seeker plans renew.
	Recurrence Recurrence `json:"recurrence"`
}

// Recurring reports whether the item is a monthly subscription.
func (p Plan) Recurring() bool { return p.Recurrence == RecurrenceMonthly }

// catalog is the sellable subscription catalog (two tiers). Mirrors ui/app/src/utils/plans.ts.
var catalog = []Plan{
	{
		ID: PlanStarter, Name: "Starter",
		Description: "AI-matched jobs and digests — review and apply yourself from the dashboard.",
		Interval:    "month", Amount: 10, Currency: "USD", USDCents: 1000,
		Recurrence: RecurrenceMonthly,
	},
	{
		ID: PlanManaged, Name: "Managed",
		Description: "Priority AI-matched jobs and digests — higher invoke allowance and agent-priority alerts.",
		Interval:    "month", Amount: 200, Currency: "USD", USDCents: 20000,
		Recurrence: RecurrenceMonthly,
	},
}

// oneTimeProducts are non-subscription purchases (not listed on /billing/plans).
var oneTimeProducts = []Plan{
	{
		ID: ProductATSReport, Name: "CV ATS Report",
		Description: "Comprehensive ATS score against your matched jobs — emailed as an attachment.",
		Interval:    "once", Amount: 2, Currency: "USD", USDCents: 200,
		Recurrence: RecurrenceOneTime,
	},
}

// offered lists the plans the public pages sell today, in display order.
// Owner decision (2026-11-29): Starter only until auto-apply is real.
// Managed stays in catalog so existing holders still resolve and renew.
// Mirrors OFFERED_PLANS in ui/app/src/utils/plans.ts.
var offered = []PlanID{PlanStarter}

// OfferedPlans returns the plans on sale today, in display order (the
// public pages and ui/data/plans.json list exactly these).
func OfferedPlans() []Plan {
	out := make([]Plan, 0, len(offered))
	for _, id := range offered {
		if p, ok := PlanByID(id); ok {
			out = append(out, p)
		}
	}
	return out
}

// OneTimeProducts returns the one-time purchases with a fixed price (the
// CV ATS report). Job posts are one-time too, priced by length and number
// of posts (PostingProductByID).
func OneTimeProducts() []Plan {
	out := make([]Plan, len(oneTimeProducts))
	copy(out, oneTimeProducts)
	return out
}

// IsOneTimeProduct reports whether id is a one-shot purchase (not a
// subscription): the ATS report or a job posting product.
func IsOneTimeProduct(id PlanID) bool {
	for _, p := range oneTimeProducts {
		if p.ID == id {
			return true
		}
	}
	return IsPostingProduct(id)
}

// ProductByID returns a subscription plan, a one-time product or an
// on-sale job posting product by id.
func ProductByID(id PlanID) (Plan, bool) {
	if p, ok := PlanByID(id); ok {
		return p, true
	}
	for _, p := range oneTimeProducts {
		if p.ID == id {
			return p, true
		}
	}
	if p, ok := PostingProductByID(id); ok {
		return p.Plan, true
	}
	return Plan{}, false
}

// ATSReportProduct returns the fixed $2 ATS report product.
func ATSReportProduct() Plan {
	return oneTimeProducts[0]
}

// RecurringPlans returns the monthly subscription plans (every seeker plan,
// offered or not, so existing subscribers keep resolving). The billing
// catalog sync publishes exactly these to service-billing.
func RecurringPlans() []Plan {
	out := make([]Plan, 0, len(catalog))
	for _, p := range catalog {
		if p.Recurring() {
			out = append(out, p)
		}
	}
	return out
}

// Catalog returns the plan catalog in display order.
func Catalog() []Plan {
	out := make([]Plan, len(catalog))
	copy(out, catalog)
	return out
}

// PlanByID returns a sellable plan for id. Legacy "pro" is not returned
// (not sold); use EntitlementsFor for entitlement mapping of old rows.
func PlanByID(id PlanID) (Plan, bool) {
	for _, p := range catalog {
		if p.ID == id {
			return p, true
		}
	}
	return Plan{}, false
}

// NormalizePlan trims + validates a raw plan string into a known sellable tier.
// Legacy "pro" maps to managed for checkout/upgrade paths.
func NormalizePlan(raw string) (PlanID, bool) {
	id := PlanID(strings.TrimSpace(strings.ToLower(raw)))
	if id == PlanPro {
		return PlanManaged, true
	}
	if _, ok := PlanByID(id); ok {
		return id, true
	}
	return "", false
}

// Entitlements are the server-enforced limits for a paid plan.
// Matches marketing copy in ui/app/src/utils/plans.ts.
type Entitlements struct {
	// DailyCap / WeeklyCap are legacy match-row caps. Product path sets both to 0
	// (unlimited rows above min score). Kept for DB column compatibility.
	DailyCap  int
	WeeklyCap int
	// InvokeDailyLimit caps user-initiated MatchInvoke calls per UTC day.
	InvokeDailyLimit int
	// AutoApply is reserved for future employer-side automation.
	// All plans false until a reliable auto-apply product ships.
	AutoApply bool
	// Priority is a qualitative queue hint for future scheduling.
	Priority string
}

// EntitlementsFor returns server-side entitlements for a plan.
// Empty / unknown plan IDs get free-proof caps (value before pay).
// Legacy "pro" inherits Managed entitlements.
func EntitlementsFor(plan PlanID) Entitlements {
	switch plan {
	case PlanManaged, PlanPro:
		return Entitlements{DailyCap: 0, WeeklyCap: 0, InvokeDailyLimit: 100, AutoApply: false, Priority: "agent"}
	case PlanStarter:
		return Entitlements{DailyCap: 0, WeeklyCap: 0, InvokeDailyLimit: 30, AutoApply: false, Priority: "standard"}
	default:
		return Entitlements{DailyCap: 0, WeeklyCap: 0, InvokeDailyLimit: 1, AutoApply: false, Priority: "proof"}
	}
}

// EntitlementsForProfile maps subscription + plan_id to caps.
// Free/cancelled/empty subscription always get free-proof caps even if
// onboard stored a sellable plan_id (value-before-pay honesty).
func EntitlementsForProfile(subscription, planID string) Entitlements {
	if !Entitled(subscription) {
		return EntitlementsFor("")
	}
	if strings.TrimSpace(planID) == "" {
		return EntitlementsFor(PlanStarter)
	}
	return EntitlementsFor(PlanID(planID))
}
