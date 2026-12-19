package billing

import (
	"strings"
	"time"
)

// DashboardStatus flattens a candidate's subscription tier into the status
// the dashboard reads from GET /me/subscription: "active", "paused",
// "cancelled" or "none". It is the one rule for who has paid; Entitled and
// every server-side free-tier limit use it, so the API and the UI never
// disagree about a user.
//
// Entitled (product access): paid, trial and legacy rows that stored
// "active". Soft-cancel keeps the tier paid until the period ends. Only the
// tier decides: activation writes the tier and the id in one update, so an
// id never stands in for the tier.
//
// Paused (stored "past_due"): a billing subscription whose paid period
// ended without a renewal. It is not entitled (the free tier applies), but
// it keeps its plan and billing subscription so the dashboard can offer to
// renew it; paying the outstanding renewal restores the plan at once with
// a full new period.
//
// Suspended (stored "suspended"): a card dispute (chargeback) is open on a
// payment of the billing subscription. It is not entitled until every
// dispute on the subscription is closed in the seeker's favour; it keeps
// its plan, period and billing subscription so it can be reinstated. A
// lost dispute arrives as a full refund, which ends the plan.
func DashboardStatus(subscription string) string {
	switch strings.ToLower(strings.TrimSpace(subscription)) {
	case "paid", "trial", "active":
		return StatusActive
	case PausedTier:
		return StatusPaused
	case SuspendedTier:
		return StatusSuspended
	case "cancelled", "canceled":
		return "cancelled"
	default:
		return "none"
	}
}

// Dashboard statuses that decide access (see DashboardStatus).
const (
	StatusActive    = "active"
	StatusPaused    = "paused"
	StatusSuspended = "suspended"
)

// Entitled reports whether the candidate gets the paid product rather than
// the free tier.
func Entitled(subscription string) bool {
	return DashboardStatus(subscription) == StatusActive
}

// Paused reports whether the candidate's billing subscription is paused:
// its period ended unpaid; the free tier applies until it is renewed.
func Paused(subscription string) bool {
	return DashboardStatus(subscription) == StatusPaused
}

// Suspended reports whether the candidate's billing subscription is
// suspended while a card dispute on one of its payments is open: the free
// tier applies until it is reinstated.
func Suspended(subscription string) bool {
	return DashboardStatus(subscription) == StatusSuspended
}

// HoldsPlan reports whether the candidate holds a plan: entitled, paused
// (the plan and billing subscription are kept for the renewal) or
// suspended (kept for the reinstatement).
func HoldsPlan(subscription string) bool {
	return Entitled(subscription) || Paused(subscription) || Suspended(subscription)
}

// EntitledTiers lists the stored subscription values Entitled accepts, for
// queries that select entitled candidates in SQL.
func EntitledTiers() []string {
	return []string{"paid", "trial", "active"}
}

// PausedTier is the stored subscription value of a paused billing
// subscription.
const PausedTier = "past_due"

// SuspendedTier is the stored subscription value of a billing subscription
// suspended while a card dispute is open.
const SuspendedTier = "suspended"

// HeldTiers lists the stored subscription values HoldsPlan accepts: the
// entitled ones, the paused one and the suspended one.
func HeldTiers() []string {
	return append(EntitledTiers(), PausedTier, SuspendedTier)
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
