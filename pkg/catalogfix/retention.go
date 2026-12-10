package catalogfix

import (
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// RetentionFixture names the backfill that applied the age retention rule
// to the listings live when it shipped (catalog_repairs.fixture).
const RetentionFixture = "listing-retention/v1"

type retentionRow struct {
	CanonicalID string
	SourceID    *string
	PostedAt    *time.Time
	FirstSeenAt time.Time
	LastSeenAt  time.Time
	Deadline    *time.Time
}

// errRaced rolls back a claim whose row changed between the read and the
// update (a sighting re-confirmed it).
var errRaced = errors.New("catalogfix: row changed under the retention backfill")

// ExpireStaleListings expires, once and audited, the live listings the age
// retention rule (jobqueue.RetentionPolicy) expires at now: listings with
// no deadline whose posted date (else first sighting) is older than the
// maximum age and that no crawl re-confirmed lately, or older than the
// ceiling. Each change is claimed in catalog_repairs (RetentionFixture) in
// the same transaction, with the dates that decided it, so a re-run
// changes nothing twice. The worker keeps the rule current afterwards (on
// every sighting and each expiry sweep). It returns how many it expired.
func ExpireStaleListings(db *gorm.DB, p jobqueue.RetentionPolicy, now time.Time) (int, error) {
	if !p.Enabled() {
		return 0, nil
	}
	now = now.UTC()
	cond, args := p.ExpiredSQL("o", now)
	changed, after := 0, ""
	for {
		var rows []retentionRow
		if err := db.Raw(`SELECT o.canonical_id, o.source_id, o.posted_at, o.first_seen_at, o.last_seen_at, o.deadline
			FROM opportunities o
			WHERE o.canonical_id > ? AND o.status = ? AND `+cond+`
			ORDER BY o.canonical_id LIMIT ?`,
			append(append([]any{after, jobqueue.StatusActive}, args...), batchSize)...).Scan(&rows).Error; err != nil {
			return changed, fmt.Errorf("catalogfix: retention candidates: %w", err)
		}
		if len(rows) == 0 {
			return changed, nil
		}
		after = rows[len(rows)-1].CanonicalID
		for _, r := range rows {
			facts := jobqueue.RetentionFacts{PostedAt: r.PostedAt, FirstSeenAt: r.FirstSeenAt, LastSeenAt: r.LastSeenAt, Deadline: r.Deadline}
			if r.SourceID != nil {
				facts.SourceID = *r.SourceID
			}
			verdict := p.Verdict(facts, now)
			expired := false
			err := db.Transaction(func(tx *gorm.DB) error {
				ok, err := Claim(tx, Repair{
					Fixture: RetentionFixture, CanonicalID: r.CanonicalID, Action: "expire",
					Before: map[string]any{"status": jobqueue.StatusActive, "posted_at": r.PostedAt,
						"first_seen_at": r.FirstSeenAt, "last_seen_at": r.LastSeenAt},
					After:  map[string]any{"status": jobqueue.StatusExpired},
					Reason: retentionReason(verdict, p),
				})
				// !ok: this backfill expired the row in an earlier run; a
				// sighting has since revived it, and the worker's sweep (not
				// this one-time backfill) expires it again if it ages out.
				if err != nil || !ok {
					return err
				}
				res := tx.Exec(`UPDATE opportunities o SET status = ?, updated_at = now()
					WHERE o.canonical_id = ? AND o.status = ? AND `+cond,
					append([]any{jobqueue.StatusExpired, r.CanonicalID, jobqueue.StatusActive}, args...)...)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					return errRaced
				}
				expired = true
				return nil
			})
			if errors.Is(err, errRaced) {
				continue
			}
			if err != nil {
				return changed, fmt.Errorf("catalogfix: expire %s: %w", r.CanonicalID, err)
			}
			if expired {
				changed++
			}
		}
	}
}

func retentionReason(verdict string, p jobqueue.RetentionPolicy) string {
	switch verdict {
	case jobqueue.RetentionCeiling:
		return fmt.Sprintf("no deadline and posted (else first seen) over %s ago", p.Ceiling)
	default:
		return fmt.Sprintf("no deadline, posted (else first seen) over %s ago and not seen by a crawl for %s", p.MaxAge, p.ReconfirmWindow)
	}
}
