package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// Listing statuses. A listing is active, or expired by the age retention
// rule (RetentionPolicy). Every public read already serves only status
// 'active' (search, lists, related, matching, the sitemap), and the
// detail endpoint answers 410 for any other status, as for a listing past
// its deadline.
const (
	StatusActive  = "active"
	StatusExpired = "expired"
)

// Retention verdicts (RetentionPolicy.Verdict); "" keeps the listing.
const (
	// RetentionAged: older than MaxAge and not re-confirmed lately.
	RetentionAged = "aged"
	// RetentionCeiling: older than Ceiling, re-confirmed or not.
	RetentionCeiling = "ceiling"
)

// RetentionPolicy expires listings that carry no deadline once they are old.
// A listing's age runs from the employer's posted date, else from when the
// catalog first saw it. A listing with a deadline is closed by its deadline
// instead, and an employer's own post (EmployerSourceID) by its post
// lifecycle.
//
// The employer's date alone does not expire a listing a crawl re-confirmed
// recently: a board still showing it is evidence that it is open (a
// rolling or slow public-sector hire, a posted date that is the original
// advert's), so it stays live while last_seen_at is within ReconfirmWindow,
// up to Ceiling. Past Ceiling it expires whatever the crawls say: a board
// still listing a 2021 cook job is a board that never prunes, not an open
// job.
//
// Expiry is derived, never sticky: the status is recomputed on every
// sighting and by every sweep, so a re-sighting with a fresh posted date,
// or a new sighting inside the window of a listing below the ceiling,
// brings the listing back, and raising a limit revives what it expired.
type RetentionPolicy struct {
	// MaxAge: a listing older than this, not re-confirmed within
	// ReconfirmWindow, expires. Zero disables the rule.
	//
	// 120 days by default: most board and informal postings are filled
	// within one to three months, so 120 days is past the 90-day line the
	// catalog audit measured with margin for slow public-sector hiring,
	// and still removes years-old rows.
	MaxAge time.Duration
	// ReconfirmWindow: a listing a crawl saw this recently is re-confirmed
	// live and kept until Ceiling (default 14 days, two weekly crawls).
	ReconfirmWindow time.Duration
	// Ceiling: a listing older than this expires even when re-confirmed
	// (default 365 days). Zero means no ceiling.
	Ceiling time.Duration
}

// DefaultRetentionPolicy is 120 days, a 14-day re-confirmation window and a
// 365-day ceiling.
func DefaultRetentionPolicy() RetentionPolicy {
	day := 24 * time.Hour
	return RetentionPolicy{MaxAge: 120 * day, ReconfirmWindow: 14 * day, Ceiling: 365 * day}
}

// RetentionConfig is the retention policy as environment configuration,
// embedded by every process that applies it (the worker's ingest and sweep,
// the product setup Job's backfill).
type RetentionConfig struct {
	ListingRetentionMaxAge          time.Duration `env:"LISTING_RETENTION_MAX_AGE" envDefault:"2880h"`
	ListingRetentionReconfirmWindow time.Duration `env:"LISTING_RETENTION_RECONFIRM_WINDOW" envDefault:"336h"`
	ListingRetentionCeiling         time.Duration `env:"LISTING_RETENTION_CEILING" envDefault:"8760h"`
}

// Policy is the configured policy.
func (c RetentionConfig) Policy() RetentionPolicy {
	return RetentionPolicy{
		MaxAge: c.ListingRetentionMaxAge, ReconfirmWindow: c.ListingRetentionReconfirmWindow,
		Ceiling: c.ListingRetentionCeiling,
	}
}

func (p RetentionPolicy) normalised() RetentionPolicy {
	if p.MaxAge <= 0 {
		return RetentionPolicy{}
	}
	if p.ReconfirmWindow < 0 {
		p.ReconfirmWindow = 0
	}
	if p.ReconfirmWindow > p.MaxAge {
		p.ReconfirmWindow = p.MaxAge
	}
	if p.Ceiling < 0 {
		p.Ceiling = 0
	}
	if p.Ceiling > 0 && p.Ceiling < p.MaxAge {
		p.Ceiling = p.MaxAge
	}
	return p
}

// Enabled reports whether the policy expires anything.
func (p RetentionPolicy) Enabled() bool { return p.normalised().MaxAge > 0 }

// RetentionFacts are the stored fields the rule reads.
type RetentionFacts struct {
	PostedAt    *time.Time
	FirstSeenAt time.Time
	LastSeenAt  time.Time
	Deadline    *time.Time
	SourceID    string
}

// Verdict is why the listing expires at now (RetentionAged,
// RetentionCeiling), or "" when it stays live. It mirrors ExpiredSQL.
func (p RetentionPolicy) Verdict(f RetentionFacts, now time.Time) string {
	p = p.normalised()
	if p.MaxAge <= 0 || f.Deadline != nil || f.SourceID == EmployerSourceID {
		return ""
	}
	anchor := f.FirstSeenAt
	if f.PostedAt != nil {
		anchor = *f.PostedAt
	}
	if p.Ceiling > 0 && anchor.Before(now.Add(-p.Ceiling)) {
		return RetentionCeiling
	}
	if anchor.Before(now.Add(-p.MaxAge)) && f.LastSeenAt.Before(now.Add(-p.ReconfirmWindow)) {
		return RetentionAged
	}
	return ""
}

// ExpiredSQL is the rule as a SQL condition on the opportunities row
// aliased alias, evaluated at now, with its bind arguments. "false" when the
// policy is disabled.
func (p RetentionPolicy) ExpiredSQL(alias string, now time.Time) (string, []any) {
	p = p.normalised()
	if p.MaxAge <= 0 {
		return "false", nil
	}
	a := alias + "."
	anchor := "COALESCE(" + a + "posted_at, " + a + "first_seen_at)"
	clauses := []string{"(" + anchor + " < ? AND " + a + "last_seen_at < ?)"}
	args := []any{now.Add(-p.MaxAge), now.Add(-p.ReconfirmWindow)}
	if p.Ceiling > 0 {
		clauses = append(clauses, anchor+" < ?")
		args = append(args, now.Add(-p.Ceiling))
	}
	sql := "(" + a + "deadline IS NULL AND " + a + "source_id IS DISTINCT FROM ? AND (" + strings.Join(clauses, " OR ") + "))"
	return sql, append([]any{EmployerSourceID}, args...)
}

// WithRetention sets the age retention policy the store applies on every
// sighting (CompleteIngest) and in ApplyRetention.
func (s *Store) WithRetention(p RetentionPolicy) *Store {
	s.retention = p
	return s
}

// expireIfStale expires the active listing id when the policy says so at
// now, and reports whether it did.
func expireIfStale(tx *gorm.DB, p RetentionPolicy, id string, now time.Time) (bool, error) {
	if !p.Enabled() {
		return false, nil
	}
	cond, args := p.ExpiredSQL("o", now.UTC())
	res := tx.Exec(`UPDATE opportunities o SET status = ?, updated_at = now() WHERE o.canonical_id = ? AND o.status = ? AND `+cond,
		append([]any{StatusExpired, id, StatusActive}, args...)...)
	if res.Error != nil {
		return false, fmt.Errorf("retention: expire listing: %w", res.Error)
	}
	return res.RowsAffected == 1, nil
}

// RetentionResult counts one ApplyRetention pass.
type RetentionResult struct {
	Expired int64 `json:"expired"`
	Revived int64 `json:"revived"`
	// Capped: the pass stopped at its row cap; the next pass goes on.
	Capped bool `json:"capped"`
}

// retentionBatch bounds each update statement of a pass.
const retentionBatch = 500

// ApplyRetention brings every listing's status in line with the policy at
// now: active listings the rule expires become expired, and expired ones it
// no longer expires (a raised limit) become active again. Ingest keeps the
// status current on every sighting; this pass catches listings that aged
// past a limit with no sighting. At most maxRows rows change per pass
// (0: no cap). Idempotent: a second pass at the same now changes nothing.
// A disabled policy changes nothing, rather than reviving every expired
// listing: a missing configuration must not undo the rule's work.
func (s *Store) ApplyRetention(ctx context.Context, now time.Time, maxRows int) (RetentionResult, error) {
	if s == nil || s.db == nil {
		return RetentionResult{}, errors.New("jobqueue: database is not configured")
	}
	db := s.product()(ctx, false).WithContext(ctx)
	return applyRetention(db, s.retention, now.UTC(), maxRows)
}

func applyRetention(db *gorm.DB, p RetentionPolicy, now time.Time, maxRows int) (RetentionResult, error) {
	var res RetentionResult
	if !p.Enabled() {
		return res, nil
	}
	cond, args := p.ExpiredSQL("o", now)
	step := func(from, to, where string) (int64, error) {
		var total int64
		for {
			limit := retentionBatch
			if maxRows > 0 {
				left := maxRows - int(res.Expired+res.Revived+total)
				if left <= 0 {
					res.Capped = true
					return total, nil
				}
				limit = min(limit, left)
			}
			// The outer statement re-checks the rule on the row it updates:
			// a sighting that re-confirmed the listing while this statement
			// waited for its row lock wins (READ COMMITTED re-evaluates the
			// outer WHERE on the new row version, not the subselect's).
			q := db.Exec(`UPDATE opportunities o SET status = ?, updated_at = now()
				WHERE o.status = ? AND `+where+` AND o.canonical_id IN (
					SELECT o.canonical_id FROM opportunities o
					WHERE o.status = ? AND `+where+`
					ORDER BY o.canonical_id LIMIT ?)`,
				append(append(append(append([]any{to, from}, args...), from), args...), limit)...)
			if q.Error != nil {
				return total, q.Error
			}
			total += q.RowsAffected
			if q.RowsAffected < int64(limit) {
				return total, nil
			}
		}
	}
	var err error
	if res.Expired, err = step(StatusActive, StatusExpired, cond); err != nil {
		return res, fmt.Errorf("retention: expire: %w", err)
	}
	if res.Revived, err = step(StatusExpired, StatusActive, "NOT "+cond); err != nil {
		return res, fmt.Errorf("retention: revive: %w", err)
	}
	return res, nil
}
