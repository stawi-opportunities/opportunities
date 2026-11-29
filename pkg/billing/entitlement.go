package billing

import "strings"

// DashboardStatus flattens a candidate's subscription tier into the status
// the dashboard reads from GET /me/subscription: "active", "past_due",
// "cancelled" or "none". It is the one rule for who has paid; Entitled and
// every server-side free-tier limit use it, so the API and the UI never
// disagree about a user.
//
// Entitled (product access): paid, trial, past_due (dunning grace) and
// legacy rows that stored "active". Soft-cancel keeps the tier paid until
// the period ends. A non-empty subscription id on an otherwise free row is a
// webhook race: billing activated the user, so they are active.
func DashboardStatus(subscription, subscriptionID string) string {
	switch strings.ToLower(strings.TrimSpace(subscription)) {
	case "paid", "trial", "active":
		return "active"
	case "past_due":
		return "past_due"
	case "cancelled", "canceled":
		return "cancelled"
	default:
		if strings.TrimSpace(subscriptionID) != "" {
			return "active"
		}
		return "none"
	}
}

// Entitled reports whether the candidate gets the paid product rather than
// the free tier.
func Entitled(subscription, subscriptionID string) bool {
	switch DashboardStatus(subscription, subscriptionID) {
	case "active", "past_due":
		return true
	default:
		return false
	}
}
