//go:build integration

package service_test

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// The owner's rule for card disputes: paid access is withheld the moment
// a chargeback is opened and comes back when it is won or withdrawn. The
// reconciler's billing read (still ACTIVE) does not restore it meanwhile,
// and the seeker cannot buy around it.
func TestSubscriptionDispute_PausesAccessUntilWon(t *testing.T) {
	e := newSubsEnv(t)
	const sub = "prof_disputed"
	cand, billingSub, _ := e.subscribe(sub)
	dispute := map[string]any{"reason": "dispute", "dispute_id": "dp_e2e"}

	e.deliver(e.lifecycleEvent(billing.LifecycleSuspended, billingSub, cand, "ACTIVE", "pay_e2e", dispute))
	row := e.row(cand.ID)
	require.Equal(t, domain.SubscriptionSuspended, row.Subscription)
	require.Equal(t, "starter", row.PlanID)
	require.Equal(t, []int{1, 3}, e.caps(sub), "free caps while disputed")

	code, body, raw := e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "suspended", body["status"])
	require.Equal(t, "subscription", body["kind"])
	require.Equal(t, true, body["renews"], "billing keeps renewing the disputed card")
	require.NotNil(t, body["next_charge_at"])

	code, _, raw = e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "plan_suspended")

	// Billing still reads the subscription ACTIVE: the sync keeps it held.
	_, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, domain.SubscriptionSuspended, e.row(cand.ID).Subscription, "reconciler does not restore")

	// "Cancel renewal" from the on-hold panel stops it; access stays on hold.
	code, _, raw = e.call(http.MethodPost, "/billing/cancel", sub, map[string]string{"reason": "dispute"})
	require.Equal(t, http.StatusOK, code, raw)
	code, body, raw = e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "suspended", body["status"])
	require.Equal(t, false, body["renews"])
	require.Equal(t, true, body["cancel_at_period_end"])

	e.deliver(e.lifecycleEvent(billing.LifecycleReinstated, billingSub, cand, "ACTIVE", "pay_e2e", dispute))
	require.Equal(t, domain.SubscriptionPaid, e.row(cand.ID).Subscription)
	require.Equal(t, []int{2, 5}, e.caps(sub))
	code, body, raw = e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "active", body["status"])
}
