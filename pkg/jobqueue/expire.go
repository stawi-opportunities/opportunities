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
const expiredHiddenReason = domain.HiddenSourceExpired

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
	// blocked or degraded source's listings are not aged out (their
	// staleness is the source's fault, not the listings'), and it would
	// otherwise bleed a slice per sweep without tripping the breaker. The
	// exceptions are a source a seed retirement paused and one that stayed
	// paused for MaxAge (no crawl run in it): nobody checks their listings
	// any more, so they age out. Zero disables the rule.
	MaxAge time.Duration
	// drain: the source is retired or long paused (sourceDrains); its expiry
	// skips the fraction breaker and takes at most MaxRows per sweep.
	drain bool
	// ClosedGrace: a source the crawl opt-out list has closed to the
	// crawler (sources.waiting_state opted_out) for this long, and whose latest crawl run in the last ClosedRecentRun
	// had that same outcome, is parked: recorded in closed_source_parks
	// with what a takedown would hide. Nothing is hidden automatically; an
	// operator releases it (ReleaseClosedSource). Only an active or
	// degraded source is considered. Zero disables the rule.
	ClosedGrace time.Duration
	// ClosedRecentRun is how recent the closed crawl run must be (default
	// 48h): a stale wait (a pause, an outage) never parks a source.
	ClosedRecentRun time.Duration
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
	if p.ClosedRecentRun <= 0 {
		p.ClosedRecentRun = 48 * time.Hour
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
	// The share rule must be reachable: a floor above the cap would let a
	// sweep hide up to the cap whatever the share.
	if p.MinRows > p.MaxRows {
		p.MinRows = p.MaxRows
	}
	// A source the per-source limits let through must fit in one sweep.
	if p.MaxTotal < p.MaxRows {
		p.MaxTotal = p.MaxRows
	}
	return p
}

// SourceExpiry is what the sweep found, and did, for one source.
type SourceExpiry struct {
	SourceID string `json:"source_id"`
	// StaleBefore is the last_seen_at before which the source's listings
	// count as gone.
	StaleBefore time.Time `json:"stale_before"`
	// Active and WouldExpire count the source's listings (canonicals).
	Active      int64 `json:"active"`
	WouldExpire int64 `json:"would_expire"`
	// Expired is how many were hidden (0 in dry-run, parked or skipped).
	Expired int64 `json:"expired"`
	// Parked: the breaker refused the sweep for this source.
	Parked bool `json:"parked"`
	// Skipped: another replica held the source's sweep lock.
	Skipped bool `json:"skipped"`
	// Deferred: hiding this source's listings would have taken the sweep
	// over MaxTotal; they wait for the next sweep.
	Deferred bool `json:"deferred"`
	// Drained: a retired or long paused source with more stale listings than one sweep
	// takes; this sweep hid the oldest MaxRows and the next ones go on.
	Drained bool `json:"drained,omitempty"`
	// Closed: the source is closed to the crawler past the grace period; it
	// was parked for an operator (closed_source_parks), nothing hidden.
	Closed bool `json:"closed"`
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
		if closed {
			res, err := s.parkClosedSource(ctx, sourceID, threshold, now)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			out = append(out, res)
			continue
		}
		sp := p
		// All listings of a retired or long paused source reach MaxAge
		// together, which the fraction breaker would park for ever. It
		// drains instead, MaxRows per sweep.
		if sp.drain, err = s.sourceDrains(ctx, sourceID, p.MaxAge, now); err != nil {
			errs = append(errs, err)
			continue
		}
		res, err := s.expireSource(ctx, sourceID, threshold, sp, int64(p.MaxTotal)-total, false)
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
		Drains              bool
	}
	if err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT frontier_enabled, status, needs_tuning, consecutive_failures,
		waiting_since, waiting_state, `+drainsSQL+` AS drains FROM sources WHERE id = ?`, p.MaxAge > 0, now.Add(-p.MaxAge), sourceID).Scan(&src).Error; err != nil {
		return time.Time{}, false, fmt.Errorf("read source %s: %w", sourceID, err)
	}
	// A source closed to the crawler (robots.txt, terms) past the grace
	// period: its listings can no longer be refreshed, so the ones last
	// seen before the wait began go.
	if len(src) == 1 && closedPastGrace(src[0].Status, src[0].WaitingState, src[0].WaitingSince, p.ClosedGrace, now) {
		recent, err := s.latestRunHadOutcome(ctx, sourceID, src[0].WaitingState, now.Add(-p.ClosedRecentRun))
		if err != nil {
			return time.Time{}, false, err
		}
		if recent {
			return *src[0].WaitingSince, true, nil
		}
		// A stale wait (no recent closed run): neither parked nor aged out.
		return time.Time{}, false, nil
	}
	var hard time.Time
	// MaxAge is a rolling window: only a healthy source ages out by it (see
	// ExpiryPolicy.MaxAge). An unknown source has nothing vouching for it.
	// Nor does a source crawled incrementally (any run within the MaxAge
	// window skipped entries by sitemap lastmod, crawl_runs.filtered): its
	// passes re-read only changed entries, so a live, unchanged listing is
	// not re-observed and would age out although it is still listed.
	// Nor does a source the crawler is waiting on (any waiting_state: a
	// closed source still in its grace period, or authorization_pending):
	// its crawls observe nothing, so every listing would age out.
	// A source a seed retirement paused (given up, or replaced by another
	// seed) is not coming back: its listings stay up until they age out by
	// MaxAge, rather than for ever. Nor is anybody checking the listings of
	// a source that stayed paused for MaxAge.
	if p.MaxAge > 0 && len(src) == 1 && src[0].WaitingState == "" &&
		(sourceHealthy(src[0].Status, src[0].NeedsTuning, src[0].ConsecutiveFailures) ||
			src[0].Drains) {
		incremental, err := s.recentRunFiltered(ctx, sourceID, now.Add(-p.MaxAge))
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
	// A window-feed source (newest postings only) never saw its whole board,
	// even in a run recorded complete before window feeds were recognised:
	// its crawl history says nothing about a listing it no longer shows.
	window, err := s.sourceIsWindowFeed(ctx, sourceID)
	if err != nil {
		return time.Time{}, false, err
	}
	if window {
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

// recentRunFiltered reports whether any of the source's crawl runs started
// since since skipped entries unchanged since the last crawl
// (crawl_runs.filtered), whatever the run's truncation reason.
func (s *Store) recentRunFiltered(ctx context.Context, sourceID string, since time.Time) (bool, error) {
	var n []int64
	if err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT count(*) FROM crawl_runs
		WHERE source_id = ? AND filtered AND started_at >= ?`, sourceID, since).Scan(&n).Error; err != nil {
		return false, fmt.Errorf("read crawl runs of source %s: %w", sourceID, err)
	}
	return len(n) == 1 && n[0] > 0, nil
}

// waitingOptedOut is the waiting state of a source on the opt-out list
// (the crawler's CodeOptedOut).
const waitingOptedOut = "opted_out"

// closedPastGrace: an active or degraded source that the opt-out list has
// closed to the crawler for at least grace (see ExpiryPolicy.ClosedGrace).
// robots.txt and site terms no longer close a source (2026-12-09).
func closedPastGrace(status, state string, since *time.Time, grace time.Duration, now time.Time) bool {
	if grace <= 0 || since == nil {
		return false
	}
	if status != string(domain.SourceActive) && status != string(domain.SourceDegraded) {
		return false
	}
	if state != waitingOptedOut {
		return false
	}
	return now.Sub(*since) >= grace
}

// latestRunHadOutcome reports whether the source's latest crawl run that
// started after since ended in outcome (a waiting run completes with its
// state as the truncation reason).
func (s *Store) latestRunHadOutcome(ctx context.Context, sourceID, outcome string, since time.Time) (bool, error) {
	var truncated []string
	if err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT truncated FROM crawl_runs
		WHERE source_id = ? AND started_at >= ? AND status IN ('completed','failed')
		ORDER BY started_at DESC LIMIT 1`, sourceID, since).Scan(&truncated).Error; err != nil {
		return false, fmt.Errorf("read latest crawl run of source %s: %w", sourceID, err)
	}
	return len(truncated) == 1 && truncated[0] == outcome, nil
}

// parkClosedSource records (or refreshes) the park of a closed source with
// what a takedown would hide; it hides nothing.
func (s *Store) parkClosedSource(ctx context.Context, sourceID string, waitingSince, now time.Time) (SourceExpiry, error) {
	res := SourceExpiry{SourceID: sourceID, StaleBefore: waitingSince, Parked: true, Closed: true}
	active, wouldHide, err := measureStaleLineage(s.product()(ctx, true).WithContext(ctx), sourceID, waitingSince)
	if err != nil {
		return res, fmt.Errorf("measure closed source %s: %w", sourceID, err)
	}
	res.Active, res.WouldExpire = active, wouldHide
	var state []string
	if err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT waiting_state FROM sources WHERE id = ?`, sourceID).
		Scan(&state).Error; err != nil || len(state) != 1 {
		return res, fmt.Errorf("read waiting state of source %s: %v", sourceID, err)
	}
	if err := s.db(ctx, false).WithContext(ctx).Exec(`INSERT INTO closed_source_parks
		(id, source_id, waiting_state, waiting_since, active, would_hide, parked_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (source_id) DO UPDATE SET waiting_state = EXCLUDED.waiting_state,
			waiting_since = EXCLUDED.waiting_since, active = EXCLUDED.active, would_hide = EXCLUDED.would_hide,
			updated_at = EXCLUDED.updated_at,
			parked_at = CASE WHEN closed_source_parks.released_at IS NOT NULL
				OR closed_source_parks.waiting_since <> EXCLUDED.waiting_since
				THEN EXCLUDED.parked_at ELSE closed_source_parks.parked_at END,
			released_at = CASE WHEN closed_source_parks.waiting_since <> EXCLUDED.waiting_since
				THEN NULL ELSE closed_source_parks.released_at END`,
		util.IDString(), sourceID, state[0], waitingSince, active, wouldHide, now, now, now).Error; err != nil {
		return res, fmt.Errorf("park closed source %s: %w", sourceID, err)
	}
	if wouldHide > 0 {
		util.Log(ctx).WithField("source_id", sourceID).WithField("waiting_state", state[0]).
			WithField("would_hide", wouldHide).WithField("active_listings", active).
			Info("catalog expiry: closed source parked for operator review; nothing hidden")
	}
	return res, nil
}

// ClosedSourcePark is one parked closed source.
type ClosedSourcePark = ClosedSourceParkRecord

// ListClosedSourceParks returns the parked closed sources not yet released.
func (s *Store) ListClosedSourceParks(ctx context.Context) ([]ClosedSourcePark, error) {
	var out []ClosedSourcePark
	if err := s.db(ctx, true).WithContext(ctx).Where("released_at IS NULL").Order("would_hide DESC, source_id").
		Find(&out).Error; err != nil {
		return nil, fmt.Errorf("list closed source parks: %w", err)
	}
	return out, nil
}

// closedReleaseCeiling bounds one operator release of a closed source.
const closedReleaseCeiling = 10000

// ReleaseClosedSource takes down, at an operator's request, the listings of
// a parked closed source last seen before its wait began (up to
// closedReleaseCeiling; the fraction breaker does not apply, the whole board
// is expected to go). It refuses a source that is not parked, or whose
// latest crawl is no longer closed (the park is stale).
func (s *Store) ReleaseClosedSource(ctx context.Context, sourceID, operator string, p ExpiryPolicy, now time.Time) (SourceExpiry, error) {
	if s == nil || s.db == nil {
		return SourceExpiry{}, errors.New("jobqueue: database is not configured")
	}
	p = p.withDefaults()
	var park []ClosedSourcePark
	if err := s.db(ctx, true).WithContext(ctx).Where("source_id = ? AND released_at IS NULL", sourceID).
		Find(&park).Error; err != nil {
		return SourceExpiry{}, fmt.Errorf("read park of source %s: %w", sourceID, err)
	}
	if len(park) == 0 {
		return SourceExpiry{}, fmt.Errorf("release closed source %s: %w", sourceID, ErrNotParked)
	}
	threshold, closed, err := s.expiryThreshold(ctx, sourceID, p, now.UTC())
	if err != nil {
		return SourceExpiry{}, err
	}
	if !closed {
		return SourceExpiry{}, fmt.Errorf("release closed source %s: %w", sourceID, ErrParkStale)
	}
	sp := p
	sp.Mode = ReconcileEnforce
	sp.MaxFraction, sp.MinRows, sp.MaxRows = 1, closedReleaseCeiling, closedReleaseCeiling
	res, err := s.expireSource(ctx, sourceID, threshold, sp, closedReleaseCeiling, false)
	if err != nil {
		return res, err
	}
	// The park stays open unless the sweep actually ran: another replica
	// holding the sweep lock, or a board over the ceiling, hid nothing.
	switch {
	case res.Skipped:
		return res, fmt.Errorf("release closed source %s: %w", sourceID, ErrReleaseBusy)
	case res.Parked || res.Deferred:
		return res, fmt.Errorf("release closed source %s (%d listings, ceiling %d): %w",
			sourceID, res.WouldExpire, closedReleaseCeiling, ErrReleaseTooLarge)
	}
	upd := s.db(ctx, false).WithContext(ctx).Exec(`UPDATE closed_source_parks
		SET released_at = ?, released_by = ?, released = ?, updated_at = ? WHERE source_id = ? AND released_at IS NULL`,
		now.UTC(), operator, res.Expired, now.UTC(), sourceID)
	if upd.Error != nil {
		return res, fmt.Errorf("record release of source %s: %w", sourceID, upd.Error)
	}
	if upd.RowsAffected == 0 {
		// Another operator released it meanwhile; their release stands.
		return res, fmt.Errorf("record release of source %s: %w", sourceID, ErrNotParked)
	}
	util.Log(ctx).WithField("source_id", sourceID).WithField("operator", operator).WithField("expired", res.Expired).
		Warn("catalog expiry: operator released a closed source; its listings were taken down")
	return res, nil
}

var (
	// ErrNotParked: the source has no unreleased closed-source park.
	ErrNotParked = errors.New("jobqueue: source is not parked as closed")
	// ErrParkStale: the source's latest crawl is no longer closed.
	ErrParkStale = errors.New("jobqueue: source is no longer closed; the park is stale")
	// ErrReleaseBusy: another replica held the source's sweep lock; nothing
	// was hidden and the park stays open. Retry.
	ErrReleaseBusy = errors.New("jobqueue: source sweep is running elsewhere; nothing was released")
	// ErrReleaseTooLarge: the source has more stale listings than one
	// release takes down; nothing was hidden and the park stays open.
	ErrReleaseTooLarge = errors.New("jobqueue: closed source is over the release ceiling; nothing was released")
)

// retiredSQL is true for a source (the sources row in scope) that a seed
// retirement paused and that has stayed paused since: the retirement is
// recorded in seed_retirements (paused) and the source still carries its
// marker in last_stopped_by. Any later status change (an operator's enable,
// start, pause or stop, a health transition) clears the marker
// (repository.withStatusChange), so a source an operator brought back and
// that was paused again for another reason is not retired.
const retiredSQL = `(sources.status = 'paused' AND EXISTS (SELECT 1 FROM seed_retirements sr
	WHERE sr.source_type = sources.type AND sr.base_url = sources.base_url AND sr.paused
	  AND sources.last_stopped_by = 'seed-retire:' || sr.retirement_id))`

// drainsSQL is true for a source (the sources row in scope) that is retired,
// or paused with no crawl run of any outcome since a cutoff: sources do not
// record when they were paused, and a paused source is not crawled, so its
// last run bounds the pause. Parameters: whether the second rule applies, and
// the cutoff.
const drainsSQL = `(` + retiredSQL + ` OR (? AND sources.status = 'paused' AND NOT EXISTS (
	SELECT 1 FROM crawl_runs cr WHERE cr.source_id = sources.id AND cr.started_at >= ?)))`

// sourceDrains reports whether nobody checks the source's listings any more:
// a seed retirement paused it (retiredSQL), or it has been paused for maxAge
// (0 disables that rule).
func (s *Store) sourceDrains(ctx context.Context, sourceID string, maxAge time.Duration, now time.Time) (bool, error) {
	var drains []bool
	if err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT `+drainsSQL+` FROM sources WHERE id = ?`,
		maxAge > 0, now.Add(-maxAge), sourceID).Scan(&drains).Error; err != nil {
		return false, fmt.Errorf("read source %s: %w", sourceID, err)
	}
	return len(drains) == 1 && drains[0], nil
}

// sourceHealthy: a source whose crawls can be trusted to refresh its listings.
func sourceHealthy(status string, needsTuning bool, consecutiveFailures int) bool {
	return status == string(domain.SourceActive) && !needsTuning && consecutiveFailures == 0
}

// expireSource sweeps one source; remaining is how many more listings the
// sweep may hide before the global cap.
//
// force bypasses the blast-radius breaker (an operator release, ReleaseExpiry).
func (s *Store) expireSource(ctx context.Context, sourceID string, staleBefore time.Time, p ExpiryPolicy, remaining int64, force bool) (SourceExpiry, error) {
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
		var chunk []string
		if p.drain && wouldHide > int64(p.MaxRows) {
			// This sweep takes the MaxRows oldest listings, the next
			// sweeps the rest.
			if chunk, err = oldestStale(tx, sourceID, staleBefore, p.MaxRows); err != nil {
				return err
			}
			res.Drained = true
			wouldHide = int64(len(chunk))
		}
		res.Active, res.WouldExpire = active, wouldHide
		res.Parked = !force && breakerParks(p, active, wouldHide)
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
		hidden, err := deactivateStaleLineageOf(tx, sourceID, staleBefore, staleBefore, expiredHiddenReason, chunk)
		if err != nil {
			return err
		}
		res.Expired = hidden
		return nil
	})
	if err != nil {
		return res, fmt.Errorf("expire stale listings of source %s: %w", sourceID, err)
	}
	if p.drain && res.Expired > 0 {
		util.Log(ctx).WithField("source_id", sourceID).WithField("expired", res.Expired).
			WithField("more_to_drain", res.Drained).WithField("stale_before", staleBefore).
			Info("catalog expiry: retired or long paused source draining; its listings age out")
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

// oldestStale lists the listings measureStaleLineage counts as would-hide,
// at most limit of them: the oldest by their last sighting, then id, so a run
// of equal timestamps still makes progress.
func oldestStale(tx *gorm.DB, sourceID string, staleBefore time.Time, limit int) ([]string, error) {
	var out []string
	if err := tx.Raw(`SELECT os.canonical_id FROM opportunity_sources os
		WHERE os.source_id = ? AND os.active AND os.last_seen_at < ?
		  AND NOT EXISTS (SELECT 1 FROM opportunity_sources keep
		    WHERE keep.canonical_id = os.canonical_id AND keep.active
		      AND (keep.source_id <> ? OR keep.last_seen_at >= ?))
		GROUP BY os.canonical_id
		ORDER BY min(os.last_seen_at), os.canonical_id
		LIMIT ?`,
		sourceID, staleBefore, sourceID, staleBefore, limit).Scan(&out).Error; err != nil {
		return nil, fmt.Errorf("list oldest stale listings: %w", err)
	}
	return out, nil
}

// ReleaseCeiling bounds an operator release of one source's expiry: even with
// the breaker bypassed, a release that would hide more listings than this is
// deferred (reported, nothing hidden).
const ReleaseCeiling = 10000

// ErrReleaseClosedSource: the source is closed to the crawler (robots.txt
// or its terms); its listings are released with ReleaseClosedSource.
var ErrReleaseClosedSource = errors.New("jobqueue: the source is closed to the crawler; release it as a closed source")

// ErrReleaseNeedsEnforce refuses a release while expiry is not enforcing.
var ErrReleaseNeedsEnforce = errors.New("jobqueue: expiry release needs expiry mode enforce")

// ReleaseExpiry runs the expiry of one source now with the blast-radius
// breaker bypassed: the operator reviewed the source's crawls and confirmed
// its listings are gone. The staleness rules (minimum age, missed runs,
// maximum age) still decide which listings qualify, and ReleaseCeiling caps
// the release.
func (s *Store) ReleaseExpiry(ctx context.Context, sourceID string, p ExpiryPolicy, now time.Time) (SourceExpiry, error) {
	if s == nil || s.db == nil {
		return SourceExpiry{}, errors.New("jobqueue: database is not configured")
	}
	p = p.withDefaults()
	if p.Mode != ReconcileEnforce {
		return SourceExpiry{}, ErrReleaseNeedsEnforce
	}
	threshold, closed, err := s.expiryThreshold(ctx, sourceID, p, now.UTC())
	if err != nil {
		return SourceExpiry{}, err
	}
	if closed {
		// A source closed to the crawler is parked by its own rule and
		// released through ReleaseClosedSource.
		return SourceExpiry{}, ErrReleaseClosedSource
	}
	if threshold.IsZero() {
		return SourceExpiry{SourceID: sourceID}, nil
	}
	res, err := s.expireSource(ctx, sourceID, threshold, p, ReleaseCeiling, true)
	if err == nil {
		util.Log(ctx).WithField("source_id", sourceID).WithField("expired", res.Expired).
			WithField("would_expire", res.WouldExpire).WithField("deferred", res.Deferred).
			Warn("catalog expiry: operator released the breaker for one source")
	}
	return res, err
}

// breakerParks is the blast-radius breaker: a sweep that would hide more than
// MaxRows of a source's listings, or at least MinRows and over MaxFraction of
// them, leaves the source alone.
func breakerParks(p ExpiryPolicy, active, wouldHide int64) bool {
	// A draining (retired or long paused) source is bounded by MaxRows only: its listings
	// all reach MaxAge together, so the fraction would always trip.
	return wouldHide > int64(p.MaxRows) ||
		(!p.drain && wouldHide >= int64(p.MinRows) && float64(wouldHide) > p.MaxFraction*float64(active))
}

// PreviewExpiry measures what a sweep with p would do at now, per source,
// without changing anything and without taking the per-source sweep locks:
// a preview never makes the worker's sweep skip a source. Counts can drift
// from a concurrent sweep's; it is a preview.
func (s *Store) PreviewExpiry(ctx context.Context, p ExpiryPolicy, now time.Time) ([]SourceExpiry, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("jobqueue: database is not configured")
	}
	p = p.withDefaults()
	now = now.UTC()
	var sources []string
	if err := s.product()(ctx, true).WithContext(ctx).Raw(`SELECT DISTINCT source_id FROM opportunity_sources
		WHERE active AND last_seen_at < ? ORDER BY source_id`, now.Add(-p.MinAge)).Scan(&sources).Error; err != nil {
		return nil, fmt.Errorf("list sources with stale listings: %w", err)
	}
	out := make([]SourceExpiry, 0, len(sources))
	var errs []error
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
		active, wouldHide, err := measureStaleLineage(s.product()(ctx, true).WithContext(ctx), sourceID, threshold)
		if err != nil {
			errs = append(errs, fmt.Errorf("preview source %s: %w", sourceID, err))
			continue
		}
		// The same rules as the sweep: a retired or long paused source
		// drains (MaxRows per sweep, never parked by the fraction breaker).
		sp := p
		if sp.drain, err = s.sourceDrains(ctx, sourceID, p.MaxAge, now); err != nil {
			errs = append(errs, err)
			continue
		}
		drained := sp.drain && wouldHide > int64(sp.MaxRows)
		if drained {
			wouldHide = int64(sp.MaxRows)
		}
		out = append(out, SourceExpiry{SourceID: sourceID, StaleBefore: threshold, Active: active,
			WouldExpire: wouldHide, Parked: !closed && breakerParks(sp, active, wouldHide), Closed: closed, Drained: drained})
	}
	return out, errors.Join(errs...)
}
