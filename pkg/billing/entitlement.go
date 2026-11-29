package billing

import (
	"strings"
	"time"
)

// DashboardStatus flattens a candidate's subscription tier into the status
// the dashboard reads from GET /me/subscription: "active", "past_due",
// "cancelled" or "none". It is the one rule for who has paid; Entitled and
// every server-side free-tier limit use it, so the API and the UI never
// disagree about a user.
//
// Entitled (product access): paid, trial, past_due (dunning grace) and
// legacy rows that stored "active". Soft-cancel keeps the tier paid until
// the period ends. Only the tier decides: a demoted subscriber
// (FinalizeExpiredPaidAccess sets free and keeps subscription_id as the
// billing link) is not paid, and activation writes the tier and the id in
// one update, so an id never stands in for the tier.
func DashboardStatus(subscription string) string {
	switch strings.ToLower(strings.TrimSpace(subscription)) {
	case "paid", "trial", "active":
		return "active"
	case "past_due":
		return "past_due"
	case "cancelled", "canceled":
		return "cancelled"
	default:
		return "none"
	}
}

// Entitled reports whether the candidate gets the paid product rather than
// the free tier.
func Entitled(subscription string) bool {
	switch DashboardStatus(subscription) {
	case "active", "past_due":
		return true
	default:
		return false
	}
}

// EntitledTiers lists the stored subscription values Entitled accepts, for
// queries that select entitled candidates in SQL.
func EntitledTiers() []string {
	return []string{"paid", "trial", "active", "past_due"}
}

// RenewalOpensBefore is how long before a pass ends its holder may buy the
// next month (the new pass starts when the current one ends).
const RenewalOpensBefore = 7 * 24 * time.Hour

// ReminderLead is how long before a pass ends the "your pass ends soon"
// email goes out.
const ReminderLead = 3 * 24 * time.Hour

// RenewalOpen reports whether a pass ending at periodEnd may be extended
// with a new checkout at now: it has no end, has ended, or ends within
// RenewalOpensBefore.
func RenewalOpen(periodEnd *time.Time, now time.Time) bool {
	return periodEnd == nil || !periodEnd.After(now.Add(RenewalOpensBefore))
}
