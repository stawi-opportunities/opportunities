package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// expiredHiddenReason is the hidden_reason of a listing taken down by the
// retention expiry sweep.
const expiredHiddenReason = "not seen on its source for too long"

// expireLockKey is the per-source advisory lock key shared by the expiry
// sweep (which skips a locked source) and reconciliation (which waits).
func expireLockKey(sourceID string) string { return "opportunities.expire:" + sourceID }

// ExpiryPolicy bounds the retention expiry sweep: the takedown for listings
// that no reconcile_source covers. Reconciliation needs a pass vouched for
// as complete, which most boards never give (page caps, unpaginated HTML
// listings, feed APIs that answer with the newest N postings, frontier
// sources), so without this sweep a posting removed from such a board stayed
// public until its deadline passed, and many have none.
type ExpiryPolicy struct {
	// Mode: enforce (default) hides, dry_run only measures, off skips.
	Mode ReconcileMode
	// MinAge: a listing unseen for less than this is never expired.
	MinAge time.Duration
	// MissedRuns: besides MinAge, this many of the source's most recent
	// completed, untruncated crawl runs that observed listings must have
	// started after the listing was last seen. A run that stopped short of
	// the whole board (page cap, unpaginated or newest-N feed, skipped
	// detail fetch) proves nothing about a listing it did not show, so it
	// does not count. A source that is not being crawled, or whose crawls
	// observe nothing (blocked, challenge pages) or never see the whole
	// board, expires nothing under this rule (only MaxAge applies).
	MissedRuns int
	// MaxAge: a listing unseen this long is expired whatever the source's
	// crawl history (a frontier source's listings are not re-fetched; a
	// source whose crawls never see the whole board). It is a rolling
	// window, so it applies only to a healthy source: one that is active,
	// not flagged for tuning and with no consecutive crawl failures. A
	// paused, blocked or degraded source's listings are not aged out
	// (their staleness is the source's fault, not the listings'), and it
	// would otherwise bleed a slice per sweep without tripping the
	// breaker. Zero disables the rule.
	MaxAge time.Duration
	// ClosedGrace: a source the crawler can no longer read because robots.txt
	// or the site's terms close it (sources.waiting_state robots_disallowed
	// or terms_forbidden) keeps its listings for this long after it started
	// waiting; then the listings last seen before the wait began are
	// expired, MaxRows per sweep (the fraction breaker does not apply: the
	// whole board is expected to go). Only an active or degraded source is
	// affected: a paused or disabled source is an operator's decision (the
	// four terms-forbidden boards paused to keep their listings until their
	// deadlines). Zero disables the rule.
	ClosedGrace time.Duration
	// MaxTotal caps the listings hidden by one sweep across all sources
	// (on top of the per-source limits). When the next source would
	// exceed it the sweep stops, logs an error and leaves the rest to the
	// next sweep. Enforce mode only.
	MaxTotal int
	// MaxFraction, MaxRows and MinRows are the blast-radius breaker, as for
	// reconciliation: a sweep that would hide more than MaxRows of a
	// source's listings, or at least MinRows and over MaxFraction of them,
	// leaves that source alone and reports it parked.
	MaxFraction float64
	MaxRows     int
	MinRows     int
}

// DefaultExpiryPolicy: enforce; a listing is expired once it is unseen for
// 7 days and missed by the source's last 2 completed crawls that observed
// listings, or unseen for 30 days; the breaker matches reconciliation's.
func DefaultExpiryPolicy() ExpiryPolicy {
	return ExpiryPolicy{
		Mode: ReconcileEnforce, MinAge: 7 * 24 * time.Hour, MissedRuns: 2, MaxAge: 30 * 24 * time.Hour,
		ClosedGrace: 14 * 24 * time.Hour,
		MaxFraction: 0.3, MaxRows: 500, MinRows: 5, MaxTotal: 1000,
	}
}

func (p ExpiryPolicy) withDefaults() ExpiryPolicy {
	d := DefaultExpiryPolicy()
	if p.Mode == "" {
		p.Mode = d.Mode
	}
	if p.MinAge <= 0 {
		p.MinAge = d.MinAge
	}
	if p.MissedRuns <= 0 {
		p.MissedRuns = d.MissedRuns
	}
	if p.MaxAge < 0 {
		p.MaxAge = 0
	}
	if p.MaxAge > 0 && p.MaxAge < p.MinAge {
		p.MaxAge = p.MinAge
	}
	if p.ClosedGrace < 0 {
		p.ClosedGrace = 0
	}
	if p.MaxFraction <= 0 {
		p.MaxFraction = d.MaxFraction
	}
	if p.MaxRows <= 0 {
		p.MaxRows = d.MaxRows
	}
	if p.MinRows <= 0 {
		p.MinRows = d.MinRows
	}
	if p.MaxTotal <= 0 {
		p.MaxTotal = d.MaxTotal
	}
	// A source the per-source limits let through must fit in one sweep.
	if p.MaxTotal < p.MaxRows {
		p.MaxTotal = p.MaxRows
	}
	return p
}

// SourceExpiry is what the sweep found, and did, for one source.
type SourceExpiry struct {
	SourceID string
	// StaleBefore is the last_seen_at before which the source's listings
	// count as gone.
	StaleBefore time.Time
	// Active and WouldExpire count the source's listings (canonicals).
	Active, WouldExpire int64
	// Expired is how many were hidden (0 in dry-run, parked or skipped).
	Expired int64
	// Parked: the breaker refused the sweep for this source.
	Parked bool
	// Skipped: another replica held the source's sweep lock.
	Skipped bool
	// Deferred: hiding this source's listings would have taken the sweep
	// over MaxTotal; they wait for the next sweep.
	Deferred bool
}

// ExpireStale runs one retention expiry sweep at now: for every source with
// an active listing unseen for MinAge, it works out the source's staleness
// threshold from its crawl history (crawl database), then, on the product
// database and in one transaction per source, measures and (in enforce mode,
// within the breaker) deactivates the lineage last seen before it and hides
// the listings left with no active source.
//
// Expired lineage gets inactive_after = the threshold, so a later
// observation of the listing re-activates it and shows it again. Listings hidden for another
// reason keep that reason. Replicas may sweep concurrently: each source is
// swept under a transaction-scoped advisory lock and skipped when another
// replica holds it.
func (s *Store) ExpireStale(ctx context.Context, p ExpiryPolicy, now time.Time) ([]SourceExpiry, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("jobqueue: database is not configured")
	}
	p = p.withDefaults()
	if p.Mode == ReconcileOff {
		return nil, nil
	}
	now = now.UTC()
	var sources []string
	if err := s.product()(ctx, true).WithContext(ctx).Raw(`SELECT DISTINCT source_id FROM opportunity_sources
		WHERE active AND last_seen_at < ? ORDER BY source_id`, now.Add(-p.MinAge)).Scan(&sources).Error; err != nil {
		return nil, fmt.Errorf("list sources with stale listings: %w", err)
	}
	// One source failing does not hold back the others.
	out := make([]SourceExpiry, 0, len(sources))
	var errs []error
	var total int64
	for _, sourceID := range sources {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		threshold, closed, err := s.expiryThreshold(ctx, sourceID, p, now)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if threshold.IsZero() {
			continue
		}
		sp := p
		if closed {
			// The whole board is expected to go: no fraction breaker, and
			// at most MaxRows of the oldest listings per sweep.
			if threshold, err = s.closedChunk(ctx, sourceID, threshold, p.MaxRows); err != nil {
				errs = append(errs, err)
				continue
			}
			sp.MaxFraction = 1
		}
		res, err := s.expireSource(ctx, sourceID, threshold, sp, int64(p.MaxTotal)-total)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, res)
		total += res.Expired
		if res.Deferred {
			util.Log(ctx).WithField("source_id", sourceID).WithField("expired_so_far", total).
				WithField("would_expire", res.WouldExpire).WithField("max_total", p.MaxTotal).
				Error("catalog expiry: sweep stopped at the global per-sweep cap; the remaining sources wait for the next sweep (raise RETENTION_EXPIRE_MAX_TOTAL after reviewing)")
			break
		}
	}
	return out, errors.Join(errs...)
}

// expiryThreshold is the last_seen_at before which the source's listings are
// gone: the later of the crawl-history rule (unseen for MinAge and since the
// start of the MissedRuns-th latest completed run that observed listings)
// and the MaxAge rule. Zero means nothing of the source qualifies.
func (s *Store) expiryThreshold(ctx context.Context, sourceID string, p ExpiryPolicy, now time.Time) (time.Time, bool, error) {
	var src []struct {
		FrontierEnabled     bool
		Status              string
		NeedsTuning         bool
		ConsecutiveFailures int
		WaitingSince        *time.Time
		WaitingState        string
	}
	if err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT frontier_enabled, status, needs_tuning, consecutive_failures,
		waiting_since, waiting_state FROM sources WHERE id = ?`, sourceID).Scan(&src).Error; err != nil {
		return time.Time{}, false, fmt.Errorf("read source %s: %w", sourceID, err)
	}
	// A source closed to the crawler (robots.txt, terms) past the grace
	// period: its listings can no longer be refreshed, so the ones last
	// seen before the wait began go.
	if len(src) == 1 && closedPastGrace(src[0].Status, src[0].WaitingState, src[0].WaitingSince, p.ClosedGrace, now) {
		return *src[0].WaitingSince, true, nil
	}
	var hard time.Time
	// MaxAge is a rolling window: only a healthy source ages out by it (see
	// ExpiryPolicy.MaxAge). An unknown source has nothing vouching for it.
	// Nor does a source crawled incrementally (sitemap lastmod cutoff): its
	// passes re-read only changed entries, so a live, unchanged listing is
	// not re-observed and would age out although it is still listed.
	if p.MaxAge > 0 && len(src) == 1 && sourceHealthy(src[0].Status, src[0].NeedsTuning, src[0].ConsecutiveFailures) {
		incremental, err := s.latestRunIncremental(ctx, sourceID)
		if err != nil {
			return time.Time{}, false, err
		}
		if !incremental {
			hard = now.Add(-p.MaxAge)
		}
	}
	// A frontier source re-fetches no listing it already knows, so its
	// last_seen_at says nothing about the board; an unknown source has no
	// crawl history to go on. Only the MaxAge rule applies to either.
	if len(src) == 0 || src[0].FrontierEnabled {
		return hard, false, nil
	}
	var starts []time.Time
	if err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT started_at FROM crawl_runs
		WHERE source_id = ? AND status = 'completed' AND jobs_found > 0 AND truncated = ''
		ORDER BY started_at DESC OFFSET ? LIMIT 1`, sourceID, p.MissedRuns-1).Scan(&starts).Error; err != nil {
		return time.Time{}, false, fmt.Errorf("read crawl history of source %s: %w", sourceID, err)
	}
	if len(starts) == 0 {
		return hard, false, nil
	}
	soft := now.Add(-p.MinAge)
	if starts[0].Before(soft) {
		soft = starts[0]
	}
	if soft.After(hard) {
		return soft, false, nil
	}
	return hard, false, nil
}

// incrementalTruncation is the crawl_runs.truncated reason of a pass that
// skipped entries unchanged since the last crawl (connectors.Incremental).
const incrementalTruncation = "incremental"

// latestRunIncremental reports whether the source's latest completed crawl
// run was an incremental pass.
func (s *Store) latestRunIncremental(ctx context.Context, sourceID string) (bool, error) {
	var truncated []string
	if err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT truncated FROM crawl_runs
		WHERE source_id = ? AND status = 'completed' ORDER BY started_at DESC LIMIT 1`, sourceID).
		Scan(&truncated).Error; err != nil {
		return false, fmt.Errorf("read latest crawl run of source %s: %w", sourceID, err)
	}
	return len(truncated) == 1 && truncated[0] == incrementalTruncation, nil
}

// closedPastGrace: an active or degraded source that robots.txt or its
// terms have closed to the crawler for at least grace (see
// ExpiryPolicy.ClosedGrace).
func closedPastGrace(status, state string, since *time.Time, grace time.Duration, now time.Time) bool {
	if grace <= 0 || since == nil {
		return false
	}
	if status != string(domain.SourceActive) && status != string(domain.SourceDegraded) {
		return false
	}
	if state != "robots_disallowed" && state != "terms_forbidden" {
		return false
	}
	return now.Sub(*since) >= grace
}

// closedChunk narrows a closed source's threshold so one sweep hides at
// most limit of its oldest listings: the last_seen_at of the limit-th
// oldest active lineage row, when there are more than limit.
func (s *Store) closedChunk(ctx context.Context, sourceID string, threshold time.Time, limit int) (time.Time, error) {
	var at []time.Time
	if err := s.product()(ctx, true).WithContext(ctx).Raw(`SELECT last_seen_at FROM opportunity_sources
		WHERE source_id = ? AND active AND last_seen_at < ? ORDER BY last_seen_at ASC OFFSET ? LIMIT 1`,
		sourceID, threshold, limit).Scan(&at).Error; err != nil {
		return time.Time{}, fmt.Errorf("chunk closed source %s: %w", sourceID, err)
	}
	if len(at) == 1 && at[0].Before(threshold) {
		return at[0], nil
	}
	return threshold, nil
}

// sourceHealthy: a source whose crawls can be trusted to refresh its listings.
func sourceHealthy(status string, needsTuning bool, consecutiveFailures int) bool {
	return status == string(domain.SourceActive) && !needsTuning && consecutiveFailures == 0
}

// expireSource sweeps one source; remaining is how many more listings the
// sweep may hide before the global cap.
func (s *Store) expireSource(ctx context.Context, sourceID string, staleBefore time.Time, p ExpiryPolicy, remaining int64) (SourceExpiry, error) {
	res := SourceExpiry{SourceID: sourceID, StaleBefore: staleBefore}
	err := s.product()(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked bool
		if err := tx.Raw(`SELECT pg_try_advisory_xact_lock(hashtextextended(?, 0))`, expireLockKey(sourceID)).
			Scan(&locked).Error; err != nil {
			return fmt.Errorf("take sweep lock: %w", err)
		}
		if !locked {
			res.Skipped = true
			return nil
		}
		active, wouldHide, err := measureStaleLineage(tx, sourceID, staleBefore)
		if err != nil {
			return err
		}
		res.Active, res.WouldExpire = active, wouldHide
		res.Parked = wouldHide > int64(p.MaxRows) ||
			(wouldHide >= int64(p.MinRows) && float64(wouldHide) > p.MaxFraction*float64(active))
		if wouldHide == 0 || res.Parked || p.Mode != ReconcileEnforce {
			return nil
		}
		if wouldHide > remaining {
			res.Deferred = true
			return nil
		}
		// inactive_after = staleBefore: any observation after the threshold
		// (an in-flight ingest committing after this sweep included)
		// re-activates the lineage.
		hidden, err := deactivateStaleLineage(tx, sourceID, staleBefore, staleBefore, expiredHiddenReason)
		if err != nil {
			return err
		}
		res.Expired = hidden
		return nil
	})
	if err != nil {
		return res, fmt.Errorf("expire stale listings of source %s: %w", sourceID, err)
	}
	if res.Parked && p.Mode == ReconcileEnforce {
		util.Log(ctx).WithField("source_id", sourceID).WithField("active_listings", res.Active).
			WithField("would_expire", res.WouldExpire).WithField("stale_before", staleBefore).
			Error("catalog expiry: sweep parked by the blast-radius breaker; check the source's crawls, or raise the RETENTION_EXPIRE_MAX_* limits for one sweep")
	}
	return res, nil
}

// measureStaleLineage counts the source's active listings (canonicals with
// an active lineage row from it) and those that deactivating its lineage
// last seen before staleBefore would hide (no other active lineage carries
// them).
func measureStaleLineage(tx *gorm.DB, sourceID string, staleBefore time.Time) (active, wouldHide int64, err error) {
	var row struct{ Active, WouldHide int64 }
	if err := tx.Raw(`SELECT
		(SELECT count(DISTINCT canonical_id) FROM opportunity_sources WHERE source_id = ? AND active) AS active,
		(SELECT count(DISTINCT os.canonical_id) FROM opportunity_sources os
		  WHERE os.source_id = ? AND os.active AND os.last_seen_at < ?
		    AND NOT EXISTS (SELECT 1 FROM opportunity_sources keep
		      WHERE keep.canonical_id = os.canonical_id AND keep.active
		        AND (keep.source_id <> ? OR keep.last_seen_at >= ?))) AS would_hide`,
		sourceID, sourceID, staleBefore, sourceID, staleBefore).Scan(&row).Error; err != nil {
		return 0, 0, fmt.Errorf("measure stale lineage: %w", err)
	}
	return row.Active, row.WouldHide, nil
}
