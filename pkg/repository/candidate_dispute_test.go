//go:build integration

package repository_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// cancelOnlyCollection is billing's CollectionService as the refunded path
// uses it: CancelSubscription answers, the rest is not reached.
type cancelOnlyCollection struct {
	billing.NopCollectionClient
	mu      sync.Mutex
	cancels []string
}

func (c *cancelOnlyCollection) CancelSubscription(_ context.Context, id string) (billing.CancelSubscriptionResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cancels = append(c.cancels, id)
	return billing.CancelSubscriptionResult{SubscriptionID: id, SubscriptionState: "CANCELLED"}, nil
}

// disputeEnv drives the production lifecycle handler against the real
// candidate repository.
type disputeEnv struct {
	*passEnv
	h *billing.LifecycleHandler
}

func newDisputeEnv(t *testing.T) *disputeEnv {
	e := newPassEnv(t)
	return &disputeEnv{passEnv: e, h: &billing.LifecycleHandler{Mirror: e.repo, Collection: &cancelOnlyCollection{}}}
}

// deliver hands the handler an event in billing's payload shape (the
// payment is the event's top-level invoice_id).
func (e *disputeEnv) deliver(c *domain.CandidateProfile, name, sub, invoice string, data map[string]any) {
	e.t.Helper()
	raw, err := json.Marshal(billing.LifecycleEvent{
		Event: name, SubscriptionID: sub, ProfileID: c.ProfileID, InvoiceID: invoice,
		ExternalEntityID: c.ID, ExternalEntityType: billing.ExternalEntityTypeSeeker,
		Data: data, OccurredAt: time.Now().UTC(),
	})
	require.NoError(e.t, err)
	require.NoError(e.t, e.h.Handle(e.ctx, nil, raw))
}

func (e *disputeEnv) openedOn(c *domain.CandidateProfile, sub, dispute, invoice string) {
	e.t.Helper()
	e.deliver(c, billing.LifecycleSuspended, sub, invoice, map[string]any{"reason": "dispute", "dispute_id": dispute})
}

func (e *disputeEnv) opened(c *domain.CandidateProfile, sub, dispute string) {
	e.t.Helper()
	e.openedOn(c, sub, dispute, "pay_"+dispute)
}

func (e *disputeEnv) closed(c *domain.CandidateProfile, sub, dispute string) {
	e.t.Helper()
	e.deliver(c, billing.LifecycleReinstated, sub, "pay_"+dispute, map[string]any{"reason": "dispute", "dispute_id": dispute})
}

// refunded delivers billing's full subscription.refunded of invoice for
// the period ending periodEnd.
func (e *disputeEnv) refunded(c *domain.CandidateProfile, sub, invoice string, periodEnd time.Time) {
	e.t.Helper()
	e.deliver(c, billing.LifecycleRefunded, sub, invoice, map[string]any{
		"refund_state": "full", "refunded_amount": "10.00", "period_end": periodEnd.UTC().Format(time.RFC3339)})
}

// requireAccess asserts the row's tier, whether it is entitled, and its
// match caps.
func (e *disputeEnv) requireAccess(c *domain.CandidateProfile, tier domain.SubscriptionTier, caps []int, msg string) *domain.CandidateProfile {
	e.t.Helper()
	got := e.get(c.ID)
	require.Equal(e.t, tier, got.Subscription, msg)
	require.Equal(e.t, tier == domain.SubscriptionPaid, billing.Entitled(string(got.Subscription)), msg)
	d, w := e.caps(c.ProfileID)
	require.Equal(e.t, caps, []int{d, w}, msg+": match caps")
	return got
}

var (
	starterCaps = []int{2, 5}
	freeCaps    = []int{1, 3}
)

func TestDispute_OpenedThenWonRestoresAccess(t *testing.T) {
	e := newDisputeEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	c := e.subscribe("prof_dispute_won", "sub_dw", end)

	e.opened(c, "sub_dw", "dp_1")
	got := e.requireAccess(c, domain.SubscriptionSuspended, freeCaps, "suspended while the dispute is open")
	require.Equal(t, "starter", got.PlanID, "plan kept")
	require.Equal(t, "sub_dw", got.BillingSubscriptionID, "billing link kept")
	require.True(t, end.Equal(*got.CurrentPeriodEnd), "period kept")
	require.Equal(t, billing.StatusSuspended, billing.DashboardStatus(string(got.Subscription)))

	e.closed(c, "sub_dw", "dp_1")
	got = e.requireAccess(c, domain.SubscriptionPaid, starterCaps, "won: access back")
	require.True(t, end.Equal(*got.CurrentPeriodEnd))
}

func TestDispute_DuplicatesChangeNothing(t *testing.T) {
	e := newDisputeEnv(t)
	c := e.subscribe("prof_dispute_dup", "sub_dd", time.Now().UTC().AddDate(0, 1, 0))

	e.opened(c, "sub_dd", "dp_1")
	e.opened(c, "sub_dd", "dp_1")
	e.requireAccess(c, domain.SubscriptionSuspended, freeCaps, "duplicate opened")

	e.closed(c, "sub_dd", "dp_1")
	e.closed(c, "sub_dd", "dp_1")
	e.requireAccess(c, domain.SubscriptionPaid, starterCaps, "duplicate closed")

	// A late redelivery of the opened event never pauses again.
	e.opened(c, "sub_dd", "dp_1")
	e.requireAccess(c, domain.SubscriptionPaid, starterCaps, "opened redelivered after it was closed")
}

func TestDispute_ReinstatedBeforeSuspendedNeverPauses(t *testing.T) {
	e := newDisputeEnv(t)
	c := e.subscribe("prof_dispute_reorder", "sub_dr", time.Now().UTC().AddDate(0, 1, 0))

	e.closed(c, "sub_dr", "dp_1")
	e.requireAccess(c, domain.SubscriptionPaid, starterCaps, "closed first changes nothing")
	e.opened(c, "sub_dr", "dp_1")
	e.requireAccess(c, domain.SubscriptionPaid, starterCaps, "opened after its close does not pause")

	// Another dispute of the same subscription still does.
	e.opened(c, "sub_dr", "dp_2")
	e.requireAccess(c, domain.SubscriptionSuspended, freeCaps, "a second dispute is its own")
}

func TestDispute_OverlappingDisputesRestoreOnlyWhenAllClosed(t *testing.T) {
	e := newDisputeEnv(t)
	c := e.subscribe("prof_dispute_two", "sub_d2", time.Now().UTC().AddDate(0, 1, 0))

	e.opened(c, "sub_d2", "dp_1")
	e.opened(c, "sub_d2", "dp_2")
	e.closed(c, "sub_d2", "dp_1")
	e.requireAccess(c, domain.SubscriptionSuspended, freeCaps, "dp_2 still open")
	e.closed(c, "sub_d2", "dp_2")
	e.requireAccess(c, domain.SubscriptionPaid, starterCaps, "both closed")
}

// A lost dispute is published as a full refund: it ends the plan once,
// and nothing (a stray reinstated, billing's renewal or sync) grants it
// again.
func TestDispute_LostViaRefundRevokesOnce(t *testing.T) {
	e := newDisputeEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	c := e.subscribe("prof_dispute_lost", "sub_dl", end)
	e.opened(c, "sub_dl", "dp_1")

	e.refunded(c, "sub_dl", "pay_dp_1", end)
	got := e.requireAccess(c, domain.SubscriptionFree, freeCaps, "lost: revoked")
	require.Empty(t, got.PlanID)
	require.False(t, got.CurrentPeriodEnd.After(time.Now()))
	periodAfterRefund := *got.CurrentPeriodEnd

	e.refunded(c, "sub_dl", "pay_dp_1", end) // redelivered
	e.closed(c, "sub_dl", "dp_1")
	_, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, SubscriptionID: "sub_dl", PeriodEnd: end.AddDate(0, 1, 0)})
	require.NoError(t, err)
	got = e.requireAccess(c, domain.SubscriptionFree, freeCaps, "never re-granted")
	require.True(t, periodAfterRefund.Equal(*got.CurrentPeriodEnd), "no second effect")
	require.Equal(t, []string{"sub_dl", "sub_dl"}, e.h.Collection.(*cancelOnlyCollection).cancels,
		"the refunded subscription is cancelled on every delivery (idempotent in billing)")
}

// A period that ended while the dispute was open is not restored: the row
// becomes what the period-end sweep makes of an ended period.
func TestDispute_PeriodEndedWhileSuspendedIsNotRestored(t *testing.T) {
	for _, tc := range []struct {
		name     string
		optedOut bool
		want     domain.SubscriptionTier
	}{
		{"renewing subscription is paused for its renewal", false, domain.SubscriptionPastDue},
		{"opted-out subscription is cancelled", true, domain.SubscriptionCancelled},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDisputeEnv(t)
			c := e.subscribe("prof_dispute_expired", "sub_de", time.Now().UTC().AddDate(0, 1, 0))
			e.opened(c, "sub_de", "dp_1")
			e.exec(`UPDATE candidate_profiles SET current_period_end = now() - interval '1 hour',
			        billing_period_end = now() - interval '1 hour', cancel_at_period_end = $2 WHERE id = $1`, c.ID, tc.optedOut)

			// The period-end sweep leaves a suspended row alone.
			_, err := e.repo.FinalizeExpiredPaidAccess(e.ctx, 100)
			require.NoError(t, err)
			if !tc.optedOut {
				e.requireAccess(c, domain.SubscriptionSuspended, freeCaps, "sweep")
			}

			e.closed(c, "sub_de", "dp_1")
			got := e.requireAccess(c, tc.want, freeCaps, "won after the period ended")
			if tc.optedOut {
				require.Empty(t, got.PlanID)
			} else {
				require.Equal(t, "starter", got.PlanID, "plan kept for the renewal")
			}
		})
	}
}

// Billing's renewal (billed) or its ACTIVE read during an open dispute
// moves the period forward but never restores access.
func TestDispute_RenewalWhileOpenStaysSuspended(t *testing.T) {
	e := newDisputeEnv(t)
	end := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	c := e.subscribe("prof_dispute_renew", "sub_dn", end)
	e.opened(c, "sub_dn", "dp_1")

	next := end.AddDate(0, 1, 0)
	_, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: "sub_dn", PeriodEnd: next})
	require.NoError(t, err)
	got := e.requireAccess(c, domain.SubscriptionSuspended, freeCaps, "renewed while disputed")
	require.True(t, next.Equal(*got.CurrentPeriodEnd), "period recorded")

	// Nor does the sweep that repairs paused rows.
	_, err = e.repo.FinalizeExpiredCancellations(e.ctx, 100)
	require.NoError(t, err)
	e.requireAccess(c, domain.SubscriptionSuspended, freeCaps, "sweep")

	e.closed(c, "sub_dn", "dp_1")
	got = e.requireAccess(c, domain.SubscriptionPaid, starterCaps, "won")
	require.True(t, next.Equal(*got.CurrentPeriodEnd))
}

// A dispute opened on a paused row (nothing to withhold) still blocks the
// late renewal payment from restoring access until it is closed.
func TestDispute_OpenOnAPausedRowBlocksTheLateRenewal(t *testing.T) {
	e := newDisputeEnv(t)
	c := e.pausedSubscriber("prof_dispute_paused", "sub_dp")
	e.opened(c, "sub_dp", "dp_1")
	e.requireAccess(c, domain.SubscriptionPastDue, freeCaps, "paused row unchanged")

	next := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	_, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: "sub_dp", PeriodEnd: next})
	require.NoError(t, err)
	e.requireAccess(c, domain.SubscriptionSuspended, freeCaps, "late renewal during the dispute")

	e.closed(c, "sub_dp", "dp_1")
	e.requireAccess(c, domain.SubscriptionPaid, starterCaps, "won")
}

// Opened and closed delivered at the same time, in either order, always
// leave the dispute closed and access in place.
func TestDispute_ConcurrentOpenAndCloseEndRestored(t *testing.T) {
	e := newDisputeEnv(t)
	for i := range 5 {
		c := e.subscribe("prof_dispute_race_"+string(rune('a'+i)), "sub_race_"+string(rune('a'+i)), time.Now().UTC().AddDate(0, 1, 0))
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for _, name := range []string{billing.LifecycleSuspended, billing.LifecycleReinstated} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				raw, err := json.Marshal(billing.LifecycleEvent{
					Event: name, SubscriptionID: c.BillingSubscriptionID, ProfileID: c.ProfileID, InvoiceID: "pay_race",
					ExternalEntityID: c.ID, ExternalEntityType: billing.ExternalEntityTypeSeeker,
					Data: map[string]any{"reason": "dispute", "dispute_id": "dp_race"}})
				if err == nil {
					err = e.h.Handle(e.ctx, nil, raw)
				}
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			require.NoError(t, err)
		}
		e.requireAccess(c, domain.SubscriptionPaid, starterCaps, "race "+c.ID)
	}
}

// A dispute lost on an older payment: the renewal paid during the dispute
// is what the seeker holds, so the refund of the disputed payment (for its
// ended period) records only, settles the dispute, and gives the held
// period back. Another open dispute keeps it on hold.
func TestDispute_LostOnAnOlderPaymentRestoresTheHeldRenewal(t *testing.T) {
	for _, tc := range []struct {
		name         string
		otherDispute bool
		want         domain.SubscriptionTier
		caps         []int
	}{
		{"no other dispute: the renewal is paid again", false, domain.SubscriptionPaid, starterCaps},
		{"another dispute open: still on hold", true, domain.SubscriptionSuspended, freeCaps},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDisputeEnv(t)
			periodA := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
			c := e.subscribe("prof_dispute_older", "sub_do", periodA)
			e.openedOn(c, "sub_do", "dp_a", "inv_a")
			if tc.otherDispute {
				e.openedOn(c, "sub_do", "dp_b", "inv_b")
			}

			// Renewal B is paid during the dispute; period A then ends.
			periodB := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
			_, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
				Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: "sub_do", PeriodEnd: periodB})
			require.NoError(t, err)
			e.requireAccess(c, domain.SubscriptionSuspended, freeCaps, "renewed while disputed")
			endedA := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)

			// Dispute A is lost: billing refunds payment A for its ended period.
			e.refunded(c, "sub_do", "inv_a", endedA)
			got := e.requireAccess(c, tc.want, tc.caps, "after the lost dispute on A")
			require.True(t, periodB.Equal(*got.CurrentPeriodEnd), "period B kept")
			require.Equal(t, "starter", got.PlanID)

			// The refunded subscription is never renewed again, and a late
			// suspended of A does not put it back on hold.
			e.openedOn(c, "sub_do", "dp_a", "inv_a")
			_, err = e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
				Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: "sub_do", PeriodEnd: periodB.AddDate(0, 1, 0)})
			require.NoError(t, err)
			got = e.requireAccess(c, tc.want, tc.caps, "replays")
			require.True(t, periodB.Equal(*got.CurrentPeriodEnd), "no renewal granted after the refund")
		})
	}
}

// A one-month pass activated while the row is suspended (a checkout begun
// before the dispute) starts now: the disputed paid days are not added.
func TestDispute_PassActivatedWhileSuspendedStartsNow(t *testing.T) {
	e := newDisputeEnv(t)
	c := e.subscribe("prof_dispute_pass", "sub_dpass", time.Now().UTC().AddDate(0, 0, 25))
	e.opened(c, "sub_dpass", "dp_1")

	want := e.passEndFrom("now()")
	changed, err := e.repo.ActivateSubscription(e.ctx, c.ID, "chk_during_dispute", "starter")
	require.NoError(t, err)
	require.True(t, changed)
	got := e.get(c.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.WithinDuration(t, want, *got.CurrentPeriodEnd, time.Minute, "a month from now, not from the disputed period end")
	require.Empty(t, got.BillingSubscriptionID, "the disputed subscription is let go")
}

// The refund of a lost dispute's payment delivered before the dispute's
// suspended event: the late suspended neither puts the row on hold (no
// reinstated would ever lift it) nor leaves the dispute open.
func TestDispute_SuspendedAfterTheRefundOfThatPaymentChangesNothing(t *testing.T) {
	e := newDisputeEnv(t)
	periodA := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	c := e.subscribe("prof_dispute_late", "sub_dlate", periodA)

	// Renewal B is paid; then payment A is refunded for its ended period.
	periodB := time.Now().UTC().AddDate(0, 1, 0).Truncate(time.Second)
	_, err := e.repo.ApplySubscriptionChange(e.ctx, billing.SubscriptionChange{
		Kind: billing.ChangePaid, CandidateKey: c.ID, SubscriptionID: "sub_dlate", PeriodEnd: periodB})
	require.NoError(t, err)
	e.refunded(c, "sub_dlate", "inv_a", time.Now().UTC().Add(-time.Hour))
	e.requireAccess(c, domain.SubscriptionPaid, starterCaps, "refund of the older payment records only")

	e.openedOn(c, "sub_dlate", "dp_a", "inv_a")
	got := e.requireAccess(c, domain.SubscriptionPaid, starterCaps, "late suspended of the refunded payment")
	require.True(t, periodB.Equal(*got.CurrentPeriodEnd))
	closed, err := e.repo.HasReceipt(e.ctx, billing.DisputeClosedKey("sub_dlate", "dp_a"))
	require.NoError(t, err)
	require.True(t, closed, "the refund settled the dispute")

	// A dispute on another payment still puts it on hold.
	e.openedOn(c, "sub_dlate", "dp_b", "inv_b")
	e.requireAccess(c, domain.SubscriptionSuspended, freeCaps, "dispute on an unrefunded payment")
}
