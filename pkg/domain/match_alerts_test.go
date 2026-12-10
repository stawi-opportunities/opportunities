package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestMatchAlertsOn(t *testing.T) {
	chosen := time.Date(2026, 12, 10, 9, 0, 0, 0, time.UTC)
	cases := []struct {
		name         string
		matchAlerts  bool
		chosenAt     *time.Time
		subscription SubscriptionTier
		want         bool
	}{
		{name: "subscriber who never chose is on", subscription: SubscriptionPaid, want: true},
		{name: "trial subscriber who never chose is on", subscription: SubscriptionTrial, want: true},
		{name: "legacy active row who never chose is on", subscription: "active", want: true},
		{name: "subscriber who turned alerts off stays off", chosenAt: &chosen, subscription: SubscriptionPaid, want: false},
		{name: "subscriber who turned alerts on is on", matchAlerts: true, chosenAt: &chosen, subscription: SubscriptionPaid, want: true},
		{name: "free seeker who never chose is off", subscription: SubscriptionFree, want: false},
		{name: "unset tier who never chose is off", subscription: "", want: false},
		{name: "paused seeker who never chose is off", subscription: SubscriptionPastDue, want: false},
		{name: "cancelled seeker who never chose is off", subscription: SubscriptionCancelled, want: false},
		{name: "free seeker who turned alerts on is on", matchAlerts: true, chosenAt: &chosen, subscription: SubscriptionFree, want: true},
		{name: "opt-in stored before choices were recorded is on", matchAlerts: true, subscription: SubscriptionFree, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &CandidateProfile{MatchAlerts: tc.matchAlerts, MatchAlertsChosenAt: tc.chosenAt, Subscription: tc.subscription}
			require.Equal(t, tc.want, c.MatchAlertsOn())
		})
	}
}

func TestMatchAlertsOn_NilProfileIsOff(t *testing.T) {
	var c *CandidateProfile
	require.False(t, c.MatchAlertsOn())
}
