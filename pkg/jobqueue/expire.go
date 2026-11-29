package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"
	"gorm.io/gorm"
)

// expiredHiddenReason is the hidden_reason of a listing taken down by the
// retention expiry sweep.
const expiredHiddenReason = "not seen on its source for too long"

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
	// completed crawl runs that observed listings must have started after
	// the listing was last seen. A source that is not being crawled, or
	// whose crawls observe nothing (blocked, challenge pages), expires
	// nothing under this rule.
	MissedRuns int
	// MaxAge: a listing unseen this long is expired whatever the source's
	// crawl history (a paused source, or a frontier source, whose listings
	// are not re-fetched). Zero disables the rule.
	MaxAge time.Duration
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
		MaxFraction: 0.3, MaxRows: 500, MinRows: 5,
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
	if p.MaxFraction <= 0 {
		p.MaxFraction = d.MaxFraction
	}
	if p.MaxRows <= 0 {
		p.MaxRows = d.MaxRows
	}
	if p.MinRows <= 0 {
		p.MinRows = d.MinRows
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
	for _, sourceID := range sources {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		threshold, err := s.expiryThreshold(ctx, sourceID, p, now)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if threshold.IsZero() {
			continue
		}
		res, err := s.expireSource(ctx, sourceID, threshold, p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		out = append(out, res)
	}
	return out, errors.Join(errs...)
}

// expiryThreshold is the last_seen_at before which the source's listings are
// gone: the later of the crawl-history rule (unseen for MinAge and since the
// start of the MissedRuns-th latest completed run that observed listings)
// and the MaxAge rule. Zero means nothing of the source qualifies.
func (s *Store) expiryThreshold(ctx context.Context, sourceID string, p ExpiryPolicy, now time.Time) (time.Time, error) {
	var hard time.Time
	if p.MaxAge > 0 {
		hard = now.Add(-p.MaxAge)
	}
	var src []struct {
		FrontierEnabled bool
	}
	if err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT frontier_enabled FROM sources WHERE id = ?`, sourceID).
		Scan(&src).Error; err != nil {
		return time.Time{}, fmt.Errorf("read source %s: %w", sourceID, err)
	}
	// A frontier source re-fetches no listing it already knows, so its
	// last_seen_at says nothing about the board; an unknown source has no
	// crawl history to go on. Only the MaxAge rule applies to either.
	if len(src) == 0 || src[0].FrontierEnabled {
		return hard, nil
	}
	var starts []time.Time
	if err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT started_at FROM crawl_runs
		WHERE source_id = ? AND status = 'completed' AND jobs_found > 0
		ORDER BY started_at DESC OFFSET ? LIMIT 1`, sourceID, p.MissedRuns-1).Scan(&starts).Error; err != nil {
		return time.Time{}, fmt.Errorf("read crawl history of source %s: %w", sourceID, err)
	}
	if len(starts) == 0 {
		return hard, nil
	}
	soft := now.Add(-p.MinAge)
	if starts[0].Before(soft) {
		soft = starts[0]
	}
	if soft.After(hard) {
		return soft, nil
	}
	return hard, nil
}

func (s *Store) expireSource(ctx context.Context, sourceID string, staleBefore time.Time, p ExpiryPolicy) (SourceExpiry, error) {
	res := SourceExpiry{SourceID: sourceID, StaleBefore: staleBefore}
	err := s.product()(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var locked bool
		if err := tx.Raw(`SELECT pg_try_advisory_xact_lock(hashtextextended('opportunities.expire:' || ?, 0))`, sourceID).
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
