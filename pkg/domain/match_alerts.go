package domain

import (
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// MatchAlertsOn reports whether the seeker gets every-match alerts: on when
// they turned alerts on, and for a subscriber (billing.Entitled) who has not
// turned them off. A seeker who never chose and is not subscribed is off.
// The free teaser does not depend on it. A stored true without a choice
// time is an opt-in saved before choices were recorded, so it stays on.
//
// MatchAlertsOnSQL is the same rule for raw SQL; every reader (alert
// sending, GET /me/notifications, the WhatsApp assistant) uses one of the
// two, so they never disagree.
func MatchAlertsOn(matchAlerts bool, chosenAt *time.Time, subscription string) bool {
	return matchAlerts || (chosenAt == nil && billing.Entitled(subscription))
}

// MatchAlertsOn is the profile's effective every-match alert setting
// (MatchAlertsOn). A nil profile is off.
func (c *CandidateProfile) MatchAlertsOn() bool {
	if c == nil {
		return false
	}
	return MatchAlertsOn(c.MatchAlerts, c.MatchAlertsChosenAt, string(c.Subscription))
}

// MatchAlertsOnSQL is MatchAlertsOn as a boolean SQL expression over a
// candidate_profiles row (unqualified columns). In an UPDATE's SET it reads
// the row before the update; in RETURNING, the row after it.
var MatchAlertsOnSQL = "(COALESCE(match_alerts, false) OR (match_alerts_chosen_at IS NULL AND " +
	"LOWER(TRIM(COALESCE(subscription, ''))) IN (" + sqlStrings(billing.EntitledTiers()) + ")))"

// sqlStrings quotes constant strings as a SQL list.
func sqlStrings(vals []string) string {
	q := make([]string, len(vals))
	for i, v := range vals {
		q[i] = "'" + strings.ReplaceAll(v, "'", "''") + "'"
	}
	return strings.Join(q, ", ")
}
