// Package repository: CrawlRunRepository persists crawl_runs — the durable
// state machine that makes crawling resumable and bounded. One active run per
// source is enforced by the partial unique index idx_crawl_runs_active
// (declared on domain.CrawlRun); a
// per-source lease (owner + lease_expires_at) serialises the consumers driving
// a run's slices, and the watchdog reclaims runs whose lease lapsed.
package repository

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// CrawlRunRepository is the data-access seam for crawl_runs. All mutations read
// and write the primary (DB(ctx,false)) — these are read-modify-write claims
// where replica lag would miss a just-written row.
type CrawlRunRepository struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewCrawlRunRepository wires the repo with the standard pool factory shape.
func NewCrawlRunRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) *CrawlRunRepository {
	return &CrawlRunRepository{db: db}
}

// GetByID returns the run or (nil, nil) when absent.
func (r *CrawlRunRepository) GetByID(ctx context.Context, id string) (*domain.CrawlRun, error) {
	var run domain.CrawlRun
	err := r.db(ctx, false).Where("id = ?", id).First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &run, nil
}

// GetActiveBySource returns the running/paused run for a source, or nil.
func (r *CrawlRunRepository) GetActiveBySource(ctx context.Context, sourceID string) (*domain.CrawlRun, error) {
	var run domain.CrawlRun
	err := r.db(ctx, false).
		Where("source_id = ? AND status IN ?", sourceID, domain.ActiveCrawlRunStatuses).
		First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &run, nil
}

// StartRun begins a fresh full-pass for a source on a scheduled tick. It returns
// (run, started=true) when it created and now owns a fresh run, or
// (existingRun, started=false) when an active run already exists — the caller
// must then drop the scheduled delivery (single-flight: one pass per source).
//
// The race is resolved by the DB: two concurrent ticks both attempt the insert;
// the partial unique index lets exactly one win, the loser falls back to the
// existing active row.
func (r *CrawlRunRepository) StartRun(
	ctx context.Context, sourceID string, scheduledAt time.Time, owner string, leaseTTL time.Duration,
) (*domain.CrawlRun, bool, error) {
	now := time.Now().UTC()
	if scheduledAt.IsZero() {
		scheduledAt = now
	}
	lease := now.Add(leaseTTL)
	run := &domain.CrawlRun{
		SourceID:       sourceID,
		Status:         domain.CrawlRunRunning,
		Owner:          owner,
		LeaseExpiresAt: &lease,
		ScheduledAt:    scheduledAt,
		StartedAt:      now,
		LastProgressAt: now,
	}
	// ON CONFLICT DO NOTHING against the partial unique index: a no-op insert
	// when an active run already exists. RowsAffected==0 → an active run is
	// in flight; load and return it.
	res := r.db(ctx, false).Clauses(clause.OnConflict{DoNothing: true}).Create(run)
	if res.Error != nil {
		return nil, false, res.Error
	}
	if res.RowsAffected == 1 {
		return run, true, nil
	}
	existing, err := r.GetActiveBySource(ctx, sourceID)
	if err != nil {
		return nil, false, err
	}
	return existing, false, nil
}

// ErrRunLeaseLost means the caller no longer owns the run's lease: it lapsed
// and another worker (or the watchdog) took the run over. The caller must stop
// driving the run; its writes were not applied.
var ErrRunLeaseLost = errors.New("crawl run: lease lost to another owner")

// activeOwnedBy scopes a run mutation to the lease owner: every write a slice
// makes is a compare-and-swap on the owner, so a worker whose lease was taken
// over (a paused or partitioned pod coming back) cannot clobber the cursor.
func (r *CrawlRunRepository) activeOwnedBy(ctx context.Context, id, owner string) *gorm.DB {
	return r.db(ctx, false).Model(&domain.CrawlRun{}).
		Where("id = ? AND owner = ? AND status IN ?", id, owner, domain.ActiveCrawlRunStatuses)
}

func fenced(op string, res *gorm.DB) error {
	if res.Error != nil {
		return fmt.Errorf("crawl run %s: %w", op, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrRunLeaseLost
	}
	return nil
}

// Claim takes the lease on a run for a continuation slice. It is a
// compare-and-swap on owner + lease_expires_at: it succeeds only when the run is
// active and the lease is free (unowned), already ours, or expired — so of
// several consumers handling the same continuation exactly one wins. Taking a
// lapsed lease over from another owner (its pod died mid-slice) counts as an
// attempt, which feeds the stuck backstop. Returns the fresh run state (cursor
// included, to resume from) and whether the claim was granted.
func (r *CrawlRunRepository) Claim(
	ctx context.Context, id, owner string, leaseTTL time.Duration,
) (*domain.CrawlRun, bool, error) {
	now := time.Now().UTC()
	res := r.db(ctx, false).
		Model(&domain.CrawlRun{}).
		Where("id = ? AND status IN ? AND (owner = '' OR owner IS NULL OR owner = ? OR lease_expires_at IS NULL OR lease_expires_at < ?)",
			id, domain.ActiveCrawlRunStatuses, owner, now).
		Updates(map[string]any{
			"attempt":          gorm.Expr("CASE WHEN COALESCE(owner, '') NOT IN ('', ?) THEN attempt + 1 ELSE attempt END", owner),
			"owner":            owner,
			"lease_expires_at": now.Add(leaseTTL),
			"status":           domain.CrawlRunRunning,
			"updated_at":       now,
		})
	if res.Error != nil {
		return nil, false, res.Error
	}
	if res.RowsAffected == 0 {
		return nil, false, nil
	}
	run, err := r.GetByID(ctx, id)
	return run, run != nil, err
}

// Progress persists per-page state and renews the lease so an actively-running
// slice is never reclaimed by the watchdog. A cursor that advanced is
// progress and resets attempt: only slices (or owners) that die or fail
// before advancing accumulate toward the stuck ceiling. Counters are accumulated in
// the handler and flushed at slice end (Yield/Complete), not per page.
// Returns ErrRunLeaseLost when owner no longer holds the run.
func (r *CrawlRunRepository) Progress(
	ctx context.Context, id, owner string, cursor json.RawMessage, pageIdx int, lastURL string, leaseTTL time.Duration,
) error {
	now := time.Now().UTC()
	updates := map[string]any{
		"cursor":   datatypesOrNil(cursor),
		"page_idx": pageIdx,
		// Only a cursor that moved is progress (compared as jsonb): a slice
		// that keeps re-reading one position must reach the stuck ceiling.
		"attempt":          gorm.Expr("CASE WHEN cursor IS DISTINCT FROM ?::jsonb THEN 0 ELSE attempt END", datatypesOrNil(cursor)),
		"last_progress_at": now,
		"lease_expires_at": now.Add(leaseTTL),
		"updated_at":       now,
	}
	if lastURL != "" {
		updates["last_url"] = lastURL
	}
	return fenced("progress", r.activeOwnedBy(ctx, id, owner).Updates(updates))
}

// Yield ends a slice with pages still remaining: persist the cursor, count the
// slice, accumulate the slice's job tallies, and release the lease while leaving
// the run running. lease_expires_at is stamped now+leaseTTL as a debounce window
// so the watchdog won't re-emit before the in-flight continuation is consumed.
//
// failed reports a slice that ended on an error: it counts as an attempt. A
// clean slice resets the count (as does every persisted page), so attempt is
// the number of consecutive failed slices or lost owners without progress and
// a long healthy run never reaches the ceiling.
func (r *CrawlRunRepository) Yield(
	ctx context.Context, id, owner string, failed bool, cursor json.RawMessage, pageIdx int, lastURL string,
	leaseTTL time.Duration, dFound, dEmitted, dRejected int,
) error {
	now := time.Now().UTC()
	attempt := gorm.Expr("0")
	if failed {
		attempt = gorm.Expr("attempt + 1")
	}
	updates := map[string]any{
		"cursor":           datatypesOrNil(cursor),
		"page_idx":         pageIdx,
		"status":           domain.CrawlRunRunning,
		"owner":            "",
		"lease_expires_at": now.Add(leaseTTL),
		"slice_count":      gorm.Expr("slice_count + 1"),
		"attempt":          attempt,
		"jobs_found":       gorm.Expr("jobs_found + ?", dFound),
		"jobs_emitted":     gorm.Expr("jobs_emitted + ?", dEmitted),
		"jobs_rejected":    gorm.Expr("jobs_rejected + ?", dRejected),
		"last_progress_at": now,
		"updated_at":       now,
	}
	if lastURL != "" {
		updates["last_url"] = lastURL
	}
	return fenced("yield", r.activeOwnedBy(ctx, id, owner).Updates(updates))
}

// YieldRateLimited releases a run whose host rate-limited the crawler (HTTP
// 429), like Yield, but leaves attempt and last_progress_at as they are: a
// back-off is neither a failed attempt nor progress, so a host that keeps
// answering 429 neither resets the stuck ceiling nor looks alive. leaseTTL
// is the back-off before the watchdog re-drives the run.
func (r *CrawlRunRepository) YieldRateLimited(
	ctx context.Context, id, owner string, cursor json.RawMessage, pageIdx int, lastURL string,
	leaseTTL time.Duration, dFound, dEmitted, dRejected int,
) error {
	now := time.Now().UTC()
	updates := map[string]any{
		"cursor":           datatypesOrNil(cursor),
		"page_idx":         pageIdx,
		"status":           domain.CrawlRunRunning,
		"owner":            "",
		"lease_expires_at": now.Add(leaseTTL),
		"slice_count":      gorm.Expr("slice_count + 1"),
		"jobs_found":       gorm.Expr("jobs_found + ?", dFound),
		"jobs_emitted":     gorm.Expr("jobs_emitted + ?", dEmitted),
		"jobs_rejected":    gorm.Expr("jobs_rejected + ?", dRejected),
		"updated_at":       now,
	}
	if lastURL != "" {
		updates["last_url"] = lastURL
	}
	return fenced("yield (rate-limited)", r.activeOwnedBy(ctx, id, owner).Updates(updates))
}

// Complete marks a run finished (the iterator reached the end of the board),
// releasing the lease so the next scheduled tick can begin a fresh pass.
// truncated is why the pass did not cover the whole board, or "" when it did.
// Returns ErrRunLeaseLost when owner no longer holds the run.
func (r *CrawlRunRepository) Complete(
	ctx context.Context, id, owner string, cursor json.RawMessage, pageIdx int, lastURL string,
	dFound, dEmitted, dRejected int, truncated string,
) error {
	now := time.Now().UTC()
	updates := map[string]any{
		"cursor":           datatypesOrNil(cursor),
		"page_idx":         pageIdx,
		"status":           domain.CrawlRunCompleted,
		"truncated":        truncated,
		"owner":            "",
		"lease_expires_at": nil,
		"completed_at":     now,
		"slice_count":      gorm.Expr("slice_count + 1"),
		"jobs_found":       gorm.Expr("jobs_found + ?", dFound),
		"jobs_emitted":     gorm.Expr("jobs_emitted + ?", dEmitted),
		"jobs_rejected":    gorm.Expr("jobs_rejected + ?", dRejected),
		"last_progress_at": now,
		"updated_at":       now,
	}
	if lastURL != "" {
		updates["last_url"] = lastURL
	}
	return fenced("complete", r.activeOwnedBy(ctx, id, owner).Updates(updates))
}

// MarkFiltered records that the run skipped entries unchanged since the
// last crawl (domain.CrawlRun.Filtered). Returns ErrRunLeaseLost when owner
// no longer holds the run.
func (r *CrawlRunRepository) MarkFiltered(ctx context.Context, id, owner string) error {
	return fenced("mark filtered", r.activeOwnedBy(ctx, id, owner).Updates(map[string]any{"filtered": true}))
}

// Fail marks a run terminally failed and releases the lease (leaving the source
// free to start a fresh pass on its next scheduled tick). Returns
// ErrRunLeaseLost when owner no longer holds the run.
func (r *CrawlRunRepository) Fail(ctx context.Context, id, owner, code, message string, dFound, dEmitted, dRejected int) error {
	return fenced("fail", r.activeOwnedBy(ctx, id, owner).Updates(failUpdates(code, message, dFound, dEmitted, dRejected)))
}

// ForceFail fails an active run whoever owns it: the operator reset that
// frees a wedged source's single-flight slot. The owner, if still alive, loses
// its lease and stops at its next write.
func (r *CrawlRunRepository) ForceFail(ctx context.Context, id, code, message string) error {
	if err := r.db(ctx, false).Model(&domain.CrawlRun{}).
		Where("id = ? AND status IN ?", id, domain.ActiveCrawlRunStatuses).
		Updates(failUpdates(code, message, 0, 0, 0)).Error; err != nil {
		return fmt.Errorf("crawl run force fail: %w", err)
	}
	return nil
}

func failUpdates(code, message string, dFound, dEmitted, dRejected int) map[string]any {
	now := time.Now().UTC()
	return map[string]any{
		"status":           domain.CrawlRunFailed,
		"owner":            "",
		"lease_expires_at": nil,
		"error_code":       code,
		"error_message":    message,
		"slice_count":      gorm.Expr("slice_count + 1"),
		"jobs_found":       gorm.Expr("jobs_found + ?", dFound),
		"jobs_emitted":     gorm.Expr("jobs_emitted + ?", dEmitted),
		"jobs_rejected":    gorm.Expr("jobs_rejected + ?", dRejected),
		"last_progress_at": now,
		"updated_at":       now,
	}
}

// stillLapsed is the watchdog's compare-and-swap guard: the run is still
// active, still held by the owner observed in FindResumable, and its lease is
// still expired. A live owner that renewed its lease (Progress), or a worker
// that claimed the run, since the observation makes it fail.
func (r *CrawlRunRepository) stillLapsed(ctx context.Context, run *domain.CrawlRun, now time.Time) *gorm.DB {
	return r.db(ctx, false).Model(&domain.CrawlRun{}).
		Where("id = ? AND status IN ? AND COALESCE(owner, '') = ? AND (lease_expires_at IS NULL OR lease_expires_at < ?)",
			run.ID, domain.ActiveCrawlRunStatuses, run.Owner, now)
}

// Reclaim takes a lapsed run away from its (dead) owner so a live worker can
// resume it: the owner is cleared and the lease pushed forward as a debounce
// window, so the next sweep does not re-drive the run before the continuation
// the watchdog emits is consumed; that continuation's Claim (any owner)
// succeeds because the run is unowned. Losing an owner counts as an attempt.
// Returns false when the run changed since it was observed (renewed, claimed,
// closed): the watchdog must then leave it alone.
func (r *CrawlRunRepository) Reclaim(ctx context.Context, run *domain.CrawlRun, leaseTTL time.Duration) (bool, error) {
	if run == nil {
		return false, nil
	}
	now := time.Now().UTC()
	res := r.stillLapsed(ctx, run, now).Updates(map[string]any{
		"attempt":          gorm.Expr("CASE WHEN COALESCE(owner, '') <> '' THEN attempt + 1 ELSE attempt END"),
		"owner":            "",
		"lease_expires_at": now.Add(leaseTTL),
		"updated_at":       now,
	})
	if res.Error != nil {
		return false, fmt.Errorf("crawl run reclaim: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

// FailLapsed terminally fails a run the watchdog observed as lapsed (the stuck
// backstop), with the same compare-and-swap guard as Reclaim.
func (r *CrawlRunRepository) FailLapsed(ctx context.Context, run *domain.CrawlRun, code, message string) (bool, error) {
	if run == nil {
		return false, nil
	}
	res := r.stillLapsed(ctx, run, time.Now().UTC()).Updates(failUpdates(code, message, 0, 0, 0))
	if res.Error != nil {
		return false, fmt.Errorf("crawl run fail lapsed: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

// ListRuns returns recent runs, newest-updated first, optionally filtered to a
// source. Powers the /admin/crawl-runs operator surface.
func (r *CrawlRunRepository) ListRuns(ctx context.Context, sourceID string, limit int) ([]*domain.CrawlRun, error) {
	if limit <= 0 {
		limit = 100
	}
	q := r.db(ctx, true).Order("updated_at DESC").Limit(limit)
	if sourceID != "" {
		q = q.Where("source_id = ?", sourceID)
	}
	var runs []*domain.CrawlRun
	if err := q.Find(&runs).Error; err != nil {
		return nil, err
	}
	return runs, nil
}

// FindResumable returns active runs whose lease has lapsed (a crashed owner, a
// lost continuation, or a backpressure-deferred yield past its debounce). The
// watchdog re-drives these. Actively-leased runs (lease in the future) are
// skipped. Ordered oldest-progress-first so the most starved runs go first.
func (r *CrawlRunRepository) FindResumable(ctx context.Context, limit int) ([]*domain.CrawlRun, error) {
	now := time.Now().UTC()
	var runs []*domain.CrawlRun
	err := r.db(ctx, true).
		Where("status IN ? AND (lease_expires_at IS NULL OR lease_expires_at < ?)",
			domain.ActiveCrawlRunStatuses, now).
		Order("last_progress_at ASC").
		Limit(limit).
		Find(&runs).Error
	if err != nil {
		return nil, err
	}
	return runs, nil
}

// datatypesOrNil keeps an empty cursor out of the column as SQL NULL rather than
// writing an invalid empty jsonb value.
func datatypesOrNil(cursor json.RawMessage) any {
	if len(cursor) == 0 {
		return nil
	}
	return cursor
}
