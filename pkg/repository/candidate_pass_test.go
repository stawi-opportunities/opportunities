//go:build integration

package repository_test

import (
	"context"
	"database/sql"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
)

// passEnv is a migrated database with a candidate whose product id is an
// xid distinct from its profile id — the shape of every row created since
// the two were separated, and of the production row.
type passEnv struct {
	t    *testing.T
	ctx  context.Context
	db   *sql.DB
	repo *repository.CandidateRepository
}

func newPassEnv(t *testing.T) *passEnv {
	t.Helper()
	g, db, ctx := setupCandidateDB(t)
	return &passEnv{t: t, ctx: ctx, db: db,
		repo: repository.NewCandidateRepository(func(_ context.Context, _ bool) *gorm.DB { return g })}
}

func (e *passEnv) exec(q string, args ...any) {
	e.t.Helper()
	_, err := e.db.ExecContext(e.ctx, q, args...)
	require.NoError(e.t, err)
}

// seed creates the job-seeker for profileID through the production path and
// gives it a match index keyed by the profile id with free caps.
func (e *passEnv) seed(profileID string) *domain.CandidateProfile {
	e.t.Helper()
	c, err := e.repo.EnsureByProfileID(e.ctx, profileID)
	require.NoError(e.t, err)
	require.NotEqual(e.t, profileID, c.ID, "new rows get a product-local id")
	e.exec(`INSERT INTO candidate_match_indexes (candidate_id, embedding, daily_cap, weekly_cap)
	        VALUES ($1, array_fill(0.1::real, ARRAY[1024])::vector, 1, 3)`, profileID)
	return c
}

func (e *passEnv) caps(key string) (daily, weekly int) {
	e.t.Helper()
	require.NoError(e.t, e.db.QueryRowContext(e.ctx,
		`SELECT daily_cap, weekly_cap FROM candidate_match_indexes WHERE candidate_id = $1`, key).Scan(&daily, &weekly))
	return daily, weekly
}

// passEndFrom is what the database computes for "from + one pass": the
// month arithmetic runs in the database's time zone, so a Go-side
// AddDate in local time disagrees whenever local and database dates fall
// in different months (e.g. 00:05 EAT on the 1st).
func (e *passEnv) passEndFrom(from string, args ...any) time.Time {
	e.t.Helper()
	var at time.Time
	require.NoError(e.t, e.db.QueryRowContext(e.ctx,
		`SELECT (`+from+`) + $`+fmt.Sprint(len(args)+1)+`::interval`, append(args, repository.PassLength)...).Scan(&at))
	return at
}

func (e *passEnv) row(id string) *domain.CandidateProfile {
	e.t.Helper()
	c, err := e.repo.GetByID(e.ctx, id)
	require.NoError(e.t, err)
	require.NotNil(e.t, c)
	return c
}

func TestEnsureByProfileID_ConcurrentRequestsCreateOneRow(t *testing.T) {
	e := newPassEnv(t)
	const n = 16
	ids := make([]string, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			c, err := e.repo.EnsureByProfileID(e.ctx, "prof_race")
			if err == nil {
				ids[i] = c.ID
			}
		}(i)
	}
	close(start)
	wg.Wait()
	for _, id := range ids {
		require.NotEmpty(t, id)
		require.Equal(t, ids[0], id, "every request resolves the same row")
	}
	var count int
	require.NoError(t, e.db.QueryRowContext(e.ctx,
		`SELECT count(*) FROM candidate_profiles WHERE profile_id = 'prof_race'`).Scan(&count))
	require.Equal(t, 1, count)

	// The unique index is partial: legacy rows without a profile id and
	// soft-deleted rows do not collide.
	e.exec(`INSERT INTO candidate_profiles (id, profile_id) VALUES ('legacy_a', ''), ('legacy_b', '')`)
	e.exec(`UPDATE candidate_profiles SET deleted_at = now() WHERE profile_id = 'prof_race'`)
	c, err := e.repo.EnsureByProfileID(e.ctx, "prof_race")
	require.NoError(t, err)
	require.NotEqual(t, ids[0], c.ID, "a soft-deleted row does not block a new one")
	_, err = e.db.ExecContext(e.ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ('dup', 'prof_race')`)
	require.Error(t, err, "a second live row for one profile is refused")
}

func TestActivateSubscription_KeysCapsOnProfileIDMatchIndex(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_pay")

	// The ledger keys checkouts by the product id.
	changed, err := e.repo.ActivateSubscription(e.ctx, c.ID, "sub_1", "starter")
	require.NoError(t, err)
	require.True(t, changed)
	got := e.row(c.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.Equal(t, "starter", got.PlanID)
	require.NotNil(t, got.CurrentPeriodEnd)
	require.WithinDuration(t, e.passEndFrom("now()"), *got.CurrentPeriodEnd, time.Minute)
	daily, weekly := e.caps("prof_pay")
	require.Equal(t, []int{2, 5}, []int{daily, weekly}, "paid caps land on the profile-keyed index")

	// Replays of the same payment change nothing.
	changed, err = e.repo.ActivateSubscription(e.ctx, c.ID, "sub_1", "starter")
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, got.CurrentPeriodEnd.UTC(), e.row(c.ID).CurrentPeriodEnd.UTC())

	// Buying the next month before the pass ends adds a month to its end.
	firstEnd := *got.CurrentPeriodEnd
	changed, err = e.repo.ActivateSubscription(e.ctx, "prof_pay", "sub_2", "managed")
	require.NoError(t, err)
	require.True(t, changed)
	got = e.row(c.ID)
	require.WithinDuration(t, e.passEndFrom("$1::timestamptz", firstEnd), *got.CurrentPeriodEnd, time.Second)
	daily, weekly = e.caps("prof_pay")
	require.Equal(t, []int{50, 0}, []int{daily, weekly})

	// An expired pass restarts from now.
	e.exec(`UPDATE candidate_profiles SET subscription='free', current_period_end = now() - interval '10 days' WHERE id=$1`, c.ID)
	_, err = e.repo.ActivateSubscription(e.ctx, c.ID, "sub_3", "starter")
	require.NoError(t, err)
	require.WithinDuration(t, e.passEndFrom("now()"), *e.row(c.ID).CurrentPeriodEnd, time.Minute)

	// Granting to nobody is an error, not a silent success.
	_, err = e.repo.ActivateSubscription(e.ctx, "nobody", "sub_x", "starter")
	require.ErrorIs(t, err, repository.ErrCandidateNotFound)
}

func TestActivateSubscription_CapsFailureRollsBackGrant(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_caps")
	e.exec(`ALTER TABLE candidate_match_indexes RENAME TO candidate_match_indexes_gone`)
	t.Cleanup(func() {
		_, _ = e.db.ExecContext(context.Background(), `ALTER TABLE candidate_match_indexes_gone RENAME TO candidate_match_indexes`)
	})
	_, err := e.repo.ActivateSubscription(e.ctx, c.ID, "sub_1", "starter")
	require.Error(t, err, "a failed caps update is surfaced so the activation is retried")
	require.Equal(t, domain.SubscriptionFree, e.row(c.ID).Subscription, "and the grant rolls back with it")
}

func TestScheduleCancelAtPeriodEnd(t *testing.T) {
	e := newPassEnv(t)

	_, err := e.repo.ScheduleCancelAtPeriodEnd(e.ctx, "prof_none")
	require.ErrorIs(t, err, repository.ErrCandidateNotFound, "no row: an error, never a nil dereference")

	free := e.seed("prof_free")
	_, err = e.repo.ScheduleCancelAtPeriodEnd(e.ctx, free.ID)
	require.ErrorIs(t, err, repository.ErrNoActivePass)

	paid := e.seed("prof_cancel")
	_, err = e.repo.ActivateSubscription(e.ctx, paid.ID, "sub_1", "starter")
	require.NoError(t, err)
	end := *e.row(paid.ID).CurrentPeriodEnd
	got, err := e.repo.ScheduleCancelAtPeriodEnd(e.ctx, "prof_cancel")
	require.NoError(t, err)
	require.WithinDuration(t, end, got, time.Millisecond)
	row := e.row(paid.ID)
	require.True(t, row.CancelAtPeriodEnd)
	require.Equal(t, domain.SubscriptionPaid, row.Subscription, "access stays until the pass ends")
	require.WithinDuration(t, end, *row.CurrentPeriodEnd, time.Millisecond)
}

func TestChangePlanAndExpiry_KeyCapsOnProfileIDMatchIndex(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_plan")
	_, err := e.repo.ActivateSubscription(e.ctx, c.ID, "sub_1", "starter")
	require.NoError(t, err)

	require.NoError(t, e.repo.ChangePlan(e.ctx, "prof_plan", "managed", true))
	daily, weekly := e.caps("prof_plan")
	require.Equal(t, []int{50, 0}, []int{daily, weekly})

	require.ErrorIs(t, e.repo.ChangePlan(e.ctx, "nobody", "managed", true), repository.ErrCandidateNotFound)

	e.exec(`UPDATE candidate_profiles SET current_period_end = now() - interval '1 minute' WHERE id=$1`, c.ID)
	n, err := e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Equal(t, domain.SubscriptionFree, e.row(c.ID).Subscription)
	daily, weekly = e.caps("prof_plan")
	require.Equal(t, []int{1, 3}, []int{daily, weekly}, "free caps restored on the profile-keyed index")
}

// Onboarding reads the row, then writes it. A payment that lands between
// the two must survive the write.
func TestSaveOnboarding_DoesNotOverwriteBilling(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_onb")
	stale := e.row(c.ID) // onboarding's read: free, no plan

	_, err := e.repo.ActivateSubscription(e.ctx, c.ID, "sub_1", "managed")
	require.NoError(t, err)

	stale.TargetJobTitle = "Engineer"
	stale.Status = domain.CandidateActive
	stale.PlanID = "starter"
	require.NoError(t, e.repo.SaveOnboarding(e.ctx, stale))

	got := e.row(c.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.Equal(t, "sub_1", got.SubscriptionID)
	require.Equal(t, "managed", got.PlanID, "an entitled row keeps its plan")
	require.NotNil(t, got.CurrentPeriodEnd)
	require.Equal(t, "Engineer", got.TargetJobTitle)
	require.Equal(t, domain.CandidateActive, got.Status)

	free := e.seed("prof_onb_free")
	free.PlanID = "starter"
	require.NoError(t, e.repo.SaveOnboarding(e.ctx, free))
	require.Equal(t, "starter", e.row(free.ID).PlanID, "an unentitled row takes the picked plan")

	missing := &domain.CandidateProfile{ProfileID: "prof_nope"}
	missing.ID = "nope"
	require.ErrorIs(t, e.repo.SaveOnboarding(e.ctx, missing), repository.ErrCandidateNotFound)
	blank := e.row(free.ID)
	blank.ProfileID = ""
	require.Error(t, e.repo.SaveOnboarding(e.ctx, blank), "never blanks the profile id (the match key)")
}

// The onboarding minimum (job + country) round-trips through the real row,
// and optional answers (town, WhatsApp opt-in, phone contact ids) are only
// ever added: a resubmit that leaves them blank keeps the earlier values.
func TestSaveOnboarding_MinimumAndOptionalAnswers(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_cvless")
	require.Equal(t, []string{domain.OnboardingNeedJob, domain.OnboardingNeedCountry},
		e.row(c.ID).OnboardingMissing(), "a fresh job-seeker row is not onboarded")

	first := e.row(c.ID)
	first.TargetJobTitle = "Cook"
	first.PreferredRoles = "Cook, House help"
	first.PreferredLocations = "Kisumu"
	first.CommWhatsapp = true
	first.CVContactIDs = []string{"contact_1"}
	require.NoError(t, e.repo.SaveOnboarding(e.ctx, first))
	require.Equal(t, []string{domain.OnboardingNeedCountry}, e.row(c.ID).OnboardingMissing(),
		"abandoned before the country: still incomplete")

	again := e.row(c.ID)
	again.PreferredCountries = "KE"
	again.PreferredLocations = ""
	again.CommWhatsapp = false
	again.CVContactIDs = nil
	require.NoError(t, e.repo.SaveOnboarding(e.ctx, again))

	got := e.row(c.ID)
	require.Empty(t, got.OnboardingMissing())
	require.Equal(t, "Kisumu", got.PreferredLocations)
	require.True(t, got.CommWhatsapp)
	require.Equal(t, []string{"contact_1"}, []string(got.CVContactIDs))
}

// The onboarding "job alerts on WhatsApp" opt-in is the seeker's choice to
// have match alerts on; a resubmit without it leaves the choice alone, and
// a row without it has made no choice.
func TestSaveOnboarding_AlertsOptInIsAChoice(t *testing.T) {
	e := newPassEnv(t)
	quiet := e.seed("prof_noalerts")
	c := e.seed("prof_alerts")

	q := e.row(quiet.ID)
	q.TargetJobTitle = "Cook"
	require.NoError(t, e.repo.SaveOnboarding(e.ctx, q))
	require.Nil(t, e.row(quiet.ID).MatchAlertsChosenAt, "no opt-in, no choice")

	first := e.row(c.ID)
	first.TargetJobTitle = "Cook"
	first.MatchAlerts = true
	require.NoError(t, e.repo.SaveOnboarding(e.ctx, first))
	got := e.row(c.ID)
	require.True(t, got.MatchAlerts)
	require.NotNil(t, got.MatchAlertsChosenAt)
	chosenAt := *got.MatchAlertsChosenAt

	again := e.row(c.ID)
	again.MatchAlerts = false
	require.NoError(t, e.repo.SaveOnboarding(e.ctx, again))
	got = e.row(c.ID)
	require.True(t, got.MatchAlerts, "a resubmit without the opt-in keeps it")
	require.True(t, got.MatchAlertsOn())
	require.WithinDuration(t, chosenAt, *got.MatchAlertsChosenAt, time.Millisecond)
}

func TestListPaidActiveAfter_PagesEntitledOnly(t *testing.T) {
	e := newPassEnv(t)
	e.exec(`INSERT INTO candidate_profiles (id, profile_id, status, subscription) VALUES
		('c1','p1','active','paid'), ('c2','p2','active','trial'), ('c3','p3','active','past_due'),
		('c4','p4','active','active'), ('c5','p5','active','paid'),
		('c6','p6','active','free'), ('c7','p7','active','cancelled'), ('c8','p8','paused','paid')`)
	var seen []string
	after := ""
	for range 10 {
		page, err := e.repo.ListPaidActiveAfter(e.ctx, after, 2)
		require.NoError(t, err)
		if len(page) == 0 {
			break
		}
		require.LessOrEqual(t, len(page), 2)
		for _, c := range page {
			seen = append(seen, c.ID)
		}
		after = page[len(page)-1].ID
	}
	require.Equal(t, []string{"c1", "c2", "c4", "c5"}, seen, "a paused plan (past_due) gets the free digest")
}

func TestListUnpaidWithProfile_IsComplementOfEntitled(t *testing.T) {
	e := newPassEnv(t)
	e.exec(`INSERT INTO candidate_profiles (id, profile_id, status, subscription, subscription_id) VALUES
		('u1','p1','active','free',''), ('u2','p2','active','cancelled','sub'),
		('u3','p3','active','paid',''), ('u4','p4','active','trial',''), ('u5','p5','active','past_due','sub'),
		('u6','p6','unverified','free','')`)
	rows, err := e.repo.ListUnpaidWithProfile(e.ctx, 100)
	require.NoError(t, err)
	var ids []string
	for _, c := range rows {
		ids = append(ids, c.ID)
	}
	// paid without a subscription id is entitled (the tier decides), so it
	// gets the paid digest, not this one; a paused plan gets this one.
	require.Equal(t, []string{"u1", "u2", "u5"}, ids)
}

func TestPassNotices_ClaimOncePerPeriod(t *testing.T) {
	e := newPassEnv(t)
	now := time.Now().UTC()
	e.exec(`INSERT INTO candidate_profiles (id, profile_id, status, subscription, plan_id, current_period_end, cancel_at_period_end) VALUES
		('soon','p_soon','active','paid','starter', $1, false),
		('soon_opted_out','p_oo','active','paid','starter', $1, true),
		('later','p_later','active','paid','starter', $2, false),
		('ended','p_ended','active','free','', $3, false),
		('ended_cancelled','p_ec','active','cancelled','', $3, false),
		('ended_long_ago','p_old','active','free','', $4, false)`,
		now.Add(48*time.Hour), now.Add(10*24*time.Hour), now.Add(-24*time.Hour), now.Add(-5*24*time.Hour))

	claimIDs := func(ns []domain.PassNotice, err error) []string {
		t.Helper()
		require.NoError(t, err)
		out := []string{}
		for _, n := range ns {
			out = append(out, n.CandidateID)
		}
		return out
	}

	soon, err := e.repo.ClaimPassReminders(e.ctx, now, 72*time.Hour, 10)
	require.Equal(t, []string{"soon"}, claimIDs(soon, err))
	require.Equal(t, "p_soon", soon[0].ProfileID)
	require.Equal(t, "starter", soon[0].PlanID)
	require.Empty(t, claimIDs(e.repo.ClaimPassReminders(e.ctx, now, 72*time.Hour, 10)), "claimed once per period")

	// A failed send releases the claim for the next run.
	require.NoError(t, e.repo.ReleasePassReminder(e.ctx, soon[0]))
	require.Equal(t, []string{"soon"}, claimIDs(e.repo.ClaimPassReminders(e.ctx, now, 72*time.Hour, 10)))

	// Buying the next month opens a new period: its reminder is due when
	// that one nears its end.
	e.exec(`UPDATE candidate_profiles SET current_period_end = current_period_end + interval '1 month' WHERE id = 'soon'`)
	require.Empty(t, claimIDs(e.repo.ClaimPassReminders(e.ctx, now, 72*time.Hour, 10)))
	nextEnd := *e.row("soon").CurrentPeriodEnd
	require.Equal(t, []string{"soon"}, claimIDs(e.repo.ClaimPassReminders(e.ctx, nextEnd.Add(-24*time.Hour), 72*time.Hour, 10)))

	ended, err := e.repo.ClaimPassExpiryNotices(e.ctx, now, 72*time.Hour, 10)
	require.Equal(t, []string{"ended"}, claimIDs(ended, err))
	require.Empty(t, claimIDs(e.repo.ClaimPassExpiryNotices(e.ctx, now, 72*time.Hour, 10)))
	require.NoError(t, e.repo.ReleasePassExpiryNotice(e.ctx, ended[0]))
	require.Equal(t, []string{"ended"}, claimIDs(e.repo.ClaimPassExpiryNotices(e.ctx, now, 72*time.Hour, 10)))
}

func TestPassNotices_ConcurrentClaimsNeverDoubleSend(t *testing.T) {
	e := newPassEnv(t)
	now := time.Now().UTC()
	for i := range 30 {
		e.exec(`INSERT INTO candidate_profiles (id, profile_id, status, subscription, current_period_end)
		        VALUES ($1, $2, 'active', 'paid', $3)`,
			"c"+string(rune('a'+i%26))+string(rune('a'+i/26)), "p"+string(rune('a'+i%26))+string(rune('a'+i/26)), now.Add(24*time.Hour))
	}
	var mu sync.Mutex
	got := map[string]int{}
	var wg sync.WaitGroup
	var firstErr error
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ns, err := e.repo.ClaimPassReminders(e.ctx, now, 72*time.Hour, 7)
			mu.Lock()
			defer mu.Unlock()
			if err != nil && firstErr == nil {
				firstErr = err
			}
			for _, n := range ns {
				got[n.CandidateID]++
			}
		}()
	}
	wg.Wait()
	require.NoError(t, firstErr)
	for id, n := range got {
		require.Equal(t, 1, n, "%s claimed by more than one run", id)
	}
	require.Len(t, got, 30)
}

// An opted-out pass that ends becomes cancelled and, like a lapsed one,
// loses its plan and paid match caps; trial rows with an ended period end too.
func TestFinalizeExpired_OptedOutAndTrialLosePaidCaps(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_optout")
	_, err := e.repo.ActivateSubscription(e.ctx, c.ID, "chk_1", "managed")
	require.NoError(t, err)
	_, err = e.repo.ScheduleCancelAtPeriodEnd(e.ctx, c.ID)
	require.NoError(t, err)
	trial := e.seed("prof_trial")
	e.exec(`UPDATE candidate_profiles SET subscription='trial', plan_id='starter', current_period_end = now() - interval '1 hour' WHERE id=$1`, trial.ID)
	e.exec(`UPDATE candidate_match_indexes SET daily_cap = 2, weekly_cap = 5 WHERE candidate_id = 'prof_trial'`)
	e.exec(`UPDATE candidate_profiles SET current_period_end = now() - interval '1 minute' WHERE id=$1`, c.ID)

	n, err := e.repo.FinalizeExpiredCancellations(e.ctx, 10)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
	got := e.row(c.ID)
	require.Equal(t, domain.SubscriptionCancelled, got.Subscription)
	require.Empty(t, got.PlanID)
	require.False(t, got.CancelAtPeriodEnd)
	require.Equal(t, []int{1, 3}, func() []int { d, w := e.caps("prof_optout"); return []int{d, w} }())
	require.Equal(t, domain.SubscriptionFree, e.row(trial.ID).Subscription)
	require.Equal(t, []int{1, 3}, func() []int { d, w := e.caps("prof_trial"); return []int{d, w} }())

	// limit is honoured.
	for _, p := range []string{"prof_l1", "prof_l2", "prof_l3"} {
		x := e.seed(p)
		e.exec(`UPDATE candidate_profiles SET subscription='paid', current_period_end = now() - interval '1 minute' WHERE id=$1`, x.ID)
	}
	n, err = e.repo.FinalizeExpiredPaidAccess(e.ctx, 2)
	require.NoError(t, err)
	require.EqualValues(t, 2, n)
}

// A paid row whose subscription_id is NULL (raw-SQL or legacy rows) can
// still be granted a pass.
func TestActivateSubscription_NullSubscriptionID(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_null")
	e.exec(`UPDATE candidate_profiles SET subscription='paid', subscription_id=NULL WHERE id=$1`, c.ID)
	changed, err := e.repo.ActivateSubscription(e.ctx, c.ID, "chk_n", "starter")
	require.NoError(t, err)
	require.True(t, changed)
}

// ClaimDigest stamps last_digest_at before the send, once per gap, even for
// concurrent runs; ReleaseDigest restores the previous value after a failed
// send unless a later claim replaced it.
func TestClaimDigest_OncePerGapAndRelease(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_digest")
	at := time.Now().UTC().Add(123 * time.Nanosecond) // sub-microsecond on purpose

	var wins int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := e.repo.ClaimDigest(e.ctx, c.ID, at, 20*time.Hour)
			if err == nil && ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1, wins, "one claim per gap across concurrent runs")
	require.NotNil(t, e.row(c.ID).LastDigestAt)

	_, ok, err := e.repo.ClaimDigest(e.ctx, c.ID, at.Add(time.Hour), 20*time.Hour)
	require.NoError(t, err)
	require.False(t, ok, "within the gap")

	later := at.Add(21 * time.Hour)
	prev, ok, err := e.repo.ClaimDigest(e.ctx, c.ID, later, 20*time.Hour)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, prev)
	require.WithinDuration(t, at, *prev, time.Microsecond)

	// The send failed: release restores the previous stamp.
	require.NoError(t, e.repo.ReleaseDigest(e.ctx, c.ID, later, prev))
	require.WithinDuration(t, at, *e.row(c.ID).LastDigestAt, time.Microsecond)

	// A stale release (a newer claim replaced it) changes nothing.
	_, ok, err = e.repo.ClaimDigest(e.ctx, c.ID, later, 20*time.Hour)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, e.repo.ReleaseDigest(e.ctx, c.ID, at, nil))
	require.WithinDuration(t, later, *e.row(c.ID).LastDigestAt, time.Microsecond)

	_, ok, err = e.repo.ClaimDigest(e.ctx, "missing", at, time.Hour)
	require.NoError(t, err)
	require.False(t, ok)
}

// The occupation answers of the simple onboarding are written with it;
// a resubmit without them keeps what was stored.
func TestSaveOnboarding_WorkDetails(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_rider")
	require.Empty(t, e.row(c.ID).WorkDetails, "a new row has no occupation answers")

	first := e.row(c.ID)
	first.TargetJobTitle = "Motorbike rider"
	first.PreferredCountries = "KE"
	first.WorkDetails = domain.WorkDetails{domain.WorkDrivingLicence: "yes", domain.WorkYears: domain.WorkYearsThreeToFive}
	first.YearsExperience = 3
	require.NoError(t, e.repo.SaveOnboarding(e.ctx, first))

	got := e.row(c.ID)
	require.Equal(t, domain.WorkDetails{"driving_licence": "yes", "years": "3to5"}, got.WorkDetails)
	require.Equal(t, 3, got.YearsExperience)

	again := e.row(c.ID)
	again.WorkDetails = nil
	again.YearsExperience = 0
	require.NoError(t, e.repo.SaveOnboarding(e.ctx, again))
	got = e.row(c.ID)
	require.Equal(t, domain.WorkDetails{"driving_licence": "yes", "years": "3to5"}, got.WorkDetails,
		"a resubmit without answers keeps them")
	require.Equal(t, 3, got.YearsExperience)
}

// ClaimCVNudge lets one claim through per 30 days, even for concurrent runs,
// without touching updated_at (the "CV last updated" signal); ReleaseCVNudge
// restores the previous stamp after a failed send; ListCVNudgeDue leaves out
// the recently nudged.
func TestClaimCVNudge_OncePerGapAndRelease(t *testing.T) {
	e := newPassEnv(t)
	c := e.seed("prof_nudge")
	old := time.Now().UTC().Add(-90 * 24 * time.Hour)
	e.exec(`UPDATE candidate_profiles SET updated_at=$2, status=$3 WHERE id=$1`, c.ID, old, domain.CandidateActive)
	const gap = 30 * 24 * time.Hour
	at := time.Now().UTC().Add(123 * time.Nanosecond)

	due, err := e.repo.ListCVNudgeDue(e.ctx, at.Add(-60*24*time.Hour), at.Add(-gap), 10)
	require.NoError(t, err)
	require.Len(t, due, 1)

	var wins int
	var mu sync.Mutex
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := e.repo.ClaimCVNudge(e.ctx, c.ID, at, gap)
			if err == nil && ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1, wins, "one nudge per gap across concurrent runs")
	row := e.row(c.ID)
	require.NotNil(t, row.CVNudgedAt)
	require.WithinDuration(t, old, row.UpdatedAt, time.Second, "the claim must not make the CV look updated")

	due, err = e.repo.ListCVNudgeDue(e.ctx, at.Add(-60*24*time.Hour), at.Add(-gap), 10)
	require.NoError(t, err)
	require.Empty(t, due, "a nudged seeker is not listed again within the gap")

	_, ok, err := e.repo.ClaimCVNudge(e.ctx, c.ID, at.Add(29*24*time.Hour), gap)
	require.NoError(t, err)
	require.False(t, ok, "within 30 days")

	later := at.Add(31 * 24 * time.Hour)
	prev, ok, err := e.repo.ClaimCVNudge(e.ctx, c.ID, later, gap)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, prev)
	require.WithinDuration(t, at, *prev, time.Microsecond)

	require.NoError(t, e.repo.ReleaseCVNudge(e.ctx, c.ID, later, prev))
	require.WithinDuration(t, at, *e.row(c.ID).CVNudgedAt, time.Microsecond)

	_, ok, err = e.repo.ClaimCVNudge(e.ctx, "missing", at, gap)
	require.NoError(t, err)
	require.False(t, ok)
}

// Concurrent expiry sweeps claim each ended pass once: conditional updates
// recheck the ended predicate at commit time instead of a row lock.
func TestFinalizeExpired_ConcurrentSweepsClaimEachRowOnce(t *testing.T) {
	e := newPassEnv(t)
	for i := 0; i < 20; i++ {
		e.exec(`INSERT INTO candidate_profiles (id, profile_id, status, subscription, current_period_end, cancel_at_period_end)
			VALUES ($1, $2, 'active', 'paid', now() - interval '1 minute', false)`,
			fmt.Sprintf("exp_%02d", i), fmt.Sprintf("p_exp_%02d", i))
	}
	const workers = 4
	results := make(chan int64, workers)
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := e.repo.FinalizeExpiredCancellations(e.ctx, 7)
			results <- n
			errs <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	var total int64
	for n := range results {
		total += n
	}
	require.EqualValues(t, 20, total, "each expired pass is finalized once")
	var free int64
	require.NoError(t, e.db.QueryRowContext(e.ctx,
		`SELECT count(*) FROM candidate_profiles WHERE id LIKE 'exp_%' AND subscription = 'free'`).Scan(&free))
	require.EqualValues(t, 20, free)
}
