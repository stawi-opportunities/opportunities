// pkg/frontier/postgres.go — Postgres implementation of Frontier.
//
// Pool factory follows the same shape as every repository in
// pkg/repository (func(ctx, readOnly bool) *gorm.DB). The hot
// path Dequeue claims hosts and URLs with conditional updates inside a
// transaction; concurrent workers race on the same versioned rows and
// never double-claim.
//
// PrepareStmt is disabled on the dequeue query: pgbouncer in
// transaction pooling mode collides on cached statement names
// across pooled connections (SQLSTATE 08P01). Mirrors the pattern
// at pkg/repository/source.go (LoadSignals).
package frontier

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/rs/xid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/pkg/backoff"
)

// PoolFn matches the GORM pool shape used by every other
// repository in this codebase. readOnly=true selects the
// read replica when one is configured.
type PoolFn func(ctx context.Context, readOnly bool) *gorm.DB

// PostgresFrontier is the production Frontier. Construct via
// NewPostgresFrontier(pool); the zero value is unusable.
type PostgresFrontier struct {
	db PoolFn

	// MaxBackoff caps the exponential schedule the Fail path uses
	// to compute next_attempt_at. Default 1h; smaller values are
	// useful in tests to keep retries observable.
	MaxBackoff time.Duration

	// BackoffBase is the first retry delay (2^0 * base). Default
	// 30s. Tests can shrink it to keep the suite snappy.
	BackoffBase time.Duration

	// OnEnqueue, if set, is called once per newly-inserted URL
	// after the row commits. Frame events are wired by the caller
	// (apps/crawler, apps/frontier-worker) so pkg/frontier stays
	// transport-agnostic. Errors are logged by the caller; the
	// frontier doesn't retry the emit.
	OnEnqueue func(ctx context.Context, u URL)
}

// NewPostgresFrontier wires a Frontier against the supplied GORM
// pool factory.
func NewPostgresFrontier(db PoolFn) *PostgresFrontier {
	return &PostgresFrontier{
		db:          db,
		MaxBackoff:  1 * time.Hour,
		BackoffBase: 30 * time.Second,
	}
}

// row is the GORM-mapped struct for url_frontier. Kept private —
// callers interact with frontier.URL.
type row struct {
	URLID            string     `gorm:"column:url_id;primaryKey;type:varchar(20)"`
	CanonicalURL     string     `gorm:"column:canonical_url;type:text;not null"`
	CanonicalURLHash string     `gorm:"column:canonical_url_hash;type:bpchar(64);not null;uniqueIndex"`
	Host             string     `gorm:"column:host;type:text;not null"`
	SourceID         string     `gorm:"column:source_id;type:varchar(20);not null"`
	Priority         float64    `gorm:"column:priority;not null;default:0.5;index:idx_url_frontier_dequeue,priority:2,sort:desc,where:state = 'pending'"`
	State            string     `gorm:"column:state;type:text;not null;default:pending;index:idx_url_frontier_dequeue,priority:1,where:state = 'pending'"`
	Attempts         int        `gorm:"column:attempts;not null;default:0"`
	LastError        string     `gorm:"column:last_error"`
	EnqueuedAt       time.Time  `gorm:"column:enqueued_at;not null;default:now();index:idx_url_frontier_dequeue,priority:3,where:state = 'pending'"`
	ClaimedAt        *time.Time `gorm:"column:claimed_at"`
	ClaimedBy        string     `gorm:"column:claimed_by"`
	CompletedAt      *time.Time `gorm:"column:completed_at"`
	NextAttemptAt    *time.Time `gorm:"column:next_attempt_at"`
	Metadata         []byte     `gorm:"column:metadata;type:jsonb;not null;default:'{}'"`
	// Deferrals counts Defer calls since the URL was last fetched; past
	// MaxDeferrals the URL is dropped (state failed).
	Deferrals int `gorm:"column:deferrals;not null;default:0"`
}

// TableName binds row → url_frontier so GORM doesn't pluralise.
func (row) TableName() string { return "url_frontier" }

// hostStateRow mirrors host_state for the dequeue UPDATE inside
// the txn. We never SELECT it through GORM; this struct exists so
// AutoMigrate in tests can shape the table.
type hostStateRow struct {
	Host           string     `gorm:"column:host;primaryKey;type:text"`
	WindowMinutes  int        `gorm:"column:window_minutes;not null;default:1"`
	LastRequestAt  *time.Time `gorm:"column:last_request_at"`
	NextEligibleAt *time.Time `gorm:"column:next_eligible_at"`
	OkCount24H     int        `gorm:"column:ok_count_24h;not null;default:0"`
	ErrCount24H    int        `gorm:"column:err_count_24h;not null;default:0"`
	ConcurrencyMax int        `gorm:"column:concurrency_max;not null;default:1"`
	ConcurrencyNow int        `gorm:"column:concurrency_now;not null;default:0"`
}

// TableName binds hostStateRow → host_state.
func (hostStateRow) TableName() string { return "host_state" }

// Schema returns the slice of models AutoMigrate needs to shape
// the queue + politeness tables. Production and integration tests use the
// same GORM-owned schema.
func Schema() []any {
	return []any{&row{}, &hostStateRow{}}
}

// hashCanonical is the dedup key. sha256 over the canonicalized URL
// (lower-cased scheme+host, tracking params stripped, query sorted,
// fragment + trailing slash removed) so URLs that differ only by those
// cosmetic facets dedup to a single frontier row. The migration enforces
// uniqueness so a race between two Enqueue calls always lands at most
// one row. Callers must pass the already-canonicalized URL.
func hashCanonical(canonical string) string {
	sum := sha256.Sum256([]byte(canonical))
	return hex.EncodeToString(sum[:])
}

// ensureHost upserts a host_state row so the Dequeue JOIN always
// finds the host. Idempotent — duplicate inserts fall through.
func ensureHost(tx *gorm.DB, host string) error {
	hs := hostStateRow{
		Host:           host,
		WindowMinutes:  1,
		ConcurrencyMax: 1,
	}
	return tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "host"}},
		DoNothing: true,
	}).Create(&hs).Error
}

// Enqueue inserts each URL, dedup'ing on canonical_url_hash. For
// duplicates we keep the higher of (existing.priority, new.priority)
// and leave state untouched. Per-row validation failures don't fail
// the whole batch — the returned slice carries the IDs of every row
// that successfully made it through (insert or merge), and the err
// is non-nil if any row was rejected.
func (f *PostgresFrontier) Enqueue(ctx context.Context, urls []URL) ([]EnqueueResult, error) {
	if len(urls) == 0 {
		return nil, nil
	}
	results := make([]EnqueueResult, 0, len(urls))
	var firstErr error

	db := f.db(ctx, false)
	for _, u := range urls {
		// Canonicalize so the stored canonical_url and its dedup hash
		// are the normalized form regardless of what the caller passed.
		canonical := CanonicalizeURL(u.CanonicalURL)
		host := u.Host
		if host == "" {
			host = HostOf(canonical)
		}
		if canonical == "" || host == "" {
			if firstErr == nil {
				firstErr = fmt.Errorf("%w: %q", ErrInvalidURL, canonical)
			}
			continue
		}

		id := u.URLID
		if id == "" {
			id = xid.New().String()
		}
		metadata := u.Metadata
		if len(metadata) == 0 {
			metadata = []byte("{}")
		}

		hash := hashCanonical(canonical)
		newRow := row{
			URLID:            id,
			CanonicalURL:     canonical,
			CanonicalURLHash: hash,
			Host:             host,
			SourceID:         u.SourceID,
			Priority:         u.Priority,
			State:            string(StatePending),
			Metadata:         metadata,
		}

		var (
			inserted    bool
			persistedID string
		)
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := ensureHost(tx, host); err != nil {
				return err
			}

			// INSERT ... ON CONFLICT DO NOTHING in a single shot.
			// Postgres aborts the surrounding txn on a plain
			// constraint violation (SQLSTATE 25P02), so we
			// cannot use a bare INSERT + fallback SELECT — the
			// fallback SELECT would fail with "current
			// transaction is aborted". ON CONFLICT keeps the
			// txn healthy and lets us inspect RowsAffected to
			// branch into the priority-merge path.
			ins := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "canonical_url_hash"}},
				DoNothing: true,
			}).Create(&newRow)
			if ins.Error != nil {
				return ins.Error
			}
			if ins.RowsAffected == 1 {
				inserted = true
				persistedID = newRow.URLID
				return nil
			}

			// Duplicate path: look up the existing row + maybe
			// bump priority. State stays untouched so in-flight
			// URLs aren't reset by a re-discovery.
			var existing row
			if err := tx.Where("canonical_url_hash = ?", hash).First(&existing).Error; err != nil {
				return err
			}
			persistedID = existing.URLID
			if u.Priority > existing.Priority {
				if err := tx.Model(&row{}).
					Where("url_id = ?", existing.URLID).
					Update("priority", u.Priority).Error; err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}

		results = append(results, EnqueueResult{
			URLID:    persistedID,
			Inserted: inserted,
		})

		// Wake-up signal — only for net-new rows. Re-enqueues of an
		// existing canonical URL just bump priority; emitting on
		// those would flood the worker with no-op nudges.
		if inserted && f.OnEnqueue != nil {
			f.OnEnqueue(ctx, URL{
				URLID:        persistedID,
				CanonicalURL: canonical,
				Host:         host,
				SourceID:     u.SourceID,
				Priority:     u.Priority,
				State:        StatePending,
				EnqueuedAt:   time.Now().UTC(),
				Metadata:     metadata,
			})
		}
	}
	return results, firstErr
}

// Dequeue claims up to n URLs without database locks. A host's concurrency
// slot is reserved by a conditional update of host_state, then the
// top-priority pending URL of that host is claimed by a conditional update of
// url_frontier. A worker that loses either race retries the next candidate;
// two workers therefore never claim the same URL or exceed the host's
// politeness window.
//
// URLs of operator-stopped sources (sources.status = disabled) are never
// claimed. The stop parks the source's pending URLs (ParkSource) so they
// leave this index; the NOT EXISTS guard covers URLs enqueued while stopped.
// Enable unparks them (UnparkSource).
const dequeuePickHostSQL = `
SELECT h.host
FROM   host_state h
WHERE  (h.next_eligible_at IS NULL OR h.next_eligible_at <= now())
  AND  h.concurrency_now < h.concurrency_max
  AND  EXISTS (
       SELECT 1 FROM url_frontier f
        WHERE f.host = h.host
          AND f.state = 'pending'
          AND (f.next_attempt_at IS NULL OR f.next_attempt_at <= now())
          AND NOT EXISTS (SELECT 1 FROM sources s WHERE s.id = f.source_id AND s.status = 'disabled')
       )
ORDER BY (
    SELECT max(f.priority) FROM url_frontier f
     WHERE f.host = h.host
       AND f.state = 'pending'
       AND (f.next_attempt_at IS NULL OR f.next_attempt_at <= now())
       AND NOT EXISTS (SELECT 1 FROM sources s WHERE s.id = f.source_id AND s.status = 'disabled')
   ) DESC NULLS LAST
LIMIT 1
`

const dequeuePickURLSQL = `
SELECT f.url_id, f.canonical_url, f.host, f.source_id, f.priority,
       f.state, f.attempts, f.enqueued_at, f.metadata
FROM   url_frontier f
WHERE  f.host = ?
  AND  f.state = 'pending'
  AND  (f.next_attempt_at IS NULL OR f.next_attempt_at <= now())
  AND  NOT EXISTS (SELECT 1 FROM sources s WHERE s.id = f.source_id AND s.status = 'disabled')
ORDER BY f.priority DESC, f.enqueued_at ASC
LIMIT  1
`

// staleLeaseSeconds is the in_flight lease: a claim older than this is
// treated as abandoned (worker crashed) and reclaimed. It must be safely
// greater than the worker's per-URL deadline (6m: httpx retries capped at
// ~90s + ~5m inference + overhead) so a live-but-slow worker always
// finishes before its claim is reclaimed — reclaiming a live claim would
// double-process the URL. 15m gives comfortable margin over the 6m
// per-URL deadline: per-URL-deadline (6m) < lease (15m).
const staleLeaseSeconds = 900

// reclaimStaleSQL recovers work abandoned by a crashed/redeployed
// worker. A claim is a lease: the worker sets state='in_flight' +
// claimed_at and bumps host_state.concurrency_now. If the pod dies
// before Complete/Fail (e.g. a rolling redeploy mid-fetch), the row
// stays in_flight forever AND concurrency_now stays incremented —
// which, at concurrency_max=1, permanently deadlocks every future
// Dequeue for that host. This resets such rows to pending and
// decrements each host's counter by the number reclaimed, all in one
// statement (a data-modifying CTE feeding the host_state UPDATE).
const reclaimStaleSQL = `
WITH reclaimed AS (
    UPDATE url_frontier
       SET state = 'pending', claimed_by = NULL, claimed_at = NULL
     WHERE state = 'in_flight'
       AND claimed_at < now() - make_interval(secs => ?)
    RETURNING host
), counts AS (
    SELECT host, count(*) AS n FROM reclaimed GROUP BY host
)
UPDATE host_state h
   SET concurrency_now = GREATEST(h.concurrency_now - c.n, 0)
  FROM counts c
 WHERE h.host = c.host
`

// Dequeue claims up to n URLs. Each URL is claimed in its own short
// transaction: a host's concurrency slot is reserved by a conditional update
// of host_state, then the host's top-priority pending URL is claimed by a
// conditional update of url_frontier. A worker that loses either race
// retries the next candidate; two workers therefore never claim the same URL,
// exceed the host's politeness window or hold locks for multiple hosts.
// Returns the URLs claimed; empty result + nil error means "queue empty /
// all eligible rows already in-flight" — the worker loop should idle.
func (f *PostgresFrontier) Dequeue(ctx context.Context, n int, workerID string) ([]URL, error) {
	if n <= 0 {
		return nil, nil
	}
	out := make([]URL, 0, n)

	// Reclaim leases abandoned by crashed/redeployed workers before
	// claiming new work — otherwise a stuck in_flight row + its
	// concurrency_now increment deadlock the host.
	if err := f.db(ctx, false).
		Session(&gorm.Session{PrepareStmt: false}).
		Exec(reclaimStaleSQL, staleLeaseSeconds).Error; err != nil {
		return nil, fmt.Errorf("frontier reclaim stale: %w", err)
	}

	for len(out) < n {
		var claimed *URL
		retry := false
		err := f.db(ctx, false).
			Session(&gorm.Session{PrepareStmt: false}).
			Transaction(func(tx *gorm.DB) error {
				var host string
				if err := tx.Raw(dequeuePickHostSQL).Scan(&host).Error; err != nil {
					return fmt.Errorf("frontier dequeue host-select: %w", err)
				}
				if host == "" {
					return nil
				}
				var gotHost string
				if err := tx.Raw(`
UPDATE host_state
   SET concurrency_now  = concurrency_now + 1,
       last_request_at  = now(),
       next_eligible_at = now() + (window_minutes || ' minutes')::interval
 WHERE host = ?
   AND (next_eligible_at IS NULL OR next_eligible_at <= now())
   AND concurrency_now < concurrency_max
RETURNING host`, host).Scan(&gotHost).Error; err != nil {
					return fmt.Errorf("frontier dequeue host-claim: %w", err)
				}
				if gotHost == "" {
					retry = true
					return nil
				}
				var picked row
				if err := tx.Raw(dequeuePickURLSQL, host).Scan(&picked).Error; err != nil {
					return fmt.Errorf("frontier dequeue pick url: %w", err)
				}
				if picked.URLID == "" {
					if err := tx.Exec(`UPDATE host_state
						SET concurrency_now = GREATEST(concurrency_now - 1, 0), next_eligible_at = NULL
						WHERE host = ?`, host).Error; err != nil {
						return fmt.Errorf("frontier dequeue release host: %w", err)
					}
					retry = true
					return nil
				}
				now := time.Now().UTC().Truncate(time.Microsecond)
				var got row
				if err := tx.Raw(`
UPDATE url_frontier f
   SET state = 'in_flight', claimed_at = ?, claimed_by = ?, attempts = attempts + 1
 WHERE f.url_id = ?
   AND f.state = 'pending'
   AND (f.next_attempt_at IS NULL OR f.next_attempt_at <= now())
   AND NOT EXISTS (SELECT 1 FROM sources s WHERE s.id = f.source_id AND s.status = 'disabled')
RETURNING f.url_id, f.canonical_url, f.host, f.source_id, f.priority,
          f.state, f.attempts, f.enqueued_at, f.metadata`, now, workerID, picked.URLID).Scan(&got).Error; err != nil {
					return fmt.Errorf("frontier dequeue claim url: %w", err)
				}
				if got.URLID == "" {
					if err := tx.Exec(`UPDATE host_state
						SET concurrency_now = GREATEST(concurrency_now - 1, 0), next_eligible_at = NULL
						WHERE host = ?`, host).Error; err != nil {
						return fmt.Errorf("frontier dequeue release host: %w", err)
					}
					retry = true
					return nil
				}
				claimedAt := now
				claimed = &URL{
					URLID:        got.URLID,
					CanonicalURL: got.CanonicalURL,
					Host:         got.Host,
					SourceID:     got.SourceID,
					Priority:     got.Priority,
					State:        StateInFlight,
					Attempts:     got.Attempts,
					EnqueuedAt:   got.EnqueuedAt,
					ClaimedAt:    &claimedAt,
					Metadata:     got.Metadata,
				}
				return nil
			})
		if err != nil {
			return nil, err
		}
		if claimed != nil {
			out = append(out, *claimed)
			continue
		}
		if !retry {
			break
		}
	}
	return out, nil
}

// ParkSource moves a stopped source's pending URLs to parked, taking them out
// of the pending-only dequeue index. Returns the number parked.
func (f *PostgresFrontier) ParkSource(ctx context.Context, sourceID string) (int64, error) {
	res := f.db(ctx, false).Model(&row{}).
		Where("source_id = ? AND state = ?", sourceID, string(StatePending)).
		Update("state", string(StateParked))
	return res.RowsAffected, res.Error
}

// UnparkSource returns a restarted source's parked URLs to pending. Parked is
// only ever set by ParkSource, so every parked row of the source is ours.
func (f *PostgresFrontier) UnparkSource(ctx context.Context, sourceID string) (int64, error) {
	res := f.db(ctx, false).Model(&row{}).
		Where("source_id = ? AND state = ?", sourceID, string(StateParked)).
		Update("state", string(StatePending))
	return res.RowsAffected, res.Error
}

// Complete marks the URL done + bumps the per-host success
// counter + frees the concurrency slot. Best-effort host_state
// update — a missing host_state row should not fail Complete.
func (f *PostgresFrontier) Complete(ctx context.Context, c Claim) error {
	urlID := c.URLID
	if urlID == "" {
		return errors.New("frontier complete: empty url_id")
	}
	return f.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		r, err := loadClaimed(tx, c)
		if err != nil {
			return fmt.Errorf("frontier complete: %w", err)
		}
		now := time.Now().UTC()
		res := tx.Model(&row{}).
			Where("url_id = ? AND state = ? AND claimed_by = ? AND claimed_at = ?",
				urlID, string(StateInFlight), c.WorkerID, c.ClaimedAt).
			Updates(map[string]any{
				"state":        string(StateDone),
				"completed_at": now,
				"last_error":   "",
				"deferrals":    0,
			})
		if res.Error != nil {
			return fmt.Errorf("frontier complete flip: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("frontier complete: %w", ErrNotClaimed)
		}
		if r.Host != "" {
			if err := tx.Exec(`
				UPDATE host_state
				   SET concurrency_now = GREATEST(concurrency_now - 1, 0),
				       ok_count_24h   = ok_count_24h + 1
				 WHERE host = ?`, r.Host).Error; err != nil {
				return fmt.Errorf("frontier complete host_state: %w", err)
			}
		}
		return nil
	})
}

// Fail records the failure. When attempts < maxAttempts the URL
// returns to state='pending' with next_attempt_at = now() + backoff
// (exponential, capped at MaxBackoff). At attempts == maxAttempts
// the row transitions to state='failed' permanently.
func (f *PostgresFrontier) Fail(ctx context.Context, c Claim, runErr error, maxAttempts int) error {
	urlID := c.URLID
	if urlID == "" {
		return errors.New("frontier fail: empty url_id")
	}
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	errMsg := ""
	if runErr != nil {
		errMsg = runErr.Error()
	}

	return f.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		r, err := loadClaimed(tx, c)
		if err != nil {
			return fmt.Errorf("frontier fail: %w", err)
		}

		// A fetch that ran (and failed) ends the run of deferrals, as a
		// Complete does: MaxDeferrals counts consecutive deferrals only.
		updates := map[string]any{
			"last_error": errMsg,
			"deferrals":  0,
		}
		if r.Attempts >= maxAttempts {
			updates["state"] = string(StateFailed)
		} else {
			// Exponential backoff with jitter: about 2^(attempts-1) *
			// BackoffBase, capped at MaxBackoff. attempts has already
			// been incremented by Dequeue, so it indexes the retry
			// count correctly. Jitter keeps URLs that failed together
			// (one host outage) from coming due together.
			delay := backoff.Jittered(f.BackoffBase, f.MaxBackoff, r.Attempts)
			if delay <= 0 {
				delay = f.MaxBackoff
			}
			nextAt := time.Now().UTC().Add(delay)
			updates["state"] = string(StatePending)
			updates["next_attempt_at"] = nextAt
		}

		res := tx.Model(&row{}).
			Where("url_id = ? AND state = ? AND claimed_by = ? AND claimed_at = ?",
				urlID, string(StateInFlight), c.WorkerID, c.ClaimedAt).
			Updates(updates)
		if res.Error != nil {
			return fmt.Errorf("frontier fail flip: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("frontier fail: %w", ErrNotClaimed)
		}
		if r.Host != "" {
			if err := tx.Exec(`
				UPDATE host_state
				   SET concurrency_now = GREATEST(concurrency_now - 1, 0),
				       err_count_24h  = err_count_24h + 1
				 WHERE host = ?`, r.Host).Error; err != nil {
				return fmt.Errorf("frontier fail host_state: %w", err)
			}
		}
		return nil
	})
}

// loadClaimed reads the URL and checks the claim still holds: the same
// worker and the same claim time. Callers then move the row with a
// conditional update matching that claim, so a second Complete/Fail/Defer,
// or one by a worker whose claim was reaped (even if the URL was re-claimed
// by that same worker since), cannot release the host's in-flight slot
// twice.
func loadClaimed(tx *gorm.DB, c Claim) (row, error) {
	var r row
	if err := tx.Where("url_id = ?", c.URLID).First(&r).Error; err != nil {
		return r, fmt.Errorf("load url %s: %w", c.URLID, err)
	}
	if r.State != string(StateInFlight) || r.ClaimedBy != c.WorkerID || r.ClaimedAt == nil || !r.ClaimedAt.Equal(c.ClaimedAt) {
		return r, fmt.Errorf("url %s (state %s, claimed by %q at %v): %w", c.URLID, r.State, r.ClaimedBy, r.ClaimedAt, ErrNotClaimed)
	}
	return r, nil
}

// Defer implements Frontier.Defer: back to pending at until, the claim's
// attempt given back, and the host's in-flight slot released.
func (f *PostgresFrontier) Defer(ctx context.Context, c Claim, until time.Time, reason string) (bool, error) {
	urlID := c.URLID
	if urlID == "" {
		return false, errors.New("frontier defer: empty url_id")
	}
	dropped := false
	err := f.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		r, err := loadClaimed(tx, c)
		if err != nil {
			return fmt.Errorf("frontier defer: %w", err)
		}
		updates := map[string]any{
			"state":           string(StatePending),
			"next_attempt_at": until.UTC(),
			"attempts":        gorm.Expr("GREATEST(attempts - 1, 0)"),
			"deferrals":       gorm.Expr("deferrals + 1"),
			"last_error":      reason,
			"claimed_by":      "",
			"claimed_at":      nil,
		}
		if r.Deferrals+1 > MaxDeferrals {
			// Deferred for too long: drop it (the source or the URL is
			// closed for good, or paused indefinitely); a later crawl of
			// the source re-enqueues it if it is still listed.
			updates["state"] = string(StateFailed)
			updates["last_error"] = "deferred too often: " + reason
			dropped = true
		}
		res := tx.Model(&row{}).
			Where("url_id = ? AND state = ? AND claimed_by = ? AND claimed_at = ?",
				urlID, string(StateInFlight), c.WorkerID, c.ClaimedAt).
			Updates(updates)
		if res.Error != nil {
			return fmt.Errorf("frontier defer flip: %w", res.Error)
		}
		if res.RowsAffected == 0 {
			return fmt.Errorf("frontier defer: %w", ErrNotClaimed)
		}
		if r.Host != "" {
			if err := tx.Exec(`UPDATE host_state SET concurrency_now = GREATEST(concurrency_now - 1, 0) WHERE host = ?`,
				r.Host).Error; err != nil {
				return fmt.Errorf("frontier defer host_state: %w", err)
			}
		}
		return nil
	})
	return dropped, err
}

// MaxDeferrals is how many times in a row a URL may be deferred (at the
// frontier-worker's 6h to 24h intervals, a week or more) before it is
// dropped.
const MaxDeferrals = 28
