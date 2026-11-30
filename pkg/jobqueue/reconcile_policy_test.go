package jobqueue

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// H7: RECONCILE_MODE unset (or empty) enforces; dry-run used to be the
// default, so closed listings were never taken down.
func TestParseReconcileMode(t *testing.T) {
	for in, want := range map[string]ReconcileMode{
		"": ReconcileEnforce, " Enforce ": ReconcileEnforce,
		"dry_run": ReconcileDryRun, "off": ReconcileOff,
	} {
		got, err := ParseReconcileMode(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
	}
	_, err := ParseReconcileMode("yes")
	require.Error(t, err)
}

func TestDefaultPolicies_Enforce(t *testing.T) {
	require.Equal(t, ReconcileEnforce, (*Store)(nil).reconcilePolicy().Mode)
	require.Equal(t, ReconcileEnforce, ExpiryPolicy{}.withDefaults().Mode)
}

func TestExpiryPolicy_Defaults(t *testing.T) {
	d := ExpiryPolicy{}.withDefaults()
	require.Equal(t, 7*24*time.Hour, d.MinAge)
	require.Equal(t, 2, d.MissedRuns)
	require.Zero(t, d.MaxAge, "zero MaxAge disables the rule; the worker sets 30 days")
	require.Equal(t, 30*24*time.Hour, DefaultExpiryPolicy().MaxAge)
	require.Equal(t, 0.3, d.MaxFraction)
	require.Equal(t, 500, d.MaxRows)
	require.Equal(t, 5, d.MinRows)
	require.Equal(t, 1000, d.MaxTotal)
	require.Equal(t, 500, ExpiryPolicy{MaxRows: 500, MaxTotal: 10}.withDefaults().MaxTotal, "the sweep cap never undercuts the per-source cap")

	p := ExpiryPolicy{MinAge: 10 * 24 * time.Hour, MaxAge: 24 * time.Hour}.withDefaults()
	require.Equal(t, p.MinAge, p.MaxAge, "MaxAge never undercuts MinAge")
	require.Zero(t, ExpiryPolicy{MaxAge: -1}.withDefaults().MaxAge, "negative MaxAge disables the rule")
}
