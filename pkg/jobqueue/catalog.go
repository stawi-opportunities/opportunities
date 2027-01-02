package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pitabwire/util"
	"github.com/rs/xid"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/backoff"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Catalog command kinds and outcomes.
const (
	CommandDeactivateSource = "deactivate_source"
	// CommandReconcileSource deactivates the listings of a source that its
	// latest completed full crawl did not observe (removed or expired on
	// the board). Recorded by the crawler, applied by the worker.
	CommandReconcileSource = "reconcile_source"

	// sourceStatusDisabled mirrors domain.SourceDisabled (operator stop).
	// Duplicated as a literal to keep jobqueue free of a domain import cycle.
	sourceStatusDisabled = "disabled"
)

// CommandOutcome reports what RunCatalogCommand did with a claimed command.
type CommandOutcome string

const (
	// CommandApplied: the catalog change was made.
	CommandApplied CommandOutcome = "applied"
	// CommandSuperseded: the source is no longer stopped; nothing to do.
	CommandSuperseded CommandOutcome = "superseded"
	// CommandDeferred: ingest work for the source is still in flight; the
	// command was put back and will be retried shortly.
	CommandDeferred CommandOutcome = "deferred"
	// CommandLostLease: another worker took the command over; this worker's
	// result was discarded.
	CommandLostLease CommandOutcome = "lost_lease"
	// CommandDryRun: reconcile_source in dry-run mode; the would-deactivate
	// counts were logged and recorded, nothing changed.
	CommandDryRun CommandOutcome = "dry_run"
	// CommandParked: the reconcile would deactivate more than the policy
	// allows; it is recorded dead (alerted on) and nothing changed, except
	// for listings missing for confirmedMissingDays, which are hidden.
	CommandParked CommandOutcome = "parked"
	// CommandAborted: ingest items of the crawl died, so the crawl did not
	// observe every listing it found; nothing changed.
	CommandAborted CommandOutcome = "aborted"
)

// CatalogCommand is a claimed row of catalog_commands.
type CatalogCommand struct {
	ID, Kind, SourceID, Reason, ClaimedBy string
	Attempt                               int
	CreatedAt                             time.Time
	// CutoffAt, RunID and JobsEmitted describe the crawl of a
	// reconcile_source (zero for other kinds).
	CutoffAt    *time.Time
	RunID       string
	JobsEmitted int
	// Force bypasses the reconcile blast-radius breaker (ForceReconcile).
	Force bool
	// Followup marks the one delayed re-sweep scheduled after an applied
	// deactivation (it does not schedule another).
	Followup bool
}

// commandDeferDelay is how long a command waits when ingest work for its
// source is still being processed.
const commandDeferDelay = 30 * time.Second

// minFollowupDelay is the floor for the post-deactivation sweep. The delay
// must exceed the ingest lease plus commit time so the sweep runs after any
// stalled writer has finished; see Store.followupDelay.
const minFollowupDelay = 10 * time.Minute

// WithIngestLease tells the store the worker's ingest lease so the follow-up
// sweep is scheduled comfortably after any lease-expired writer.
func (s *Store) WithIngestLease(lease time.Duration) *Store {
	if s != nil {
		s.ingestLease = lease
	}
	return s
}

func (s *Store) followupDelay() time.Duration {
	if d := 3 * s.ingestLease; d > minFollowupDelay {
		return d
	}
	return minFollowupDelay
}

// RequestSourceDeactivation records (on the crawl database) that every
// catalog listing of sourceID must be hidden. Safe to call repeatedly.
func (s *Store) RequestSourceDeactivation(ctx context.Context, sourceID, reason string) error {
	if s == nil || s.db == nil {
		return errors.New("jobqueue: database is not configured")
	}
	if sourceID == "" {
		return errors.New("jobqueue: source id is required")
	}
	// One pending request per source is enough: it re-reads the source and
	// sweeps everything when it runs. Avoids a pile of redundant commands
	// when many late writes re-request the same deactivation.
	return s.db(ctx, false).WithContext(ctx).Exec(`INSERT INTO catalog_commands
		(id, kind, source_id, reason)
		SELECT ?, ?, ?, ?
		WHERE NOT EXISTS (SELECT 1 FROM catalog_commands
			WHERE source_id = ? AND kind = ? AND status = 'pending' AND NOT followup)`,
		xid.New().String(), CommandDeactivateSource, sourceID, reason,
		sourceID, CommandDeactivateSource).Error
}

// ClaimCatalogCommand leases the oldest runnable command, or returns nil when
// there is none. Expired leases (crashed worker) are reclaimed. The claim is
// a conditional update that rechecks the runnable predicate at commit time,
// so concurrent workers never receive the same command.
func (s *Store) ClaimCatalogCommand(ctx context.Context, owner string, lease time.Duration) (*CatalogCommand, error) {
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	for attempt := 0; attempt < 1000; attempt++ {
		var rows []CatalogCommand
		err := s.db(ctx, false).WithContext(ctx).Raw(`WITH picked AS (
			SELECT id FROM catalog_commands
			WHERE (status = 'pending' AND available_at <= now())
			   OR (status = 'processing' AND lease_expires_at < now())
			ORDER BY available_at, created_at
			LIMIT 1
		)
		UPDATE catalog_commands c SET status='processing', attempt=c.attempt+1,
			lease_expires_at=now()+make_interval(secs => ?), claimed_by=?, updated_at=now()
		FROM picked WHERE c.id = picked.id
		  AND ((c.status = 'pending' AND c.available_at <= now())
		    OR (c.status = 'processing' AND c.lease_expires_at < now()))
		RETURNING c.id, c.kind, c.source_id, c.reason, c.claimed_by, c.attempt, c.followup, c.created_at, c.cutoff_at, c.run_id, c.jobs_emitted, c.force`,
			lease.Seconds(), owner).Scan(&rows).Error
		if err != nil {
			return nil, fmt.Errorf("claim catalog command: %w", err)
		}
		if len(rows) > 0 {
			return &rows[0], nil
		}
		var due bool
		if err := s.db(ctx, false).WithContext(ctx).Raw(`SELECT EXISTS (SELECT 1 FROM catalog_commands
			WHERE (status = 'pending' AND available_at <= now())
			   OR (status = 'processing' AND lease_expires_at < now()))`).Scan(&due).Error; err != nil {
			return nil, fmt.Errorf("claim catalog command: %w", err)
		}
		if !due {
			return nil, nil
		}
	}
	return nil, nil
}

// RunCatalogCommand applies a claimed command. Order matters for
// deactivate_source:
//  1. if the operator restarted the source since, the command is superseded;
//  2. while any ingest item of the source is mid-processing, defer — such an
//     item may have passed the stopped-source check before the stop and would
//     re-show listings if it committed after the deactivation;
//  3. hide the source's listings on the product database;
//  4. mark the command done, fenced on this worker still owning the lease.
//
// Items claimed after the stop are discarded by the worker (SourceStopped),
// so once step 2 passes no further write can resurrect the listings.
func (s *Store) RunCatalogCommand(ctx context.Context, cmd CatalogCommand) (CommandOutcome, error) {
	switch cmd.Kind {
	case CommandDeactivateSource:
	case CommandReconcileSource:
		return s.runReconcile(ctx, cmd)
	default:
		return "", fmt.Errorf("jobqueue: unknown catalog command kind %q", cmd.Kind)
	}
	stopped, err := s.SourceStopped(ctx, cmd.SourceID)
	if err != nil {
		return "", err
	}
	if !stopped {
		return s.finishCommand(ctx, cmd, "superseded", CommandSuperseded)
	}

	// Only items claimed before this command was created can have passed the
	// stopped-source check while the source was still active. Items claimed
	// later always see it stopped and are discarded, so they must not hold
	// the deactivation back (a large backlog would otherwise defer it until
	// the whole backlog drained). A reclaim resets claimed_at; a stale owner
	// of such an item is covered by the post-write re-check and the sweep.
	var inFlight int64
	if err := s.db(ctx, false).WithContext(ctx).Raw(
		`SELECT count(*) FROM job_ingest_queue
		 WHERE source_id = ? AND status = 'processing' AND claimed_at < ?`,
		cmd.SourceID, cmd.CreatedAt).Scan(&inFlight).Error; err != nil {
		return "", fmt.Errorf("count in-flight ingest: %w", err)
	}
	if inFlight > 0 {
		return s.deferCommand(ctx, cmd)
	}

	if err := s.DeactivateSource(ctx, cmd.SourceID, cmd.Reason); err != nil {
		return "", err
	}
	outcome, err := s.finishCommand(ctx, cmd, "done", CommandApplied)
	if err != nil || outcome != CommandApplied || cmd.Followup {
		return outcome, err
	}
	// Only the owner that completed the command schedules the sweep. A
	// worker that stalled past its lease can still commit a catalog write
	// after this point (and crash before its own re-check), so sweep once
	// more after such writes must have finished.
	if err := s.db(ctx, false).WithContext(ctx).Exec(`INSERT INTO catalog_commands
		(id, kind, source_id, reason, followup, available_at)
		VALUES (?, ?, ?, ?, true, now()+make_interval(secs => ?))`,
		xid.New().String(), cmd.Kind, cmd.SourceID, cmd.Reason, s.followupDelay().Seconds()).Error; err != nil {
		return CommandApplied, fmt.Errorf("deactivation applied; scheduling follow-up sweep failed: %w", err)
	}
	return CommandApplied, nil
}

// deferCommand puts a claimed command back for a later retry without burning
// one of its attempts.
func (s *Store) deferCommand(ctx context.Context, cmd CatalogCommand) (CommandOutcome, error) {
	res := s.db(ctx, false).WithContext(ctx).Exec(`UPDATE catalog_commands
		SET status='pending', attempt=attempt-1, available_at=now()+make_interval(secs => ?),
		    lease_expires_at=NULL, claimed_by=NULL, updated_at=now()
		WHERE id=? AND claimed_by=? AND status='processing'`,
		commandDeferDelay.Seconds(), cmd.ID, cmd.ClaimedBy)
	if res.Error != nil {
		return "", fmt.Errorf("defer catalog command: %w", res.Error)
	}
	if res.RowsAffected != 1 {
		return CommandLostLease, nil
	}
	return CommandDeferred, nil
}

// ReconcileRequest describes a crawl run whose complete pass of a source's
// board just ended.
type ReconcileRequest struct {
	SourceID, RunID string
	CrawlStartedAt  time.Time
	// JobsFound / JobsEmitted are the run's totals.
	JobsFound, JobsEmitted int
}

// ErrNothingObserved refuses a reconcile for a crawl that observed no
// listing: an empty, blocked or challenge-page crawl proves nothing about
// the board and must never deactivate it.
var ErrNothingObserved = errors.New("jobqueue: crawl observed no listings; not reconciling")

// RequestSourceReconcile records (on the crawl database) that a crawl run
// completed a full pass of the source's board, so listings it did not
// observe may be deactivated. The crawler holds only the crawl database; the
// dual-DB worker applies the command on the product database, under the
// ReconcilePolicy (enforced by default, within the blast-radius breaker).
func (s *Store) RequestSourceReconcile(ctx context.Context, r ReconcileRequest) error {
	if s == nil || s.db == nil {
		return errors.New("jobqueue: database is not configured")
	}
	if r.SourceID == "" || r.CrawlStartedAt.IsZero() {
		return errors.New("jobqueue: source id and crawl start are required")
	}
	if r.JobsFound <= 0 || r.JobsEmitted <= 0 {
		return ErrNothingObserved
	}
	if err := s.db(ctx, false).WithContext(ctx).Exec(`INSERT INTO catalog_commands
		(id, kind, source_id, reason, cutoff_at, run_id, jobs_emitted) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		xid.New().String(), CommandReconcileSource, r.SourceID, reconcileHiddenReason,
		r.CrawlStartedAt.UTC(), r.RunID, r.JobsEmitted).Error; err != nil {
		return fmt.Errorf("record reconcile request: %w", err)
	}
	return nil
}

const reconcileHiddenReason = domain.HiddenNotOnSource

// runReconcile applies reconcile_source:
//  1. a stopped source is superseded (its deactivation hides everything);
//  2. while ingest items of the crawl are pending, retrying or being
//     processed, defer: those listings were observed but their last_seen_at
//     is not written yet; if any of them died, abort: the crawl did not
//     observe everything it found;
//  3. count, on the product database, the source's active listings and those
//     the reconcile would hide (unseen since the crawl start minus the grace
//     period, and carried by no other fresh lineage);
//  4. park (dead, alerted) when that exceeds the policy's fraction or row
//     cap, hiding only the listings missing for confirmedMissingDays of
//     complete passes; record the counts and stop in dry-run mode; otherwise
//     deactivate;
//  5. finish, fenced on this worker still owning the lease.
func (s *Store) runReconcile(ctx context.Context, cmd CatalogCommand) (CommandOutcome, error) {
	if cmd.CutoffAt == nil || cmd.CutoffAt.IsZero() {
		return "", fmt.Errorf("jobqueue: reconcile command %s has no crawl cutoff", cmd.ID)
	}
	policy := s.reconcilePolicy()
	if policy.Mode == ReconcileOff {
		return s.finishCommandNote(ctx, cmd, "superseded", CommandSuperseded, "reconcile mode off")
	}
	stopped, err := s.SourceStopped(ctx, cmd.SourceID)
	if err != nil {
		return "", err
	}
	if stopped {
		return s.finishCommand(ctx, cmd, "superseded", CommandSuperseded)
	}
	// A window-feed source's pass never saw its whole board, whenever the
	// command was recorded (before window feeds were recognised, or by a
	// crawler not yet upgraded) and however it got here (ForceReconcile).
	window, err := s.sourceIsWindowFeed(ctx, cmd.SourceID)
	if err != nil {
		return "", err
	}
	if window {
		return s.finishCommandNote(ctx, cmd, "superseded", CommandSuperseded, windowFeedNote)
	}

	var q struct{ Queued, Dead int64 }
	scope, arg := `crawl_run_id = ?`, any(cmd.RunID)
	if cmd.RunID == "" {
		scope, arg = `created_at <= ?`, any(cmd.CreatedAt)
	}
	if err := s.db(ctx, false).WithContext(ctx).Raw(`SELECT
		count(*) FILTER (WHERE status IN ('pending','retry','processing')) AS queued,
		count(*) FILTER (WHERE status = 'dead') AS dead
		FROM job_ingest_queue WHERE source_id = ? AND `+scope, cmd.SourceID, arg).Scan(&q).Error; err != nil {
		return "", fmt.Errorf("count the crawl's ingest: %w", err)
	}
	if q.Dead > 0 {
		return s.finishCommandNote(ctx, cmd, "superseded", CommandAborted,
			fmt.Sprintf("aborted: %d ingest items of the crawl are dead", q.Dead))
	}
	if q.Queued > 0 {
		return s.deferCommand(ctx, cmd)
	}

	staleBefore, err := s.reconcileThreshold(ctx, cmd, policy)
	if err != nil {
		return "", err
	}
	limit := func(active, wouldHide int64) bool {
		if cmd.Force {
			return false // operator override (ForceReconcile)
		}
		return wouldHide > int64(policy.MaxRows) ||
			(wouldHide >= int64(policy.MinRows) && float64(wouldHide) > policy.MaxFraction*float64(active))
	}
	apply := policy.Mode == ReconcileEnforce
	// The run's unobserved listings are kept for 30 days (retention); a
	// reconcile of an older run would apply without them.
	if cmd.RunID != "" && time.Since(*cmd.CutoffAt) > MaxUnobservedRunAge {
		return s.finishCommandNote(ctx, cmd, "superseded", CommandAborted,
			fmt.Sprintf("aborted: the crawl started more than %s ago; what it saw but could not store may be gone", MaxUnobservedRunAge))
	}
	unobserved, tooMany, err := s.unobservedOf(ctx, cmd.RunID)
	if err != nil {
		return "", err
	}
	if tooMany {
		return s.finishCommandNote(ctx, cmd, "superseded", CommandAborted,
			fmt.Sprintf("aborted: the crawl could not store more than %d listings it saw", maxUnobservedPerRun))
	}
	confirmedBefore, err := s.confirmedMissingBefore(ctx, cmd, staleBefore)
	if err != nil {
		return "", err
	}
	impact, err := s.reconcileTx(ctx, reconcileInput{
		sourceID: cmd.SourceID, crawlStartedAt: *cmd.CutoffAt, staleBefore: staleBefore,
		confirmedBefore: confirmedBefore, maxConfirmed: policy.MaxRows, unobserved: unobserved,
		enforce: apply, parks: limit,
	})
	if errors.Is(err, errUnobservedAmbiguous) {
		util.Log(ctx).WithError(err).WithField("source_id", cmd.SourceID).WithField("run_id", cmd.RunID).
			Warn("catalog commands: source reconcile aborted; the crawl saw a listing it could not store or match")
		return s.finishCommandNote(ctx, cmd, "superseded", CommandAborted, "aborted: "+err.Error())
	}
	if err != nil {
		return "", err
	}
	log := util.Log(ctx).WithField("source_id", cmd.SourceID).WithField("run_id", cmd.RunID).
		WithField("active_listings", impact.active).WithField("would_deactivate", impact.wouldHide).
		WithField("jobs_emitted", cmd.JobsEmitted).WithField("stale_before", staleBefore).
		WithField("confirmed_missing", impact.confirmed)
	note := fmt.Sprintf("would deactivate %d of %d active listings", impact.wouldHide, impact.active)
	parked := !impact.applied && limit(impact.active, impact.wouldHide)
	switch {
	case !apply && parked:
		log.Warn("catalog commands: source reconcile dry-run would be parked by the blast-radius breaker")
		return s.finishCommandNote(ctx, cmd, "done", CommandDryRun, s.parkNote("dry-run: would park: "+note, policy))
	case !apply:
		log.Info("catalog commands: source reconcile dry-run")
		return s.finishCommandNote(ctx, cmd, "done", CommandDryRun, "dry-run: "+note)
	case parked:
		// Keep one parked reconcile per source: the newest describes the
		// current state of the board.
		if err := s.supersedeParked(ctx, cmd); err != nil {
			return "", err
		}
		if impact.confirmed > 0 {
			note += fmt.Sprintf("; hid the %d missing for %d days of complete passes", impact.confirmed, confirmedMissingDays)
		}
		log.Error("catalog commands: source reconcile parked by the blast-radius breaker; check the crawl, then ForceReconcile it or let the next pass retry")
		return s.finishCommandNote(ctx, cmd, "dead", CommandParked, s.parkNote("parked: "+note, policy))
	case !impact.applied:
		return "", fmt.Errorf("jobqueue: reconcile %s neither parked nor applied", cmd.ID)
	}
	// This pass settled the board: an older park no longer describes it.
	if err := s.supersedeParked(ctx, cmd); err != nil {
		return "", err
	}
	log.Info("catalog commands: source reconciled")
	return s.finishCommand(ctx, cmd, "done", CommandApplied)
}

// supersedeParked closes the source's parked reconciles of earlier passes
// than cmd's. Dead commands of another kind or outcome stay.
func (s *Store) supersedeParked(ctx context.Context, cmd CatalogCommand) error {
	if err := s.db(ctx, false).WithContext(ctx).Exec(`UPDATE catalog_commands
		SET status='superseded', updated_at=now()
		WHERE kind=? AND source_id=? AND status='dead' AND outcome=? AND id<>? AND cutoff_at <= ?`,
		CommandReconcileSource, cmd.SourceID, string(CommandParked), cmd.ID, *cmd.CutoffAt).Error; err != nil {
		return fmt.Errorf("supersede older parked reconciles: %w", err)
	}
	return nil
}

func (s *Store) parkNote(prefix string, p ReconcilePolicy) string {
	return fmt.Sprintf("%s (limits: more than %d rows, or at least %d rows and over %.0f%%)",
		prefix, p.MaxRows, p.MinRows, p.MaxFraction*100)
}

// reconcileThreshold is the last_seen_at before which a listing counts as
// gone: it must have been missed by MissedPasses consecutive complete passes
// (this one and the previous ones, recorded as reconcile_source commands)
// and be older than the grace period. Before enough complete passes exist,
// nothing qualifies.
//
// Retention: processed catalog_commands are deleted after 30 days
// (RetentionPolicy.DoneCommands), so a source whose complete passes are
// further apart than that never has a previous pass on record and is never
// reconciled.
func (s *Store) reconcileThreshold(ctx context.Context, cmd CatalogCommand, p ReconcilePolicy) (time.Time, error) {
	threshold := cmd.CutoffAt.Add(-p.Grace)
	if p.MissedPasses <= 1 {
		return threshold, nil
	}
	var prev []time.Time
	if err := s.db(ctx, false).WithContext(ctx).Raw(`SELECT cutoff_at FROM catalog_commands
		WHERE kind = ? AND source_id = ? AND id <> ? AND cutoff_at < ? AND outcome <> ?
		ORDER BY cutoff_at DESC OFFSET ? LIMIT 1`,
		CommandReconcileSource, cmd.SourceID, cmd.ID, *cmd.CutoffAt, string(CommandAborted), p.MissedPasses-2).
		Scan(&prev).Error; err != nil {
		return time.Time{}, fmt.Errorf("find previous complete passes: %w", err)
	}
	if len(prev) == 0 {
		return time.Time{}, nil // not enough complete passes yet: nothing is gone
	}
	if prev[0].Before(threshold) {
		threshold = prev[0]
	}
	return threshold, nil
}

// confirmedMissingDays: a listing missed by every complete pass on this many
// separate days is gone, and the blast-radius breaker no longer holds it back.
const confirmedMissingDays = 7

// confirmedMissingBefore is the last_seen_at before which a listing has been
// missing for confirmedMissingDays: at least that long, and since the first
// complete pass of the confirmedMissingDays-th latest day (UTC) that had one.
// Only passes that were measured count: a failed, blocked or empty crawl
// requests no reconcile, and an aborted one did not store all it saw. Days
// without a counted pass (an outage) do not count either. Zero while there
// are too few days.
func (s *Store) confirmedMissingBefore(ctx context.Context, cmd CatalogCommand, staleBefore time.Time) (time.Time, error) {
	var first []time.Time
	if err := s.db(ctx, false).WithContext(ctx).Raw(`SELECT min(cutoff_at) AS first FROM catalog_commands
		WHERE kind = ? AND source_id = ? AND (id = ? OR (cutoff_at < ? AND outcome IN ?))
		GROUP BY (cutoff_at AT TIME ZONE 'UTC')::date
		ORDER BY first DESC OFFSET ? LIMIT 1`,
		CommandReconcileSource, cmd.SourceID, cmd.ID, *cmd.CutoffAt,
		[]string{string(CommandApplied), string(CommandDryRun), string(CommandParked)}, confirmedMissingDays-1).
		Scan(&first).Error; err != nil {
		return time.Time{}, fmt.Errorf("find days with complete passes: %w", err)
	}
	if len(first) == 0 {
		return time.Time{}, nil
	}
	before := cmd.CutoffAt.Add(-confirmedMissingDays * 24 * time.Hour)
	for _, t := range []time.Time{first[0], staleBefore} {
		if t.Before(before) {
			before = t
		}
	}
	return before, nil
}

// reconcileInput is one reconcile for reconcileTx.
type reconcileInput struct {
	sourceID                    string
	crawlStartedAt, staleBefore time.Time
	// confirmedBefore (confirmedMissingBefore) selects what a parked
	// reconcile still hides, at most maxConfirmed listings.
	confirmedBefore time.Time
	maxConfirmed    int
	unobserved      []UnobservedListing
	enforce         bool
	parks           func(active, wouldHide int64) bool
}

// reconcileImpact is what reconcileTx measured and did.
type reconcileImpact struct {
	active, wouldHide int64
	// confirmed: listings hidden past the breaker.
	confirmed int64
	// applied: nothing is held back.
	applied bool
}

// reconcileTx measures, on the product primary and in one transaction with
// the write, the source's active listings (canonicals with an active lineage
// row from it) and how many a reconcile would hide (lineage last seen before
// staleBefore, and no other active lineage carries the listing). When
// enforcing within the breaker, the lineage is deactivated and the listings
// hidden in the same transaction; past the breaker, only the listings missing
// since confirmedBefore are.
//
// Listings the crawl saw but could not store (unobserved) are matched to the
// source's held lineage first, in the same transaction: a match counts as
// observed, so it is not taken down; one that might be a held listing it
// cannot match refuses the reconcile (errUnobservedAmbiguous).
func (s *Store) reconcileTx(ctx context.Context, in reconcileInput) (reconcileImpact, error) {
	var out reconcileImpact
	owner := xid.New().String()
	// Wait for (rather than skip) a sweep of the same source in flight, so
	// reconcile and retention expiry never interleave on one source.
	acquired, err := s.acquireSourceSweep(ctx, in.sourceID, owner, true)
	if err != nil {
		return reconcileImpact{}, fmt.Errorf("take source sweep lease: %w", err)
	}
	if !acquired {
		return reconcileImpact{}, fmt.Errorf("take source sweep lease: %w", ctx.Err())
	}
	defer s.releaseSourceSweep(ctx, in.sourceID, owner)
	err = s.product()(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := observeUnobserved(tx, in.sourceID, in.unobserved, in.crawlStartedAt, in.staleBefore); err != nil {
			return err
		}
		var err error
		if out.active, out.wouldHide, err = measureStaleLineage(tx, in.sourceID, in.staleBefore); err != nil {
			return fmt.Errorf("measure reconcile impact: %w", err)
		}
		if !in.enforce {
			// Roll back, so the listings observed above are counted as
			// seen without being written.
			return errReconcileNotApplied
		}
		if in.parks(out.active, out.wouldHide) {
			// Parked: the observations above are kept, so a listing the
			// crawl saw but could not store is not missing in later passes.
			confirmed, err := oldestStale(tx, in.sourceID, in.confirmedBefore, in.maxConfirmed)
			if err != nil {
				return err
			}
			out.confirmed = int64(len(confirmed))
			if out.confirmed < out.wouldHide {
				if out.confirmed == 0 {
					return nil
				}
				_, err = deactivateStaleLineageOf(tx, in.sourceID, in.crawlStartedAt, in.confirmedBefore, reconcileHiddenReason, confirmed)
				return err
			}
		}
		out.applied = true
		return reconcileWrites(tx, in.sourceID, in.crawlStartedAt, in.staleBefore)
	})
	if errors.Is(err, errReconcileNotApplied) {
		return out, nil
	}
	if err != nil {
		return reconcileImpact{}, fmt.Errorf("reconcile source %s: %w", in.sourceID, err)
	}
	return out, nil
}

// errReconcileNotApplied rolls back a dry-run reconcile transaction: it must
// change nothing.
var errReconcileNotApplied = errors.New("reconcile measured, not applied")

// ForceReconcile re-queues a parked reconcile_source with the blast-radius
// breaker bypassed (the operator reviewed the crawl, e.g. the initial
// backlog clean-up). The grace period and the missed-passes rule still apply.
func (s *Store) ForceReconcile(ctx context.Context, commandID string) error {
	res := s.db(ctx, false).WithContext(ctx).Exec(`UPDATE catalog_commands
		SET force=true, status='pending', attempt=0, available_at=now(), last_error=NULL,
		    lease_expires_at=NULL, claimed_by=NULL, updated_at=now()
		WHERE id=? AND kind=? AND status='dead'`, commandID, CommandReconcileSource)
	if res.Error != nil {
		return fmt.Errorf("force reconcile %s: %w", commandID, res.Error)
	}
	if res.RowsAffected != 1 {
		return fmt.Errorf("force reconcile %s: %w", commandID, ErrCommandNotParked)
	}
	return nil
}

// ErrCommandNotParked: ForceReconcile found no parked (dead)
// reconcile_source with that id.
var ErrCommandNotParked = errors.New("no parked reconcile_source with that id")

// finishCommandNote finishes a command and records note in last_error (the
// operator-visible explanation of a dry-run, parked or aborted outcome).
func (s *Store) finishCommandNote(ctx context.Context, cmd CatalogCommand, status string, outcome CommandOutcome, note string) (CommandOutcome, error) {
	res := s.db(ctx, false).WithContext(ctx).Exec(`UPDATE catalog_commands
		SET status=?, outcome=?, processed_at=now(), lease_expires_at=NULL, last_error=?, updated_at=now()
		WHERE id=? AND claimed_by=? AND status='processing'`, status, string(outcome), note, cmd.ID, cmd.ClaimedBy)
	if res.Error != nil {
		return "", fmt.Errorf("finish catalog command: %w", res.Error)
	}
	if res.RowsAffected != 1 {
		return CommandLostLease, nil
	}
	return outcome, nil
}

// CommandBacklog reports catalog commands needing attention: dead ones, and
// operator stops (deactivate_source) pending longer than staleAfter. A
// reconcile_source legitimately waits while its crawl's ingest drains, so it
// is not counted as stale.
func (s *Store) CommandBacklog(ctx context.Context, staleAfter time.Duration) (dead, stale int64, err error) {
	var row struct{ Dead, Stale int64 }
	err = s.db(ctx, true).WithContext(ctx).Raw(`SELECT
		count(*) FILTER (WHERE status = 'dead') AS dead,
		count(*) FILTER (WHERE kind = 'deactivate_source' AND status IN ('pending','processing') AND created_at < now() - make_interval(secs => ?)) AS stale
		FROM catalog_commands WHERE status IN ('dead','pending','processing')`, staleAfter.Seconds()).Scan(&row).Error
	return row.Dead, row.Stale, err
}

func (s *Store) finishCommand(ctx context.Context, cmd CatalogCommand, status string, outcome CommandOutcome) (CommandOutcome, error) {
	res := s.db(ctx, false).WithContext(ctx).Exec(`UPDATE catalog_commands
		SET status=?, outcome=?, processed_at=now(), lease_expires_at=NULL, last_error=NULL, updated_at=now()
		WHERE id=? AND claimed_by=? AND status='processing'`, status, string(outcome), cmd.ID, cmd.ClaimedBy)
	if res.Error != nil {
		return "", fmt.Errorf("finish catalog command: %w", res.Error)
	}
	if res.RowsAffected != 1 {
		return CommandLostLease, nil
	}
	return outcome, nil
}

// FailCatalogCommand records a failed attempt: retried with backoff, dead
// after maxAttempts. Fenced on the claim so a stale worker cannot overwrite
// a newer owner's state.
func (s *Store) FailCatalogCommand(ctx context.Context, cmd CatalogCommand, cause error, maxAttempts int) error {
	if maxAttempts <= 0 {
		maxAttempts = 20
	}
	status := "pending"
	if cmd.Attempt >= maxAttempts {
		status = "dead"
	}
	delay := backoff.Jittered(2*time.Second, 15*time.Minute, cmd.Attempt).Seconds()
	msg := cause.Error()
	if len(msg) > 2000 {
		msg = msg[:2000]
	}
	return s.db(ctx, false).WithContext(ctx).Exec(`UPDATE catalog_commands
		SET status=?, available_at=now()+make_interval(secs => ?), last_error=?,
		    lease_expires_at=NULL, claimed_by=NULL, updated_at=now()
		WHERE id=? AND claimed_by=? AND status='processing'`,
		status, delay, msg, cmd.ID, cmd.ClaimedBy).Error
}

// SourceStopped reports whether the crawl-plane source has been stopped by an
// operator (status 'disabled'). An unknown source is not stopped.
func (s *Store) SourceStopped(ctx context.Context, sourceID string) (bool, error) {
	if sourceID == "" {
		return false, nil
	}
	var status []string
	if err := s.db(ctx, false).WithContext(ctx).Raw(
		`SELECT status FROM sources WHERE id = ?`, sourceID).Scan(&status).Error; err != nil {
		return false, fmt.Errorf("load source status: %w", err)
	}
	return len(status) == 1 && status[0] == sourceStatusDisabled, nil
}

// Discard terminally drops a claimed item without touching the catalog (its
// source was stopped). Fenced on the item still being processing.
func (s *Store) Discard(ctx context.Context, item Item, reason string) error {
	return s.db(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Exec(`UPDATE job_ingest_queue SET status='rejected', last_error=?,
			lease_expires_at=NULL, claimed_by=NULL, updated_at=now()
			WHERE id=? AND status='processing' AND claimed_by=?`, reason, item.ID, item.ClaimedBy)
		if res.Error != nil {
			return fmt.Errorf("discard queue item: %w", res.Error)
		}
		if res.RowsAffected != 1 {
			return ErrLostLease
		}
		return appendEvent(tx, item.ID, item.VariantID, item.SourceID, "discarded", item.Attempt,
			fmt.Sprintf(`{"reason":%q}`, reason))
	})
}

// CatalogCommandView is a catalog command as the admin UI lists it.
type CatalogCommandView struct {
	ID          string     `json:"id"`
	Kind        string     `json:"kind"`
	SourceID    string     `json:"source_id"`
	Status      string     `json:"status"`
	Outcome     string     `json:"outcome"`
	Reason      string     `json:"reason"`
	RunID       string     `json:"run_id"`
	JobsEmitted int        `json:"jobs_emitted"`
	Force       bool       `json:"force"`
	Attempt     int        `json:"attempt"`
	LastError   *string    `json:"last_error"`
	CutoffAt    *time.Time `json:"cutoff_at"`
	CreatedAt   time.Time  `json:"created_at"`
	ProcessedAt *time.Time `json:"processed_at"`
}

// ListCatalogCommands lists catalog commands newest first, optionally
// filtered by status and kind (limit 1..200).
func (s *Store) ListCatalogCommands(ctx context.Context, status, kind string, limit int) ([]CatalogCommandView, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	q := s.db(ctx, true).WithContext(ctx).Model(&CatalogCommandRecord{})
	if status != "" {
		q = q.Where("status = ?", status)
	}
	if kind != "" {
		q = q.Where("kind = ?", kind)
	}
	var out []CatalogCommandView
	if err := q.Order("created_at DESC").Limit(limit).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("list catalog commands: %w", err)
	}
	return out, nil
}

// CatalogCommandByID loads one command (nil when absent).
func (s *Store) CatalogCommandByID(ctx context.Context, id string) (*CatalogCommandView, error) {
	var out []CatalogCommandView
	if err := s.db(ctx, true).WithContext(ctx).Model(&CatalogCommandRecord{}).
		Where("id = ?", id).Limit(1).Find(&out).Error; err != nil {
		return nil, fmt.Errorf("load catalog command %s: %w", id, err)
	}
	if len(out) == 0 {
		return nil, nil
	}
	return &out[0], nil
}
