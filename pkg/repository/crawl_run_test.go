//go:build integration

package repository_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
)

func setupCrawlRunDB(t *testing.T) (*repository.CrawlRunRepository, *gorm.DB, context.Context) {
	t.Helper()
	ctx := context.Background()
	sqlDB := testhelpers.PostgresContainerNoMigrate(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: sqlDB}), &gorm.Config{})
	require.NoError(t, err)
	// As in production, AutoMigrate builds crawl_runs from the model, with the
	// partial unique index (one active run per source).
	require.NoError(t, g.AutoMigrate(&domain.CrawlRun{}))
	repo := repository.NewCrawlRunRepository(func(_ context.Context, _ bool) *gorm.DB { return g })
	return repo, g, ctx
}

// ageLease forces a run's lease into the past to simulate a crashed owner.
func ageLease(t *testing.T, g *gorm.DB, id string) {
	t.Helper()
	require.NoError(t, g.Exec(
		`UPDATE crawl_runs SET lease_expires_at = now() - interval '1 hour' WHERE id = ?`, id).Error)
}

func TestCrawlRun_StartRun_SingleFlight(t *testing.T) {
	repo, _, ctx := setupCrawlRunDB(t)
	ttl := 5 * time.Minute

	run, started, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "owner-A", ttl)
	require.NoError(t, err)
	require.True(t, started)
	require.NotNil(t, run)
	assert.Equal(t, domain.CrawlRunRunning, run.Status)
	assert.Equal(t, "owner-A", run.Owner)

	// A second tick while the run is active is a no-op; it returns the existing
	// run and started=false so the caller drops the duplicate.
	again, started2, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "owner-B", ttl)
	require.NoError(t, err)
	assert.False(t, started2)
	require.NotNil(t, again)
	assert.Equal(t, run.ID, again.ID)

	// A different source is unaffected.
	other, started3, err := repo.StartRun(ctx, "src-2", time.Now().UTC(), "owner-A", ttl)
	require.NoError(t, err)
	assert.True(t, started3)
	assert.NotEqual(t, run.ID, other.ID)
}

func TestCrawlRun_Claim_Contention(t *testing.T) {
	repo, g, ctx := setupCrawlRunDB(t)
	ttl := 5 * time.Minute

	run, _, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "owner-A", ttl)
	require.NoError(t, err)

	// owner-B cannot claim while owner-A holds a live lease.
	_, ok, err := repo.Claim(ctx, run.ID, "owner-B", ttl)
	require.NoError(t, err)
	assert.False(t, ok)

	// The lease owner may re-claim (renew).
	_, ok, err = repo.Claim(ctx, run.ID, "owner-A", ttl)
	require.NoError(t, err)
	assert.True(t, ok)

	// After the lease lapses, owner-B wins.
	ageLease(t, g, run.ID)
	claimed, ok, err := repo.Claim(ctx, run.ID, "owner-B", ttl)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "owner-B", claimed.Owner)
}

func TestCrawlRun_Lifecycle(t *testing.T) {
	repo, _, ctx := setupCrawlRunDB(t)
	ttl := 5 * time.Minute

	run, _, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "owner-A", ttl)
	require.NoError(t, err)

	// Per-page progress persists the cursor and renews the lease.
	cur := json.RawMessage(`{"page":3}`)
	require.NoError(t, repo.Progress(ctx, run.ID, "owner-A", cur, 3, "https://x.io/p3", ttl))
	got, err := repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, 3, got.PageIdx)
	assert.JSONEq(t, `{"page":3}`, string(got.Cursor))

	// Yield ends a slice with pages remaining: counts the slice, accrues tallies,
	// releases the lease but keeps the run active (so a second tick still drops).
	require.NoError(t, repo.Yield(ctx, run.ID, "owner-A", false, json.RawMessage(`{"page":4}`), 4, "", ttl, 10, 8, 2))
	got, err = repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.CrawlRunRunning, got.Status)
	assert.Equal(t, "", got.Owner)
	assert.Equal(t, 1, got.SliceCount)
	assert.Equal(t, 10, got.JobsFound)
	assert.Equal(t, 8, got.JobsEmitted)
	assert.Equal(t, 2, got.JobsRejected)

	_, started, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "owner-A", ttl)
	require.NoError(t, err)
	assert.False(t, started, "run still active after Yield")

	// Complete frees the source for a fresh pass. The yielded run is claimed
	// first: every write is fenced on the lease owner.
	_, ok, err := repo.Claim(ctx, run.ID, "owner-A", ttl)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, repo.Complete(ctx, run.ID, "owner-A", json.RawMessage(`{"page":5}`), 5, "", 5, 5, 0, ""))
	got, err = repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.CrawlRunCompleted, got.Status)
	require.NotNil(t, got.CompletedAt)
	assert.Equal(t, 2, got.SliceCount)
	assert.Equal(t, 15, got.JobsFound)

	_, started, err = repo.StartRun(ctx, "src-1", time.Now().UTC(), "owner-A", ttl)
	require.NoError(t, err)
	assert.True(t, started, "completed run frees the source")
}

func TestCrawlRun_Fail_FreesSource(t *testing.T) {
	repo, _, ctx := setupCrawlRunDB(t)
	ttl := 5 * time.Minute

	run, _, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "owner-A", ttl)
	require.NoError(t, err)
	require.NoError(t, repo.Fail(ctx, run.ID, "owner-A", "stuck", "exceeded attempts", 0, 0, 0))

	got, err := repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.CrawlRunFailed, got.Status)
	assert.Equal(t, "stuck", got.ErrorCode)

	_, started, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "owner-A", ttl)
	require.NoError(t, err)
	assert.True(t, started, "failed run frees the source")
}

func TestCrawlRun_FindResumable(t *testing.T) {
	repo, g, ctx := setupCrawlRunDB(t)
	ttl := 5 * time.Minute

	// Actively-leased run — must NOT be resumable.
	live, _, err := repo.StartRun(ctx, "src-live", time.Now().UTC(), "owner-A", ttl)
	require.NoError(t, err)

	// Crashed run — lease in the past — must be resumable.
	dead, _, err := repo.StartRun(ctx, "src-dead", time.Now().UTC(), "owner-B", ttl)
	require.NoError(t, err)
	ageLease(t, g, dead.ID)

	resumable, err := repo.FindResumable(ctx, 100)
	require.NoError(t, err)
	ids := map[string]bool{}
	for _, r := range resumable {
		ids[r.ID] = true
	}
	assert.True(t, ids[dead.ID], "lease-expired run is resumable")
	assert.False(t, ids[live.ID], "actively-leased run is not resumable")

	// Reclaim (watchdog) releases the dead owner and pushes the lease forward,
	// so the run is debounced out of the resumable set until the new lease lapses.
	var deadRun *domain.CrawlRun
	for _, r := range resumable {
		if r.ID == dead.ID {
			deadRun = r
		}
	}
	ok, err := repo.Reclaim(ctx, deadRun, ttl)
	require.NoError(t, err)
	require.True(t, ok)
	after, err := repo.FindResumable(ctx, 100)
	require.NoError(t, err)
	for _, r := range after {
		assert.NotEqual(t, dead.ID, r.ID, "reclaimed run is debounced out of the resumable set")
	}
}

func TestCrawlRun_ListRuns(t *testing.T) {
	repo, _, ctx := setupCrawlRunDB(t)
	ttl := 5 * time.Minute
	_, _, err := repo.StartRun(ctx, "src-a", time.Now().UTC(), "o", ttl)
	require.NoError(t, err)
	_, _, err = repo.StartRun(ctx, "src-b", time.Now().UTC(), "o", ttl)
	require.NoError(t, err)

	all, err := repo.ListRuns(ctx, "", 100)
	require.NoError(t, err)
	assert.Len(t, all, 2)

	justA, err := repo.ListRuns(ctx, "src-a", 100)
	require.NoError(t, err)
	require.Len(t, justA, 1)
	assert.Equal(t, "src-a", justA[0].SourceID)
}

// F27: the owner pod dies mid-run (its lease lapses). The watchdog must hand
// the run to a live worker, which resumes from the persisted cursor; exactly
// one of several competing workers wins, and the dead owner can no longer
// write once it has lost the lease.
func TestCrawlRun_DeadOwner_LiveWorkerResumesExactlyOnce(t *testing.T) {
	repo, g, ctx := setupCrawlRunDB(t)
	ttl := 5 * time.Minute

	run, _, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "pod-dead", ttl)
	require.NoError(t, err)
	require.NoError(t, repo.Progress(ctx, run.ID, "pod-dead", json.RawMessage(`{"page":7}`), 7, "https://x.io/p7", ttl))

	// The pod is killed: nothing renews its lease, which lapses.
	ageLease(t, g, run.ID)

	resumable, err := repo.FindResumable(ctx, 10)
	require.NoError(t, err)
	require.Len(t, resumable, 1)
	lapsed := resumable[0]
	assert.Equal(t, "pod-dead", lapsed.Owner)

	// Watchdog sweep: compare-and-swap the dead owner out of the lapsed lease.
	ok, err := repo.Reclaim(ctx, lapsed, ttl)
	require.NoError(t, err)
	require.True(t, ok, "a lapsed lease is reclaimable")
	// A second sweep holding the same stale observation loses the CAS.
	ok, err = repo.Reclaim(ctx, lapsed, ttl)
	require.NoError(t, err)
	require.False(t, ok, "the CAS fails once the lease was taken over")

	got, err := repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Empty(t, got.Owner, "the dead owner is released")
	assert.Equal(t, 1, got.Attempt, "losing an owner counts as an attempt (stuck backstop)")

	// The re-driven continuation is delivered to several live workers at once
	// (redelivery, two pods). Exactly one claims the run.
	const workers = 8
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		winners []*domain.CrawlRun
		owners  []string
	)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(owner string) {
			defer wg.Done()
			claimed, ok, cErr := repo.Claim(ctx, run.ID, owner, ttl)
			assert.NoError(t, cErr)
			if ok {
				mu.Lock()
				winners = append(winners, claimed)
				owners = append(owners, owner)
				mu.Unlock()
			}
		}(fmt.Sprintf("pod-live-%d", i))
	}
	wg.Wait()
	require.Len(t, winners, 1, "exactly one live worker resumes the run")
	resumed := winners[0]
	assert.Equal(t, owners[0], resumed.Owner)
	assert.JSONEq(t, `{"page":7}`, string(resumed.Cursor), "resumes from the persisted cursor")
	assert.Equal(t, 7, resumed.PageIdx)
	assert.Equal(t, domain.CrawlRunRunning, resumed.Status)

	// The dead owner wakes up (a zombie): every write it attempts is fenced.
	require.ErrorIs(t, repo.Progress(ctx, run.ID, "pod-dead", json.RawMessage(`{"page":99}`), 99, "", ttl), repository.ErrRunLeaseLost)
	require.ErrorIs(t, repo.Yield(ctx, run.ID, "pod-dead", false, json.RawMessage(`{"page":99}`), 99, "", ttl, 1, 1, 0), repository.ErrRunLeaseLost)
	require.ErrorIs(t, repo.Complete(ctx, run.ID, "pod-dead", json.RawMessage(`{"page":99}`), 99, "", 1, 1, 0, ""), repository.ErrRunLeaseLost)
	require.ErrorIs(t, repo.Fail(ctx, run.ID, "pod-dead", "x", "y", 0, 0, 0), repository.ErrRunLeaseLost)

	// The new owner drives the run to completion.
	require.NoError(t, repo.Progress(ctx, run.ID, resumed.Owner, json.RawMessage(`{"page":8}`), 8, "", ttl))
	require.NoError(t, repo.Complete(ctx, run.ID, resumed.Owner, json.RawMessage(`{"page":8}`), 8, "", 3, 3, 0, ""))
	got, err = repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, domain.CrawlRunCompleted, got.Status)
	assert.Equal(t, 8, got.PageIdx)
}

// A live owner renews its lease between the watchdog's read and its CAS: the
// watchdog must not steal the run.
func TestCrawlRun_Reclaim_DoesNotStealARenewedLease(t *testing.T) {
	repo, g, ctx := setupCrawlRunDB(t)
	ttl := 5 * time.Minute

	run, _, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "pod-slow", ttl)
	require.NoError(t, err)
	ageLease(t, g, run.ID)
	resumable, err := repo.FindResumable(ctx, 10)
	require.NoError(t, err)
	require.Len(t, resumable, 1)

	// The slow-but-alive owner persists a page (renewing its lease).
	require.NoError(t, repo.Progress(ctx, run.ID, "pod-slow", json.RawMessage(`{"page":1}`), 1, "", ttl))

	ok, err := repo.Reclaim(ctx, resumable[0], ttl)
	require.NoError(t, err)
	assert.False(t, ok)
	got, err := repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, "pod-slow", got.Owner)
	assert.Zero(t, got.Attempt)

	ok, err = repo.FailLapsed(ctx, resumable[0], "stuck", "x")
	require.NoError(t, err)
	assert.False(t, ok, "a renewed run is not failed as stuck either")
}

// Attempt counts consecutive slices that ended without progress (an error, a
// lost owner), so a long healthy run is never failed as stuck by a restart.
func TestCrawlRun_Attempt_CountsOnlyFailedSlices(t *testing.T) {
	repo, g, ctx := setupCrawlRunDB(t)
	ttl := 5 * time.Minute

	run, _, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "a", ttl)
	require.NoError(t, err)
	for i := 0; i < 10; i++ {
		_, ok, cErr := repo.Claim(ctx, run.ID, "a", ttl)
		require.NoError(t, cErr)
		require.True(t, ok)
		require.NoError(t, repo.Yield(ctx, run.ID, "a", false, json.RawMessage(`{}`), i, "", ttl, 0, 0, 0))
	}
	got, err := repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, 10, got.SliceCount)
	assert.Zero(t, got.Attempt, "productive slices do not count toward the stuck ceiling")

	_, ok, err := repo.Claim(ctx, run.ID, "a", ttl)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, repo.Yield(ctx, run.ID, "a", true, json.RawMessage(`{}`), 10, "", ttl, 0, 0, 0))
	got, err = repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, got.Attempt, "a failed slice counts")

	// A worker taking over a lapsed lease from another owner also counts.
	_, ok, err = repo.Claim(ctx, run.ID, "a", ttl)
	require.NoError(t, err)
	require.True(t, ok)
	ageLease(t, g, run.ID)
	_, ok, err = repo.Claim(ctx, run.ID, "b", ttl)
	require.NoError(t, err)
	require.True(t, ok)
	got, err = repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, 2, got.Attempt)
	assert.Equal(t, "b", got.Owner)

	// A persisted page that moved the cursor is progress: the count resets.
	require.NoError(t, repo.Progress(ctx, run.ID, "b", json.RawMessage(`{"page":11}`), 11, "", ttl))
	got, err = repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Zero(t, got.Attempt)
}

// H2: renewing the lease with an unchanged cursor is not progress. Only a
// cursor that actually advanced resets the stuck count, so a slice that keeps
// re-reading the same position reaches the ceiling.
func TestCrawlRun_Progress_OnlyAnAdvancedCursorResetsAttempt(t *testing.T) {
	repo, g, ctx := setupCrawlRunDB(t)
	ttl := 5 * time.Minute
	run, _, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "a", ttl)
	require.NoError(t, err)
	require.NoError(t, repo.Progress(ctx, run.ID, "a", json.RawMessage(`{"page":1}`), 1, "", ttl))
	require.NoError(t, g.Exec(`UPDATE crawl_runs SET attempt = 3 WHERE id = ?`, run.ID).Error)

	// Same position (key order differs: compared as JSON, not bytes).
	require.NoError(t, repo.Progress(ctx, run.ID, "a", json.RawMessage(`{ "page": 1 }`), 1, "", ttl))
	got, err := repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, 3, got.Attempt, "an unchanged cursor is not progress")

	require.NoError(t, repo.Progress(ctx, run.ID, "a", json.RawMessage(`{"page":2}`), 2, "", ttl))
	got, err = repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Zero(t, got.Attempt, "an advanced cursor is progress")
}

// A rate-limited yield releases the run for its back-off (lease) without
// resetting the attempt count or moving last_progress_at: a host that keeps
// answering 429 neither clears the stuck ceiling nor looks alive.
func TestCrawlRun_YieldRateLimitedKeepsAttemptAndProgress(t *testing.T) {
	repo, g, ctx := setupCrawlRunDB(t)
	ttl := 5 * time.Minute
	run, _, err := repo.StartRun(ctx, "src-1", time.Now().UTC(), "owner-A", ttl)
	require.NoError(t, err)
	past := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Microsecond)
	require.NoError(t, g.Exec(`UPDATE crawl_runs SET attempt = 3, last_progress_at = ? WHERE id = ?`, past, run.ID).Error)

	require.NoError(t, repo.YieldRateLimited(ctx, run.ID, "owner-A", json.RawMessage(`{"page":2}`), 2, "", 7*time.Minute, 0, 0, 0))
	got, err := repo.GetByID(ctx, run.ID)
	require.NoError(t, err)
	assert.Equal(t, 3, got.Attempt, "not reset")
	require.NotNil(t, got.LastProgressAt)
	assert.True(t, got.LastProgressAt.Equal(past), "no progress recorded")
	assert.Empty(t, got.Owner, "released")
	require.NotNil(t, got.LeaseExpiresAt)
	assert.WithinDuration(t, time.Now().Add(7*time.Minute), *got.LeaseExpiresAt, time.Minute, "the back-off is the lease")
	require.ErrorIs(t, repo.YieldRateLimited(ctx, run.ID, "owner-B", nil, 0, "", ttl, 0, 0, 0), repository.ErrRunLeaseLost, "fenced")
}
