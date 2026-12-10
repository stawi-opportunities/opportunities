package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/freshness"
)

// SourceRepository wraps GORM operations for the Source entity.
type SourceRepository struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewSourceRepository creates a new SourceRepository.
func NewSourceRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) *SourceRepository {
	return &SourceRepository{db: db}
}

// InsertIfAbsent inserts a source unless one with the same (type, base_url)
// already exists, soft-deleted rows included. An existing row is never
// changed: operator edits (name, kinds, priority, interval, status, a
// deletion) survive seed reloads and source re-discovery. It reports whether
// the row was inserted.
func (r *SourceRepository) InsertIfAbsent(ctx context.Context, s *domain.Source) (bool, error) {
	s.DiscoveryEvidence.Sanitize()
	res := r.db(ctx, false).Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "type"}, {Name: "base_url"}},
		DoNothing: true,
	}).Create(s)
	if res.Error != nil {
		return false, fmt.Errorf("insert source %s %s: %w", s.Type, s.BaseURL, res.Error)
	}
	return res.RowsAffected == 1, nil
}

// Create inserts a new source row. Unlike Upsert this returns an error on
// conflict — use it for operator-driven creation where a duplicate should
// surface rather than silently merge.
func (r *SourceRepository) Create(ctx context.Context, s *domain.Source) error {
	s.DiscoveryEvidence.Sanitize()
	return r.db(ctx, false).Create(s).Error
}

// Update applies a partial update to a source. The map is passed through
// to GORM's Updates so callers can update arbitrary subsets safely.
func (r *SourceRepository) Update(ctx context.Context, id string, fields map[string]any) error {
	if _, ok := fields["status"]; ok {
		fields = withStatusChange(fields)
	}
	return r.updateColumns(ctx, id, fields)
}

// updateColumns writes fields to one source row, encoding the jsonb and
// array columns (see encodeSourceColumns).
func (r *SourceRepository) updateColumns(ctx context.Context, id string, fields map[string]any) error {
	encoded, err := encodeSourceColumns(fields)
	if err != nil {
		return err
	}
	return r.db(ctx, false).Model(&domain.Source{}).Where("id = ?", id).Updates(encoded).Error
}

// HardDelete physically removes a source row. Use sparingly — prefer
// soft-delete (DisableSource) for operator-facing flows.
func (r *SourceRepository) HardDelete(ctx context.Context, id string) error {
	return r.db(ctx, false).Unscoped().Where("id = ?", id).Delete(&domain.Source{}).Error
}

// SaveVerificationReport persists the report and stamps LastVerifiedAt.
// Status transitions (Verifying → Verified/Rejected) are caller-driven so
// the verifier can compose the persisted state with auto-approve logic.
//
// A verification never changes a paused or disabled source's status (an
// operator stop, a paused board awaiting review, or a source stopped
// because its site opted out, is not undone by a check).
func (r *SourceRepository) SaveVerificationReport(ctx context.Context, id string, report *domain.VerificationReport, status domain.SourceStatus, at time.Time) error {
	src, err := r.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if src == nil {
		return nil
	}
	updates := map[string]any{
		"verification_report": report,
		"last_verified_at":    at,
		"status": gorm.Expr("CASE WHEN status IN (?, ?) THEN status ELSE ? END",
			domain.SourceDisabled, domain.SourcePaused, status),
	}
	return r.updateColumns(ctx, id, updates)
}

// SetStatus is a narrow helper for lifecycle transitions that touch only
// the status column.
func (r *SourceRepository) SetStatus(ctx context.Context, id string, status domain.SourceStatus) error {
	return r.db(ctx, false).Model(&domain.Source{}).Where("id = ?", id).
		Updates(withWaitCleared(map[string]any{"status": status})).Error
}

// withWaitCleared adds the reset of the waiting state (waiting_since,
// waiting_state) to a status change: a wait describes the crawls since the
// source last changed state, so after a pause, resume, stop or start the
// old wait (and its grace clock) never counts.
func withWaitCleared(fields map[string]any) map[string]any {
	fields["waiting_since"] = nil
	fields["waiting_state"] = ""
	return withStatusChange(fields)
}

// withStatusChange ends a seed retirement's hold on the source: the
// retirement marker in last_stopped_by ("seed-retire:<id>") is cleared by
// any later status change (an operator's enable, start, pause or stop, a
// health transition), so a source brought back and paused again for
// another reason is no longer treated as retired (its listings are kept,
// not drained). A change that sets last_stopped_by itself (a stop, the
// retirement) keeps its own value.
func withStatusChange(fields map[string]any) map[string]any {
	if _, ok := fields["last_stopped_by"]; !ok {
		fields["last_stopped_by"] = gorm.Expr("CASE WHEN last_stopped_by LIKE 'seed-retire:%' THEN '' ELSE last_stopped_by END")
	}
	return fields
}

// operatorStatus reports whether a transition into or out of st is an
// operator decision (pause, stop) rather than the crawler's own health
// bookkeeping (active and degraded).
func operatorStatus(st domain.SourceStatus) bool {
	return st != domain.SourceActive && st != domain.SourceDegraded
}

// TransitionStatus moves a source to `to` only if its current status is one
// of `from` (compare-and-set). Automatic transitions must use this so they
// never overwrite a concurrent operator decision such as a stop. Reports
// whether the row changed.
func (r *SourceRepository) TransitionStatus(ctx context.Context, id string, from []domain.SourceStatus, to domain.SourceStatus) (bool, error) {
	if len(from) == 0 {
		return false, nil
	}
	fields := map[string]any{"status": to}
	// Pausing, stopping or resuming clears the waiting state; the crawler's
	// own active/degraded moves keep it.
	clear := operatorStatus(to)
	for _, f := range from {
		if operatorStatus(f) {
			clear = true
		}
	}
	if clear {
		fields = withWaitCleared(fields)
	} else {
		fields = withStatusChange(fields)
	}
	res := r.db(ctx, false).Model(&domain.Source{}).
		Where("id = ? AND status IN ?", id, from).
		Updates(fields)
	return res.RowsAffected > 0, res.Error
}

// Approve flips a verified source to active. Records the operator and
// timestamp.
func (r *SourceRepository) Approve(ctx context.Context, id, operator string, at time.Time) error {
	// Compare-and-set: only a verified source is approved. Both callers
	// (operator approve, system auto-approve after verification) require
	// verified; the guard keeps a concurrent operator stop from being undone.
	return r.db(ctx, false).Model(&domain.Source{}).Where("id = ? AND status = ?", id, domain.SourceVerified).
		Updates(withReview(map[string]any{
			"status":      domain.SourceActive,
			"approved_at": at,
			"approved_by": operator,
			// Clear any stale rejection reason so the row reflects the
			// current decision unambiguously.
			"rejection_reason": "",
		}, domain.DiscoveryReviewAccepted)).Error
}

// ApproveDiscovered activates a paused source an automatic discovery
// proposed and records the operator. Compare-and-set on the pending review
// and the paused status: a source an operator already decided on (or
// stopped meanwhile) is left alone. Reports whether the row changed.
func (r *SourceRepository) ApproveDiscovered(ctx context.Context, id, operator string, at time.Time) (bool, error) {
	res := r.db(ctx, false).Model(&domain.Source{}).
		Where("id = ? AND status = ? AND discovery_review = ?", id, domain.SourcePaused, domain.DiscoveryReviewPending).
		Updates(withWaitCleared(map[string]any{
			"status":               domain.SourceActive,
			"discovery_review":     domain.DiscoveryReviewAccepted,
			"approved_at":          at,
			"approved_by":          operator,
			"rejection_reason":     "",
			"consecutive_failures": 0,
		}))
	return res.RowsAffected > 0, res.Error
}

// withReview moves a pending discovery review to `to` as part of an
// operator decision on the source; a source with no pending review keeps
// its review state.
func withReview(fields map[string]any, to domain.DiscoveryReview) map[string]any {
	fields["discovery_review"] = gorm.Expr("CASE WHEN discovery_review = ? THEN ? ELSE discovery_review END",
		domain.DiscoveryReviewPending, to)
	return fields
}

// Reject marks a source as rejected with a reason.
func (r *SourceRepository) Reject(ctx context.Context, id, reason string) error {
	return r.db(ctx, false).Model(&domain.Source{}).Where("id = ?", id).
		Updates(withReview(map[string]any{
			"status":           domain.SourceRejected,
			"rejection_reason": reason,
		}, domain.DiscoveryReviewDismissed)).Error
}

// ListFilter is the parameter bag for ListWithFilters. Empty fields are
// treated as "no filter for this dimension".
type ListFilter struct {
	Status  domain.SourceStatus
	Kind    string
	Type    domain.SourceType
	Country string
	// Review filters on the discovery review state ("pending": discovered
	// sources waiting for an operator).
	Review domain.DiscoveryReview
	// DiscoveredBy filters on the discovery that found the source; a value
	// ending in ":" matches the prefix ("ats:" for every ATS platform).
	DiscoveredBy string
	Limit        int
	Offset       int
}

// ListWithFilters returns a paginated slice of sources matching the
// supplied filters and the unrestricted total for pagination metadata.
func (r *SourceRepository) ListWithFilters(ctx context.Context, f ListFilter) ([]*domain.Source, int64, error) {
	q := r.db(ctx, true).Model(&domain.Source{})

	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Type != "" {
		q = q.Where("type = ?", f.Type)
	}
	if f.Country != "" {
		q = q.Where("country = ?", f.Country)
	}
	if f.Review != "" {
		q = q.Where("discovery_review = ?", f.Review)
	}
	if f.DiscoveredBy != "" {
		if strings.HasSuffix(f.DiscoveredBy, ":") {
			q = q.Where("discovered_by LIKE ?", escapeLike(f.DiscoveredBy)+"%")
		} else {
			q = q.Where("discovered_by = ?", f.DiscoveredBy)
		}
	}
	if f.Kind != "" {
		// kinds is a TEXT[] column; ANY(kinds) = ? selects rows where the
		// kind is declared. Postgres-specific but the rest of this app is
		// already Postgres-only.
		q = q.Where("? = ANY(kinds)", f.Kind)
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}

	var sources []*domain.Source
	err := q.Order("created_at DESC").Limit(limit).Offset(f.Offset).Find(&sources).Error
	if err != nil {
		return nil, 0, err
	}
	return sources, total, nil
}

// ListDiscoveryQueue returns the onboarding queue: sources in statuses
// (the verify lifecycle) plus every source an automatic discovery proposed
// that still waits for an operator review, newest first.
func (r *SourceRepository) ListDiscoveryQueue(ctx context.Context, statuses []domain.SourceStatus, limit int) ([]*domain.Source, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	var sources []*domain.Source
	err := r.db(ctx, true).
		Where("status IN ? OR discovery_review = ?", statuses, domain.DiscoveryReviewPending).
		Order("created_at DESC").Limit(limit).Find(&sources).Error
	return sources, err
}

// ListByStatuses returns every source whose status is in statuses.
func (r *SourceRepository) ListByStatuses(ctx context.Context, statuses []domain.SourceStatus, limit int) ([]*domain.Source, error) {
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	var sources []*domain.Source
	err := r.db(ctx, true).Where("status IN ?", statuses).Order("created_at DESC").Limit(limit).Find(&sources).Error
	return sources, err
}

// GetByID returns a source by its primary key. Returns (nil, nil) when
// the row does not exist — callers should check src == nil for the
// deleted/paused case and not treat it as an error. This matches
// JobRepository.FindByHardKey and the wider repository convention.
// GetByTypeAndURL returns the source matching the unique (type, base_url) pair.
func (r *SourceRepository) GetByTypeAndURL(ctx context.Context, t domain.SourceType, baseURL string) (*domain.Source, error) {
	var s domain.Source
	err := r.db(ctx, true).Where("type = ? AND base_url = ?", t, baseURL).First(&s).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &s, nil
}

func (r *SourceRepository) GetByID(ctx context.Context, id string) (*domain.Source, error) {
	var s domain.Source
	// GORM's `First(&s, id)` form treats a non-numeric string second
	// argument as a raw SQL fragment ("WHERE <fragment>"), causing the
	// xid PK value to be interpreted as a column reference and
	// triggering "column ... does not exist" on every lookup. Use the
	// explicit primary-key syntax instead.
	err := r.db(ctx, true).First(&s, "id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &s, nil
}

// ListDue returns active and degraded sources whose next_crawl_at is due,
// ordered by next_crawl_at ASC NULLS FIRST, limited to limit rows.
// Paused and disabled sources are excluded.
func (r *SourceRepository) ListDue(ctx context.Context, now time.Time, limit int) ([]*domain.Source, error) {
	var sources []*domain.Source
	err := r.db(ctx, true).
		Where("status IN ? AND next_crawl_at <= ?", []domain.SourceStatus{domain.SourceActive, domain.SourceDegraded}, now).
		Order("next_crawl_at ASC NULLS FIRST").
		Limit(limit).
		Find(&sources).Error
	return sources, err
}

// ListAll returns every non-deleted source.
func (r *SourceRepository) ListAll(ctx context.Context) ([]*domain.Source, error) {
	var sources []*domain.Source
	err := r.db(ctx, true).Find(&sources).Error
	return sources, err
}

// UpdateNextCrawl updates scheduling fields after a crawl run.
func (r *SourceRepository) UpdateNextCrawl(ctx context.Context, id string, nextCrawlAt time.Time, lastSeenAt time.Time, healthScore float64) error {
	return r.db(ctx, false).
		Model(&domain.Source{}).
		Where("id = ?", id).
		Updates(map[string]interface{}{
			"next_crawl_at": nextCrawlAt,
			"last_seen_at":  lastSeenAt,
			"health_score":  healthScore,
		}).Error
}

// ScheduleNextCrawl sets next_crawl_at and health_score without touching
// last_seen_at, which feeds incremental crawls (sitemap lastmod cutoffs):
// a run that observed nothing (waiting, failed, zero coverage) must not
// move it.
func (r *SourceRepository) ScheduleNextCrawl(ctx context.Context, id string, nextCrawlAt time.Time, healthScore float64) error {
	return r.db(ctx, false).Model(&domain.Source{}).Where("id = ?", id).
		Updates(map[string]any{"next_crawl_at": nextCrawlAt, "health_score": healthScore}).Error
}

// SetWaiting records (since nil and state "" clear) when the source started
// waiting and in which state.
func (r *SourceRepository) SetWaiting(ctx context.Context, id string, since *time.Time, state string) error {
	return r.db(ctx, false).Model(&domain.Source{}).Where("id = ?", id).
		Updates(map[string]any{"waiting_since": since, "waiting_state": state}).Error
}

// BumpUnproductive counts one more consecutive crawl that was not a
// success, once per event: a redelivered event (the same eventID) changes
// nothing and reports bumped false.
func (r *SourceRepository) BumpUnproductive(ctx context.Context, id, eventID string) (bool, error) {
	res := r.db(ctx, false).Model(&domain.Source{}).Where("id = ? AND unproductive_event <> ?", id, eventID).
		UpdateColumns(map[string]any{
			"unproductive_runs":  gorm.Expr("unproductive_runs + 1"),
			"unproductive_event": eventID,
		})
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// UpdateCrawlCursor stores an opaque cursor string used by paginated crawlers.
func (r *SourceRepository) UpdateCrawlCursor(ctx context.Context, id string, cursor string) error {
	return r.db(ctx, false).
		Model(&domain.Source{}).
		Where("id = ?", id).
		Update("config", cursor).Error
}

// MarkBlocked sets a source status to blocked and resets its health score to 0.
func (r *SourceRepository) MarkBlocked(ctx context.Context, id string) error {
	return r.db(ctx, false).
		Model(&domain.Source{}).
		Where("id = ? AND status <> ?", id, domain.SourceDisabled).
		Updates(withStatusChange(map[string]any{
			"status":       domain.SourceBlocked,
			"health_score": 0.0,
		})).Error
}

// Count returns the number of active (non-deleted) sources.
func (r *SourceRepository) Count(ctx context.Context) (int64, error) {
	var count int64
	err := r.db(ctx, true).
		Model(&domain.Source{}).
		Where("status = ?", domain.SourceActive).
		Count(&count).Error
	return count, err
}

// RecordSuccess resets failure count + bumps health score after a
// crawl finishes successfully. Status is promoted to active only when
// the row is currently in degraded (the legitimate "recovered" path);
// active rows stay active, and everything else (pending / verifying /
// verified / paused / blocked / disabled / rejected) keeps its
// current status — a successful crawl is not a substitute for
// operator approval.
func (r *SourceRepository) RecordSuccess(ctx context.Context, id string, healthScore float64) error {
	// CASE WHEN flips status only for degraded; active stays active
	// (status = status is a no-op), other states keep their current
	// status verbatim.
	statusExpr := gorm.Expr(
		"CASE WHEN status = ? THEN ? ELSE status END",
		domain.SourceDegraded, domain.SourceActive,
	)
	return r.db(ctx, false).Model(&domain.Source{}).Where("id = ?", id).
		Updates(map[string]any{
			"health_score":         healthScore,
			"consecutive_failures": 0,
			"failure_run":          "",
			"last_outcome_at":      time.Now().UTC(),
			"unproductive_runs":    0,
			"waiting_since":        nil,
			"waiting_state":        "",
			"status":               statusExpr,
			// last_seen_at is not touched here: it is the incremental
			// crawl cutoff and moves only after a finished pass
			// (UpdateNextCrawl from the page-completed handler).
		}).Error
}

// AutoPauseFailures is the consecutive-failure count at which the failure
// breaker pauses a crawling source on its own.
const AutoPauseFailures = 5

// RecordFailure counts one failed crawl run against the source: it sets the
// failure count and health, stamps the outcome and demotes a crawling source
// (active, degraded) to degraded from 3 failures, or to paused when pause is
// set (the caller decides, see the page-completed handler's mass-failure
// valve). Anything else, notably an operator-stopped (disabled) source, keeps
// its status, so failure bookkeeping never undoes an operator decision.
//
// runKey names the failed run: a source whose last counted failure is that
// run changes nothing and counted is false, so the run's re-drives and
// redeliveries count once. An empty runKey always counts.
func (r *SourceRepository) RecordFailure(ctx context.Context, id, runKey string, healthScore float64, consecutiveFailures int, pause bool) (counted bool, err error) {
	now := time.Now().UTC()
	updates := map[string]any{
		"health_score":         healthScore,
		"consecutive_failures": consecutiveFailures,
		"failure_run":          runKey,
		"last_outcome_at":      now,
	}
	var target domain.SourceStatus
	switch {
	case pause:
		target = domain.SourcePaused
	case consecutiveFailures >= 3:
		target = domain.SourceDegraded
	}
	if target != "" {
		updates["status"] = gorm.Expr("CASE WHEN status IN (?, ?) THEN ? ELSE status END",
			domain.SourceActive, domain.SourceDegraded, target)
		updates = withStatusChange(updates)
	}
	q := r.db(ctx, false).Model(&domain.Source{}).Where("id = ?", id)
	if runKey != "" {
		q = q.Where("failure_run <> ?", runKey)
	}
	res := q.Updates(updates)
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// FailureShare counts the sources, other than excludeID, whose latest crawl
// outcome (a success or a counted failure) is at or after since (crawled),
// and how many of those are failing (a failure count above zero).
func (r *SourceRepository) FailureShare(ctx context.Context, since time.Time, excludeID string) (failing, crawled int64, err error) {
	base := func() *gorm.DB {
		return r.db(ctx, true).Model(&domain.Source{}).Where("last_outcome_at >= ? AND id <> ?", since, excludeID)
	}
	if err := base().Count(&crawled).Error; err != nil {
		return 0, 0, err
	}
	if err := base().Where("consecutive_failures > 0").Count(&failing).Error; err != nil {
		return 0, 0, err
	}
	return failing, crawled, nil
}

// FlagNeedsTuning marks a source as having connector quality issues.
func (r *SourceRepository) FlagNeedsTuning(ctx context.Context, id string, needsTuning bool) error {
	fields := map[string]any{"needs_tuning": needsTuning, "needs_tuning_at": nil}
	if needsTuning {
		fields["needs_tuning_at"] = time.Now().UTC()
	}
	return r.db(ctx, false).Model(&domain.Source{}).Where("id = ?", id).Updates(fields).Error
}

// PauseSource manually pauses a source.
func (r *SourceRepository) PauseSource(ctx context.Context, id string) error {
	return r.db(ctx, false).Model(&domain.Source{}).Where("id = ?", id).
		Updates(withWaitCleared(map[string]any{"status": domain.SourcePaused})).Error
}

// resumeFields is the change every resume makes: the source crawls again
// (active), its failure count starts over, the waiting state is cleared and
// a pending discovery review counts as accepted.
func resumeFields() map[string]any {
	return withReview(withWaitCleared(map[string]any{"status": domain.SourceActive, "consecutive_failures": 0}),
		domain.DiscoveryReviewAccepted)
}

// EnableSource re-enables a paused or disabled source.
func (r *SourceRepository) EnableSource(ctx context.Context, id string) error {
	return r.db(ctx, false).Model(&domain.Source{}).Where("id = ?", id).Updates(resumeFields()).Error
}

// ResumeAutoPaused resumes a source the crawler paused on its own, with the
// same change as EnableSource, and sets when it is next due. Compare-and-set:
// only a source still paused, not stopped (last_stopped_by empty), not
// waiting for a discovery review and unchanged since the caller read it
// (updated_at = listedAt) changes, so a concurrent operator decision is
// never overwritten. Reports whether the row changed.
func (r *SourceRepository) ResumeAutoPaused(ctx context.Context, id string, listedAt, nextCrawlAt time.Time) (bool, error) {
	fields := resumeFields()
	fields["next_crawl_at"] = nextCrawlAt
	res := r.db(ctx, false).Model(&domain.Source{}).
		Where("id = ? AND status = ? AND last_stopped_by = ? AND discovery_review <> ? AND updated_at = ?",
			id, domain.SourcePaused, "", domain.DiscoveryReviewPending, listedAt).
		Updates(fields)
	if res.Error != nil {
		return false, fmt.Errorf("resume auto-paused source %s: %w", id, res.Error)
	}
	return res.RowsAffected == 1, nil
}

// ListAutoPauseCandidates lists the paused sources nobody stopped and that
// are not waiting for a discovery review: the sources the crawler may have
// paused on its own, oldest first.
func (r *SourceRepository) ListAutoPauseCandidates(ctx context.Context) ([]*domain.Source, error) {
	var out []*domain.Source
	err := r.db(ctx, true).
		Where("status = ? AND last_stopped_by = ? AND discovery_review <> ?",
			domain.SourcePaused, "", domain.DiscoveryReviewPending).
		Order("created_at ASC, id ASC").
		Find(&out).Error
	if err != nil {
		return nil, fmt.Errorf("list auto-pause candidates: %w", err)
	}
	return out, nil
}

// ListHealthReport returns all sources with health info ordered by worst first.
func (r *SourceRepository) ListHealthReport(ctx context.Context) ([]domain.Source, error) {
	var sources []domain.Source
	err := r.db(ctx, true).Order("health_score ASC, consecutive_failures DESC").Find(&sources).Error
	return sources, err
}

// IncrementQualityValidated increments the validated count in the quality window.
func (r *SourceRepository) IncrementQualityValidated(ctx context.Context, id string) error {
	return r.db(ctx, false).Model(&domain.Source{}).
		Where("id = ?", id).
		UpdateColumn("quality_validated", gorm.Expr("quality_validated + 1")).Error
}

// IncrementQualityFlagged increments the flagged count in the quality window.
func (r *SourceRepository) IncrementQualityFlagged(ctx context.Context, id string) error {
	return r.db(ctx, false).Model(&domain.Source{}).
		Where("id = ?", id).
		UpdateColumn("quality_flagged", gorm.Expr("quality_flagged + 1")).Error
}

// GetQualityRate returns the failure rate for a source's quality window.
func (r *SourceRepository) GetQualityRate(ctx context.Context, id string) (float64, int, error) {
	var src domain.Source
	err := r.db(ctx, true).Select("quality_validated, quality_flagged").Where("id = ?", id).First(&src).Error
	if err != nil {
		return 0, 0, err
	}
	total := src.QualityValidated + src.QualityFlagged
	if total == 0 {
		return 0, 0, nil
	}
	return float64(src.QualityFlagged) / float64(total), total, nil
}

// ReduceCrawlFrequency multiplies crawl_interval_sec by 3 (reduces crawl rate),
// capped at 604800 seconds (7 days) to prevent unbounded growth.
func (r *SourceRepository) ReduceCrawlFrequency(ctx context.Context, id string) error {
	return r.db(ctx, false).Model(&domain.Source{}).
		Where("id = ?", id).
		UpdateColumn("crawl_interval_sec", gorm.Expr("LEAST(crawl_interval_sec * 3, 604800)")).Error
}

// DisableSource sets a source's status to disabled.
func (r *SourceRepository) DisableSource(ctx context.Context, id string) error {
	return r.db(ctx, false).Model(&domain.Source{}).
		Where("id = ?", id).
		Updates(withWaitCleared(map[string]any{"status": domain.SourceDisabled})).Error
}

// StopSource is the operator-driven "kill switch" — flips a source to
// SourceDisabled regardless of its current operational status and stamps
// last_stopped_at / last_stopped_by for audit. Distinct from
// PauseSource (transient quality hold) and from soft-delete (which uses
// DisableSource without the audit fields).
func (r *SourceRepository) StopSource(ctx context.Context, id, operator string, at time.Time) error {
	return r.db(ctx, false).Model(&domain.Source{}).
		Where("id = ?", id).
		Updates(withReview(withWaitCleared(map[string]any{
			"status":          domain.SourceDisabled,
			"last_stopped_at": at,
			"last_stopped_by": operator,
		}), domain.DiscoveryReviewDismissed)).Error
}

// StartSource reverses a stop — flips a SourceDisabled row back to
// SourceActive and clears consecutive_failures so the scheduler picks
// it up immediately. Caller must verify current status == SourceDisabled
// before invoking; this method does NOT enforce the precondition (the
// admin handler does).
func (r *SourceRepository) StartSource(ctx context.Context, id string) error {
	return r.db(ctx, false).Model(&domain.Source{}).
		Where("id = ?", id).
		Updates(withWaitCleared(map[string]any{
			"status":               domain.SourceActive,
			"consecutive_failures": 0,
		})).Error
}

// RecordVerifyResult stores the outcome of a pre-crawl reachability probe.
// On failure, callers should also push NextCrawlAt out via UpdateNextCrawl
// (kept separate so the caller can choose the backoff curve).
func (r *SourceRepository) RecordVerifyResult(ctx context.Context, id string, status int, at time.Time) error {
	return r.db(ctx, false).Model(&domain.Source{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"last_verified_at":   at,
			"last_verify_status": status,
		}).Error
}

// ResetQualityWindow resets counters and doubles the window (cap 14 days).
func (r *SourceRepository) ResetQualityWindow(ctx context.Context, id string) error {
	now := time.Now()
	return r.db(ctx, false).Model(&domain.Source{}).
		Where("id = ?", id).
		Updates(map[string]any{
			"quality_window_start": now,
			"quality_window_days":  gorm.Expr("LEAST(quality_window_days * 2, 14)"),
			"quality_validated":    0,
			"quality_flagged":      0,
		}).Error
}

// ResetQualityWindowAll zeros the rolling quality counters on every active source.
// Called by the weekly Trustage trigger to start a fresh measurement window.
func (r *SourceRepository) ResetQualityWindowAll(ctx context.Context) (int64, error) {
	now := time.Now().UTC()
	res := r.db(ctx, false).
		Model(&domain.Source{}).
		Where("status = ?", domain.SourceActive).
		Updates(map[string]any{
			"quality_window_start": now,
			"quality_window_days":  1,
			"quality_validated":    0,
			"quality_flagged":      0,
		})
	return res.RowsAffected, res.Error
}

// LoadSignals returns the latest rolling 7d signals for every source.
// Source IDs not present in crawl_signals return zero values.
// Returns a map keyed by source_id so callers can match against the
// in-memory source cache in O(1) per source.
func (r *SourceRepository) LoadSignals(ctx context.Context) (map[string]freshness.SourceSignals, error) {
	type signalRow struct {
		SourceID         string     `gorm:"column:source_id"`
		Crawls7d         int        `gorm:"column:crawls_7d"`
		Variants7d       int        `gorm:"column:variants_7d"`
		Accepted7d       int        `gorm:"column:accepted_7d"`
		Rejected7d       int        `gorm:"column:rejected_7d"`
		LastNewVariantAt *time.Time `gorm:"column:last_new_variant_at"`
	}
	var rows []signalRow
	// PrepareStmt disabled — pgbouncer collides on the cached statement name (08P01).
	// Per-call session override; the bulk scan doesn't benefit from
	// prepare-caching anyway.
	err := r.db(ctx, true).
		Session(&gorm.Session{PrepareStmt: false}).
		Raw(`SELECT source_id, crawls_7d, variants_7d, accepted_7d, rejected_7d, last_new_variant_at
             FROM crawl_signals`).Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("load signals: %w", err)
	}
	out := make(map[string]freshness.SourceSignals, len(rows))
	for _, rw := range rows {
		out[rw.SourceID] = freshness.SourceSignals{
			Crawls7d:         rw.Crawls7d,
			Variants7d:       rw.Variants7d,
			Accepted7d:       rw.Accepted7d,
			Rejected7d:       rw.Rejected7d,
			LastNewVariantAt: rw.LastNewVariantAt,
		}
	}
	return out, nil
}

// UpdateScoreAndNextCrawl persists the freshly computed score +
// next_crawl_at. Single-row UPDATE keyed by source_id. Called by the
// scheduler tick (every source with signals) and by the operator
// rescore endpoint.
func (r *SourceRepository) UpdateScoreAndNextCrawl(ctx context.Context, sourceID string, score float64, nextCrawlAt time.Time) error {
	return r.db(ctx, false).
		Model(&domain.Source{}).
		Where("id = ?", sourceID).
		Updates(map[string]any{
			"score":         score,
			"next_crawl_at": nextCrawlAt,
		}).Error
}

// DecayHealth nudges health_score toward 1.0 by step, clamped at 1.0.
// Called hourly by Trustage so sources that were degraded by transient
// failures can self-recover without manual intervention.
func (r *SourceRepository) DecayHealth(ctx context.Context, step float64) (int64, error) {
	res := r.db(ctx, false).
		Model(&domain.Source{}).
		Where("status = ? AND health_score < 1.0", domain.SourceActive).
		Update("health_score", gorm.Expr("LEAST(1.0, health_score + ?)", step))
	return res.RowsAffected, res.Error
}

// escapeLike escapes the LIKE wildcards in s.
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
