//go:build integration

package candidatestore_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Match alerts are on by default for subscribers: a subscriber who never
// chose gets them, one who turned them off does not, and a free seeker who
// never chose does not. The SQL rule (what the alert senders and the API
// read) agrees with the Go rule on every row.
func TestWantsMatchAlerts_DefaultOnForSubscribersAndExplicitChoiceWins(t *testing.T) {
	db, ctx := setupDB(t)
	cases := []struct {
		id           string
		subscription string
		matchAlerts  bool
		chosen       bool
		want         bool
	}{
		{id: "ma_paid", subscription: "paid", want: true},
		{id: "ma_trial", subscription: "trial", want: true},
		{id: "ma_active", subscription: "active", want: true},
		{id: "ma_paid_off", subscription: "paid", chosen: true, want: false},
		{id: "ma_paid_on", subscription: "paid", matchAlerts: true, chosen: true, want: true},
		{id: "ma_free", subscription: "free", want: false},
		{id: "ma_empty", subscription: "", want: false},
		{id: "ma_paused", subscription: "past_due", want: false},
		{id: "ma_cancelled", subscription: "cancelled", want: false},
		{id: "ma_free_on", subscription: "free", matchAlerts: true, chosen: true, want: true},
		{id: "ma_free_legacy", subscription: "free", matchAlerts: true, want: true},
	}
	for _, tc := range cases {
		var chosenAt any
		if tc.chosen {
			chosenAt = time.Now().UTC()
		}
		_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, subscription, match_alerts, match_alerts_chosen_at)
			VALUES ($1::text, 'p_'||$1::text, $2, $3, $4)`, tc.id, tc.subscription, tc.matchAlerts, chosenAt)
		require.NoError(t, err)
	}

	for _, tc := range cases {
		t.Run(tc.id, func(t *testing.T) {
			for _, key := range []string{tc.id, "p_" + tc.id} {
				got, err := candidatestore.WantsMatchAlerts(ctx, db, key)
				require.NoError(t, err)
				require.Equal(t, tc.want, got, "key %s", key)
			}

			var (
				sub      string
				stored   bool
				chosenAt sql.NullTime
			)
			require.NoError(t, db.QueryRowContext(ctx,
				`SELECT subscription, match_alerts, match_alerts_chosen_at FROM candidate_profiles WHERE id = $1`, tc.id).
				Scan(&sub, &stored, &chosenAt))
			var at *time.Time
			if chosenAt.Valid {
				at = &chosenAt.Time
			}
			require.Equal(t, tc.want, domain.MatchAlertsOn(stored, at, sub), "the Go rule agrees with the SQL rule")
		})
	}
}

func TestWantsMatchAlerts_UnknownCandidateIsOff(t *testing.T) {
	db, ctx := setupDB(t)
	got, err := candidatestore.WantsMatchAlerts(ctx, db, "nobody")
	require.NoError(t, err)
	require.False(t, got)
}
