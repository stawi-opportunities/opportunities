//go:build integration

package billing_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func setupStore(t *testing.T) (*billing.Store, context.Context) {
	s, _, ctx := setupStoreDB(t)
	return s, ctx
}

func setupStoreDB(t *testing.T) (*billing.Store, *sql.DB, context.Context) {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	return billing.NewStore(db), db, ctx
}

func TestStore_CreateGetUpdateRoundTrip(t *testing.T) {
	s, ctx := setupStore(t)

	c := billing.Checkout{
		PromptID:    "chk_int_1",
		CandidateID: "cand_int_1",
		PlanID:      "pro",
		Route:       "POLAR",
		Status:      billing.StatusPending,
		AmountCents: 5000,
		Currency:    "USD",
		Country:     "US",
		RedirectURL: "https://pay/x",
	}
	require.NoError(t, s.Create(ctx, c))

	// Create is idempotent on prompt_id.
	require.NoError(t, s.Create(ctx, c))

	got, err := s.GetByPromptID(ctx, "chk_int_1")
	require.NoError(t, err)
	require.Equal(t, "cand_int_1", got.CandidateID)
	require.Equal(t, billing.StatusPending, got.Status)
	require.EqualValues(t, 5000, got.AmountCents)

	updated, changed, err := s.ResolveStatus(ctx, "chk_int_1", billing.StatusPaid, "sub_99", "")
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, billing.StatusPaid, updated.Status)
	require.Equal(t, "sub_99", updated.SubscriptionID)
}

func TestStore_ListPendingOldestFirst(t *testing.T) {
	s, ctx := setupStore(t)
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "p1", CandidateID: "c", PlanID: "starter", Status: billing.StatusPending}))
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "p2", CandidateID: "c", PlanID: "starter", Status: billing.StatusPending}))
	// Resolve one so it drops out of the pending sweep.
	_, _, err := s.ResolveStatus(ctx, "p2", billing.StatusPaid, "", "")
	require.NoError(t, err)

	pending, err := s.ListPending(ctx, 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Equal(t, "p1", pending[0].PromptID)
}

func TestStore_GetMissingIsErrNotFound(t *testing.T) {
	s, ctx := setupStore(t)
	_, err := s.GetByPromptID(ctx, "nope")
	require.ErrorIs(t, err, billing.ErrNotFound)
}

func TestStore_ResolveStatusIsForwardOnly(t *testing.T) {
	s, ctx := setupStore(t)
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "f1", CandidateID: "c", PlanID: "pro"}))

	_, changed, err := s.ResolveStatus(ctx, "f1", billing.StatusPaid, "sub", "")
	require.NoError(t, err)
	require.True(t, changed)

	// Replayed PAID and late FAILED leave the paid row untouched.
	for _, st := range []billing.Status{billing.StatusPaid, billing.StatusFailed, billing.StatusPending} {
		row, changed, err := s.ResolveStatus(ctx, "f1", st, "", "late")
		require.NoError(t, err)
		require.False(t, changed, "status %s", st)
		require.Equal(t, billing.StatusPaid, row.Status)
		require.Empty(t, row.Error)
	}

	// failed -> paid is allowed (late successful charge).
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "f2", CandidateID: "c", PlanID: "pro"}))
	_, _, err = s.ResolveStatus(ctx, "f2", billing.StatusFailed, "", "declined")
	require.NoError(t, err)
	row, changed, err := s.ResolveStatus(ctx, "f2", billing.StatusPaid, "sub", "")
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, billing.StatusPaid, row.Status)

	_, _, err = s.ResolveStatus(ctx, "missing", billing.StatusPaid, "", "")
	require.ErrorIs(t, err, billing.ErrNotFound)
}

func TestStore_ActivationTracking(t *testing.T) {
	s, ctx := setupStore(t)
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "a1", CandidateID: "c", PlanID: "pro"}))
	_, _, err := s.ResolveStatus(ctx, "a1", billing.StatusPaid, "", "")
	require.NoError(t, err)

	un, err := s.ListPaidUnactivated(ctx, 10)
	require.NoError(t, err)
	require.Len(t, un, 1)
	require.Nil(t, un[0].ActivatedAt)

	require.NoError(t, s.MarkActivated(ctx, "a1", billing.OutcomeApplied))
	require.NoError(t, s.MarkActivated(ctx, "a1", billing.OutcomeApplied))
	got, err := s.GetByPromptID(ctx, "a1")
	require.NoError(t, err)
	require.NotNil(t, got.ActivatedAt)

	un, err = s.ListPaidUnactivated(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, un)
}

func paidCheckout(t *testing.T, s *billing.Store, ctx context.Context, id, cand, plan string) {
	t.Helper()
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: id, CandidateID: cand, PlanID: plan}))
	_, _, err := s.ResolveStatus(ctx, id, billing.StatusPaid, "", "")
	require.NoError(t, err)
}

type atomicFulfiller struct{ calls atomic.Int32 }

func (f *atomicFulfiller) FulfillOneTime(context.Context, string, string, string) error {
	f.calls.Add(1)
	time.Sleep(50 * time.Millisecond) // a slow report: widen the race window
	return nil
}

type noSubs struct{}

func (noSubs) ActivateSubscription(context.Context, string, string, string) (bool, error) {
	return true, nil
}
func (noSubs) HoldsSubscription(context.Context, string, string) (bool, error) { return false, nil }

// The status poll, the webhook and the reconciler can all call Activate for
// the same payment at once; the report must be produced exactly once.
func TestActivator_ConcurrentActivationsFulfilOnce(t *testing.T) {
	s, ctx := setupStore(t)
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "race", CandidateID: "c", PlanID: string(billing.ProductATSReport)}))
	ful := &atomicFulfiller{}
	act := billing.NewActivator(s, noSubs{}).WithOneTimeFulfiller(ful)

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			require.NoError(t, act.Activate(ctx, "race", billing.StatusPaid, "", ""))
		}()
	}
	wg.Wait()
	require.EqualValues(t, 1, ful.calls.Load())
	got, err := s.GetByPromptID(ctx, "race")
	require.NoError(t, err)
	require.NotNil(t, got.ActivatedAt)
}

func TestStore_ActivationClaimLeaseBackoffAndLimit(t *testing.T) {
	s, db, ctx := setupStoreDB(t)
	paidCheckout(t, s, ctx, "a", "c", "pro")

	claim, ok, err := s.ClaimActivation(ctx, "a")
	require.NoError(t, err)
	require.True(t, ok)
	_, ok, err = s.ClaimActivation(ctx, "a")
	require.NoError(t, err)
	require.False(t, ok, "a live claim is exclusive")
	due, err := s.ListPaidUnactivated(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, due, "a claimed row is not offered to the reconciler")

	// A claim older than the lease (crashed activator) can be taken over,
	// and the old holder can then no longer release the new claim.
	_, err = db.ExecContext(ctx, `UPDATE candidate_checkouts SET activation_claimed_at = activation_claimed_at - interval '11 minutes' WHERE prompt_id='a'`)
	require.NoError(t, err)
	staleClaim := billing.ActivationClaim{At: claim.At.Add(-11 * time.Minute)}
	newClaim, ok, err := s.ClaimActivation(ctx, "a")
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.ReleaseActivation(ctx, "a", staleClaim, errBoom))
	_, ok, err = s.ClaimActivation(ctx, "a")
	require.NoError(t, err)
	require.False(t, ok, "a stale holder's release must not free the new claim")

	// Failure: claim released, retry pushed into the future, error recorded.
	require.NoError(t, s.ReleaseActivation(ctx, "a", newClaim, errBoom))
	_, ok, err = s.ClaimActivation(ctx, "a")
	require.NoError(t, err)
	require.False(t, ok, "webhook/poll claims wait out the backoff too")
	due, err = s.ListPaidUnactivated(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, due, "backoff not elapsed")
	var attempts int
	var errText string
	var delay float64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT activation_attempts, activation_error,
		EXTRACT(epoch FROM next_activation_at - now()) FROM candidate_checkouts WHERE prompt_id='a'`).Scan(&attempts, &errText, &delay))
	require.Equal(t, 2, attempts)
	require.Equal(t, "boom", errText)
	require.InDelta(t, 60, delay, 5, "30s doubled after the second attempt")

	_, err = db.ExecContext(ctx, `UPDATE candidate_checkouts SET next_activation_at = now() - interval '1 second' WHERE prompt_id='a'`)
	require.NoError(t, err)
	due, err = s.ListPaidUnactivated(ctx, 10)
	require.NoError(t, err)
	require.Len(t, due, 1)

	// Attempt limit: no longer claimable or offered, counted as stuck.
	_, err = db.ExecContext(ctx, `UPDATE candidate_checkouts SET activation_attempts = $1 WHERE prompt_id='a'`, billing.MaxActivationAttempts)
	require.NoError(t, err)
	_, ok, err = s.ClaimActivation(ctx, "a")
	require.NoError(t, err)
	require.False(t, ok)
	due, err = s.ListPaidUnactivated(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, due)
	stuck, err := s.CountStuckActivations(ctx)
	require.NoError(t, err)
	require.EqualValues(t, 1, stuck)

	require.NoError(t, s.MarkActivated(ctx, "a", billing.OutcomeApplied))
	stuck, err = s.CountStuckActivations(ctx)
	require.NoError(t, err)
	require.Zero(t, stuck)
}

func TestStore_HasNewerActivatedSubscriptionUsesPaymentTime(t *testing.T) {
	s, db, ctx := setupStoreDB(t)
	at := func(prompt, col string, ago time.Duration) {
		t.Helper()
		_, err := db.ExecContext(ctx, `UPDATE candidate_checkouts SET `+col+` = now() - make_interval(secs => $2) WHERE prompt_id=$1`, prompt, ago.Seconds())
		require.NoError(t, err)
	}
	// Reviewer scenario: Pro checkout created first and abandoned; Starter
	// bought and activated; then the old Pro link is paid.
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "pro", CandidateID: "c", PlanID: "pro"}))
	at("pro", "created_at", 48*time.Hour)
	paidCheckout(t, s, ctx, "starter", "c", "starter")
	require.NoError(t, s.MarkActivated(ctx, "starter", billing.OutcomeApplied))
	at("starter", "activated_at", time.Hour)
	_, _, err := s.ResolveStatus(ctx, "pro", billing.StatusPaid, "", "")
	require.NoError(t, err)
	pro, err := s.GetByPromptID(ctx, "pro")
	require.NoError(t, err)
	require.NotNil(t, pro.PaidAt)
	newer, err := s.HasNewerActivatedSubscription(ctx, pro)
	require.NoError(t, err)
	require.False(t, newer, "Pro was paid last: it is the latest purchase")

	// Opposite order: a checkout paid earlier whose activation failed, then a
	// later purchase activated — the earlier one must not overwrite it.
	paidCheckout(t, s, ctx, "early", "c", "starter")
	at("early", "paid_at", 3*time.Hour)
	early, err := s.GetByPromptID(ctx, "early")
	require.NoError(t, err)
	newer, err = s.HasNewerActivatedSubscription(ctx, early)
	require.NoError(t, err)
	require.True(t, newer)

	// A superseded checkout or a one-time purchase never counts as newer.
	_, err = db.ExecContext(ctx, `UPDATE candidate_checkouts SET activation_outcome='superseded' WHERE prompt_id='starter'`)
	require.NoError(t, err)
	paidCheckout(t, s, ctx, "report", "c", string(billing.ProductATSReport))
	require.NoError(t, s.MarkActivated(ctx, "report", billing.OutcomeApplied))
	newer, err = s.HasNewerActivatedSubscription(ctx, early)
	require.NoError(t, err)
	require.False(t, newer)

	// Another candidate's purchases never count.
	paidCheckout(t, s, ctx, "other", "someone-else", "pro")
	require.NoError(t, s.MarkActivated(ctx, "other", billing.OutcomeApplied))
	newer, err = s.HasNewerActivatedSubscription(ctx, early)
	require.NoError(t, err)
	require.False(t, newer)

	n, err := s.CountSupersededSince(ctx, time.Now().Add(-24*time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

// Retries can activate an earlier purchase after a later one was paid. The
// later payment must still win: A paid first, B paid second, A's activation
// recorded first — B is not "superseded" by A.
func TestStore_HasNewerActivatedSubscriptionIgnoresActivationOrder(t *testing.T) {
	s, db, ctx := setupStoreDB(t)
	paidCheckout(t, s, ctx, "A", "c", "starter")
	_, err := db.ExecContext(ctx, `UPDATE candidate_checkouts SET paid_at = now() - interval '2 hours' WHERE prompt_id='A'`)
	require.NoError(t, err)
	paidCheckout(t, s, ctx, "B", "c", "pro")
	_, err = db.ExecContext(ctx, `UPDATE candidate_checkouts SET paid_at = now() - interval '1 hour' WHERE prompt_id='B'`)
	require.NoError(t, err)
	require.NoError(t, s.MarkActivated(ctx, "A", billing.OutcomeApplied)) // A's retry ran first

	b, err := s.GetByPromptID(ctx, "B")
	require.NoError(t, err)
	newer, err := s.HasNewerActivatedSubscription(ctx, b)
	require.NoError(t, err)
	require.False(t, newer, "B was paid last; A's later activation does not supersede it")

	a, err := s.GetByPromptID(ctx, "A")
	require.NoError(t, err)
	require.NoError(t, s.MarkActivated(ctx, "B", billing.OutcomeApplied))
	newer, err = s.HasNewerActivatedSubscription(ctx, a)
	require.NoError(t, err)
	require.True(t, newer, "and A, paid first, is superseded by B")
}

func TestStore_PaidAtSetOnceOnPayment(t *testing.T) {
	s, ctx := setupStore(t)
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "p", CandidateID: "c", PlanID: "pro"}))
	_, _, err := s.ResolveStatus(ctx, "p", billing.StatusFailed, "", "declined")
	require.NoError(t, err)
	failed, err := s.GetByPromptID(ctx, "p")
	require.NoError(t, err)
	require.Nil(t, failed.PaidAt, "a failed payment is not paid")
	_, _, err = s.ResolveStatus(ctx, "p", billing.StatusPaid, "", "")
	require.NoError(t, err)
	paid, err := s.GetByPromptID(ctx, "p")
	require.NoError(t, err)
	require.NotNil(t, paid.PaidAt)
}

var errBoom = assertErr("boom")

type assertErr string

func (e assertErr) Error() string { return string(e) }

func TestStore_ListRecentlyFailedRotatesAndBounds(t *testing.T) {
	s, db, ctx := setupStoreDB(t)
	for _, id := range []string{"f_old", "f_a", "f_b", "pending"} {
		require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: id, CandidateID: "c", PlanID: "starter"}))
	}
	for _, id := range []string{"f_old", "f_a", "f_b"} {
		_, _, err := s.ResolveStatus(ctx, id, billing.StatusFailed, "", "expired")
		require.NoError(t, err)
	}
	_, err := db.ExecContext(ctx, `UPDATE candidate_checkouts SET created_at = now() - interval '26 hours' WHERE prompt_id = 'f_old'`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE candidate_checkouts SET updated_at = now() - interval '2 minutes' WHERE prompt_id = 'f_b'`)
	require.NoError(t, err)

	since := time.Now().Add(-billing.LatePaymentWindow)
	got, err := s.ListRecentlyFailed(ctx, since, 10)
	require.NoError(t, err)
	ids := []string{}
	for _, c := range got {
		ids = append(ids, c.PromptID)
	}
	require.Equal(t, []string{"f_b", "f_a"}, ids, "least recently checked first; outside the window excluded")

	// Touching moves a checkout to the back of the queue.
	require.NoError(t, s.TouchChecked(ctx, "f_b"))
	got, err = s.ListRecentlyFailed(ctx, since, 1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "f_a", got[0].PromptID)

	// A late payment still moves failed -> paid.
	row, changed, err := s.ResolveStatus(ctx, "f_a", billing.StatusPaid, "sub_late", "")
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, billing.StatusPaid, row.Status)
}

func TestStore_ListByCandidateMatchesEveryKey(t *testing.T) {
	s, ctx := setupStore(t)
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "by_id", CandidateID: "xid_1", PlanID: "starter"}))
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "by_profile", CandidateID: "prof_1", PlanID: "starter"}))
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "other", CandidateID: "xid_2", PlanID: "starter"}))
	got, err := s.ListByCandidate(ctx, []string{"xid_1", "prof_1"}, 10)
	require.NoError(t, err)
	require.Len(t, got, 2)
	for _, c := range got {
		require.NotEqual(t, "other", c.PromptID)
	}
}

func TestStore_OpenPlanCheckouts(t *testing.T) {
	s, db, ctx := setupStoreDB(t)
	create := func(prompt, cand, plan string, age time.Duration) {
		t.Helper()
		require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: prompt, CandidateID: cand, PlanID: plan, Status: billing.StatusPending,
			Kind: billing.KindSubscription, RedirectURL: "https://pay/" + prompt, BillingSubscriptionID: "sub_" + prompt,
			BillingInvoiceID: "inv_" + prompt}))
		_, err := db.ExecContext(ctx, `UPDATE candidate_checkouts SET created_at = now() - make_interval(secs => $2) WHERE prompt_id = $1`,
			prompt, age.Seconds())
		require.NoError(t, err)
	}
	resolve := func(prompt string, st billing.Status, msg string) {
		t.Helper()
		_, _, err := s.ResolveStatus(ctx, prompt, st, "", msg)
		require.NoError(t, err)
	}
	create("managed", "c", "managed", time.Minute)
	create("starter", "c", "starter", 2*time.Minute)
	create("expired", "c", "starter", 20*time.Hour)
	resolve("expired", billing.StatusFailed, "expired")
	create("replaced", "c", "starter", time.Hour)
	resolve("replaced", billing.StatusFailed, "replaced by a newer checkout")
	create("too_old", "c", "starter", 26*time.Hour)
	create("other", "c2", "starter", time.Minute)
	create("applying", "c3", "starter", time.Minute)
	resolve("applying", billing.StatusPaid, "")
	create("done", "c4", "starter", time.Minute)
	resolve("done", billing.StatusPaid, "")
	_, err := db.ExecContext(ctx, `UPDATE candidate_checkouts SET activated_at = now() WHERE prompt_id = 'done'`)
	require.NoError(t, err)
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "pass", CandidateID: "c5", PlanID: "starter",
		Status: billing.StatusPending, RedirectURL: "https://pay/pass"}))

	// A month bought by mobile money counts; a job post of the same buyer,
	// invoiced the same way, does not.
	for prompt, plan := range map[string]string{"month": "managed", "post": "post_14d", "report": "ats_report"} {
		require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: prompt, CandidateID: "c6", PlanID: plan, Status: billing.StatusPending,
			Kind: billing.KindInvoice, RedirectURL: "https://pay/" + prompt, BillingSubscriptionID: "sub_" + prompt}))
	}

	for cand, want := range map[string][]string{
		"c6": {"month"},
		"c":  {"managed", "starter", "expired"},
		"c3": {"applying"},
		"c4": nil,
		"c5": nil, // a pass checkout is not a subscription checkout
	} {
		rows, err := s.OpenPlanCheckouts(ctx, cand, time.Now().Add(-billing.SubscriptionPayableWindow))
		require.NoError(t, err)
		var got []string
		for _, r := range rows {
			got = append(got, r.PromptID)
			require.Equal(t, "sub_"+r.PromptID, r.BillingSubscriptionID)
			require.Equal(t, "https://pay/"+r.PromptID, r.RedirectURL)
		}
		require.Equal(t, want, got, cand)
	}
}

// A checkout that had already failed when a newer one replaced it is marked
// replaced: the next purchase does not close it again. A late payment of it
// is still recorded, and once its refund is noted the payer is not blocked.
func TestStore_ReplacingAFailedCheckout(t *testing.T) {
	s, db, ctx := setupStoreDB(t)
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "old", CandidateID: "c", PlanID: "starter", Status: billing.StatusPending,
		Kind: billing.KindSubscription, RedirectURL: "https://pay/old", BillingSubscriptionID: "sub_old"}))
	open := func() int {
		t.Helper()
		rows, err := s.OpenPlanCheckouts(ctx, "c", time.Now().Add(-billing.SubscriptionPayableWindow))
		require.NoError(t, err)
		return len(rows)
	}
	resolve := func(st billing.Status, msg string) (billing.Checkout, bool) {
		t.Helper()
		row, changed, err := s.ResolveStatus(ctx, "old", st, "", msg)
		require.NoError(t, err)
		return row, changed
	}
	resolve(billing.StatusFailed, "session expired")
	require.Equal(t, 1, open())
	row, changed := resolve(billing.StatusFailed, "declined")
	require.False(t, changed)
	require.Equal(t, "session expired", row.Error, "only a replacement re-marks a failed checkout")

	row, changed = resolve(billing.StatusFailed, "replaced by a newer checkout")
	require.True(t, changed)
	require.Equal(t, billing.StatusFailed, row.Status)
	require.Equal(t, "replaced by a newer checkout", row.Error)
	require.Zero(t, open())
	_, changed = resolve(billing.StatusFailed, "replaced by a newer checkout")
	require.False(t, changed, "marked once")

	_, changed = resolve(billing.StatusPaid, "")
	require.True(t, changed)
	require.Equal(t, 1, open(), "paid, not handled yet")
	require.NoError(t, s.MarkActivated(ctx, "old", billing.OutcomeRefundDue))
	require.Zero(t, open(), "the payer can buy again")
	var outcome string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT activation_outcome FROM candidate_checkouts WHERE prompt_id = 'old'`).Scan(&outcome))
	require.Equal(t, "refund_due", outcome)
}

func TestStore_CountUnrefunded(t *testing.T) {
	s, db, ctx := setupStoreDB(t)
	count := func(outcome string) int64 {
		t.Helper()
		n, err := s.CountUnrefunded(ctx, outcome)
		require.NoError(t, err)
		return n
	}
	for i, outcome := range []string{billing.OutcomeDuplicateSubscription, billing.OutcomeRefundDue} {
		first, second := fmt.Sprintf("a%d", i), fmt.Sprintf("b%d", i)
		for _, p := range []string{first, second} {
			paidCheckout(t, s, ctx, p, "c", "starter")
			require.NoError(t, s.MarkActivated(ctx, p, outcome))
		}
		require.EqualValues(t, 2, count(outcome))
		_, err := db.ExecContext(ctx, `UPDATE candidate_checkouts SET refund_applied_at = now() WHERE prompt_id = $1`, first)
		require.NoError(t, err)
		require.EqualValues(t, 1, count(outcome), "a refunded one is settled")
	}
}

// A refund is recorded on a paid checkout only, once.
func TestStore_MarkRefunded(t *testing.T) {
	s, ctx := setupStore(t)
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "r1", CandidateID: "c", PlanID: "post_14d", Status: billing.StatusPending}))

	_, _, err := s.MarkRefunded(ctx, "r1")
	require.ErrorIs(t, err, billing.ErrNotRefundable, "a pending checkout was not paid")
	_, _, err = s.MarkRefunded(ctx, "missing")
	require.ErrorIs(t, err, billing.ErrNotFound)

	_, _, err = s.ResolveStatus(ctx, "r1", billing.StatusPaid, "", "")
	require.NoError(t, err)
	row, changed, err := s.MarkRefunded(ctx, "r1")
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, billing.StatusRefunded, row.Status)
	_, changed, err = s.MarkRefunded(ctx, "r1")
	require.NoError(t, err)
	require.False(t, changed, "already refunded")

	// A refunded checkout is never paid again by a late notification.
	_, changed, err = s.ResolveStatus(ctx, "r1", billing.StatusPaid, "", "")
	require.NoError(t, err)
	require.False(t, changed)
	_, claimed, err := s.ClaimActivation(ctx, "r1")
	require.NoError(t, err)
	require.False(t, claimed, "nothing is granted for a refunded checkout")
}

// A refund is not recorded while an activation holds a live claim; once
// recorded no activation can claim it, and it is swept until applied.
func TestStore_RefundLifecycle(t *testing.T) {
	s, ctx := setupStore(t)
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "rl1", CandidateID: "c", PlanID: "post_14d", Status: billing.StatusPending}))
	_, _, err := s.ResolveStatus(ctx, "rl1", billing.StatusPaid, "", "")
	require.NoError(t, err)
	_, ok, err := s.ClaimActivation(ctx, "rl1")
	require.NoError(t, err)
	require.True(t, ok)

	_, _, err = s.MarkRefunded(ctx, "rl1")
	require.ErrorIs(t, err, billing.ErrActivationRunning)
	require.ErrorIs(t, s.MarkRefundApplied(ctx, "rl1"), billing.ErrNotFound, "not refunded yet")

	require.NoError(t, s.MarkActivated(ctx, "rl1", billing.OutcomeApplied))
	_, changed, err := s.MarkRefunded(ctx, "rl1")
	require.NoError(t, err)
	require.True(t, changed)

	since := time.Now().Add(-time.Hour)
	rows, err := s.ListRefundSweep(ctx, since, 50)
	require.NoError(t, err)
	require.Contains(t, promptIDs(rows), "rl1", "refunded, not applied: swept")
	require.Equal(t, billing.StatusRefunded, rows[0].Status, "unapplied refunds come first")

	require.NoError(t, s.MarkRefundApplied(ctx, "rl1"))
	require.NoError(t, s.MarkRefundApplied(ctx, "rl1"), "idempotent")
	row, err := s.GetByPromptID(ctx, "rl1")
	require.NoError(t, err)
	require.NotNil(t, row.RefundAppliedAt)
	rows, err = s.ListRefundSweep(ctx, since, 50)
	require.NoError(t, err)
	require.NotContains(t, promptIDs(rows), "rl1")
}

// Paid checkouts in the window are swept newest first; a partial refund is
// noted once per amount.
func TestStore_RefundSweepAndPartialNotes(t *testing.T) {
	s, ctx := setupStore(t)
	for _, id := range []string{"ps1", "ps2"} {
		require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: id, CandidateID: "c", PlanID: "post_14d", Status: billing.StatusPending}))
		_, _, err := s.ResolveStatus(ctx, id, billing.StatusPaid, "", "")
		require.NoError(t, err)
	}
	rows, err := s.ListRefundSweep(ctx, time.Now().Add(-time.Hour), 50)
	require.NoError(t, err)
	ids := promptIDs(rows)
	require.Contains(t, ids, "ps1")
	require.Contains(t, ids, "ps2")
	rows, err = s.ListRefundSweep(ctx, time.Now().Add(time.Hour), 50)
	require.NoError(t, err)
	require.NotContains(t, promptIDs(rows), "ps1", "outside the window")

	first, err := s.NotePartialRefund(ctx, "ps1", "2.00 USD")
	require.NoError(t, err)
	require.True(t, first)
	first, err = s.NotePartialRefund(ctx, "ps1", "2.00 USD")
	require.NoError(t, err)
	require.False(t, first)
	first, err = s.NotePartialRefund(ctx, "ps1", "3.00 USD")
	require.NoError(t, err)
	require.True(t, first)
}

func promptIDs(rows []billing.Checkout) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.PromptID
	}
	return out
}

// The price a checkout charges is kept with it: the US dollar amount, the
// rate and when that rate was true.
func TestStore_KeepsTheRateOfTheAmount(t *testing.T) {
	s, ctx := setupStore(t)
	price := priceIn(t, starterPlan(t), "KE", "")
	row := billing.Checkout{PromptID: "chk_kes", CandidateID: "cand_fx", PlanID: "starter", Status: billing.StatusPending,
		Kind: billing.KindInvoice, AmountCents: price.AmountMinor, Currency: price.Currency}
	require.NoError(t, s.Create(ctx, row.PricedAt(price)))
	got, err := s.GetByPromptID(ctx, "chk_kes")
	require.NoError(t, err)
	require.Equal(t, int64(143300), got.AmountCents)
	require.Equal(t, int64(1100), got.USDCents)
	require.Equal(t, int64(130_230_000), got.RateMicros)
	require.Equal(t, price.Rate.RateID, got.RateID)
	require.NotNil(t, got.RateAt)
	require.WithinDuration(t, price.Rate.At, *got.RateAt, time.Second)

	usd := priceIn(t, starterPlan(t), "US", "")
	row.PromptID, row.AmountCents, row.Currency = "chk_usd", usd.AmountMinor, usd.Currency
	require.NoError(t, s.Create(ctx, row.PricedAt(usd)))
	got, err = s.GetByPromptID(ctx, "chk_usd")
	require.NoError(t, err)
	require.Equal(t, int64(1100), got.USDCents)
	require.Zero(t, got.RateMicros)
	require.Empty(t, got.RateID)
	require.Nil(t, got.RateAt)

	last, err := s.LastCheckoutID(ctx, "cand_fx")
	require.NoError(t, err)
	require.Equal(t, "chk_usd", last)
	last, err = s.LastCheckoutID(ctx, "nobody")
	require.NoError(t, err)
	require.Empty(t, last)
}

// An invoiced purchase keeps billing's invoice and session on its row, and
// every read (lookups, sweeps) returns them.
func TestStore_InvoicedPurchaseRoundTripsBillingRefs(t *testing.T) {
	s, ctx := setupStore(t)
	c := billing.Checkout{
		PromptID: "chk_inv_1", CandidateID: "cand_inv", PlanID: string(billing.ProductATSReport),
		Status: billing.StatusPending, AmountCents: 26050, Currency: "KES",
		Kind: billing.KindInvoice, BillingInvoiceID: "inv_1", BillingSessionRef: "sess_1",
	}
	require.NoError(t, s.Create(ctx, c))

	got, err := s.GetByPromptID(ctx, "chk_inv_1")
	require.NoError(t, err)
	require.Equal(t, billing.KindInvoice, got.Kind)
	require.Equal(t, "inv_1", got.BillingInvoiceID)
	require.Equal(t, "sess_1", got.BillingSessionRef)
	require.Equal(t, "sess_1", got.SessionRef())

	pending, err := s.ListPending(ctx, 10)
	require.NoError(t, err)
	require.Len(t, pending, 1)
	require.Equal(t, "sess_1", pending[0].SessionRef(), "the reconciler polls billing's session")

	paid, changed, err := s.ResolveStatus(ctx, "chk_inv_1", billing.StatusPaid, "", "")
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "sess_1", paid.BillingSessionRef)

	sweep, err := s.ListRefundSweep(ctx, time.Now().Add(-time.Hour), 10)
	require.NoError(t, err)
	require.Len(t, sweep, 1)
	require.Equal(t, "sess_1", sweep[0].SessionRef(), "refund checks read billing's session")

	byCand, err := s.ListByCandidate(ctx, []string{"cand_inv"}, 10)
	require.NoError(t, err)
	require.Len(t, byCand, 1)
	require.Equal(t, "inv_1", byCand[0].BillingInvoiceID)
}

// A payment notification may name billing's checkout session of an
// invoiced purchase instead of the purchase id: it resolves the purchase,
// activates it once under the purchase id, and never stores the session's
// payment prompt as a subscription id.
func TestActivator_InvoicedPurchaseResolvesBySessionRef(t *testing.T) {
	s, ctx := setupStore(t)
	require.NoError(t, s.Create(ctx, billing.Checkout{
		PromptID: "chk_inv_wh", CandidateID: "cand_wh", PlanID: string(billing.ProductATSReport),
		Status: billing.StatusRedirect, AmountCents: 500, Currency: "USD",
		Kind: billing.KindInvoice, BillingInvoiceID: "inv_wh", BillingSessionRef: "sess_wh",
	}))
	require.Error(t, s.Create(ctx, billing.Checkout{
		PromptID: "chk_inv_dup", CandidateID: "cand_wh", PlanID: string(billing.ProductATSReport),
		Kind: billing.KindInvoice, BillingSessionRef: "sess_wh",
	}), "one billing session pays one purchase")
	// An unrelated pending row with no session ref must never match an empty ref.
	require.NoError(t, s.Create(ctx, billing.Checkout{PromptID: "chk_other", CandidateID: "c2", PlanID: "pro"}))

	col := &fakeCollection{confirm: billing.ConfirmPaymentResult{Paid: true, InvoiceID: "inv_wh", InvoiceState: "PAID"}}
	ful := &atomicFulfiller{}
	act := billing.NewActivator(s, noSubs{}).WithOneTimeFulfiller(ful).WithInvoices(col)

	require.NoError(t, act.Activate(ctx, "sess_wh", billing.StatusPaid, "pr_payment_1", ""))
	require.NoError(t, act.Activate(ctx, "chk_inv_wh", billing.StatusPaid, "pr_payment_1", ""), "a replay by purchase id changes nothing")

	got, err := s.GetByPromptID(ctx, "chk_inv_wh")
	require.NoError(t, err)
	require.Equal(t, billing.StatusPaid, got.Status)
	require.NotNil(t, got.ActivatedAt, "the claim is recorded under the purchase id")
	require.Empty(t, got.SubscriptionID, "a session's payment prompt is not a subscription")
	require.EqualValues(t, 1, ful.calls.Load())
	require.Equal(t, []string{"sess_wh"}, col.confirms, "billing settles its own session")

	other, err := s.GetByPromptID(ctx, "chk_other")
	require.NoError(t, err)
	require.Equal(t, billing.StatusPending, other.Status)

	_, _, err = s.ResolveStatus(ctx, "", billing.StatusPaid, "", "")
	require.ErrorIs(t, err, billing.ErrNotFound, "an empty ref matches no row")
}
