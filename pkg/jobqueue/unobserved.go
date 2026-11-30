package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"
	"github.com/pitabwire/util"
	"gorm.io/gorm"
)

// Unobserved-listing reasons.
const (
	UnobservedRejected = "rejected"
	UnobservedUnusable = "unusable"
)

// UnobservedListing identifies one listing a run could not store.
type UnobservedListing struct {
	ExternalID, ApplyURL, SourceURL string
	Reason                          string
}

func (u UnobservedListing) keys() []string {
	var out []string
	for _, k := range []string{u.ExternalID, u.ApplyURL, u.SourceURL} {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// maxUnobservedPerRun bounds what one reconcile checks; a run with more
// unobserved listings than this is not reconciled.
const maxUnobservedPerRun = 2000

// RecordUnobserved stores (idempotently, on the crawl database) listings run
// saw but could not store. Write it before the page's progress is persisted,
// so a resumed slice never completes the pass without them.
func (s *Store) RecordUnobserved(ctx context.Context, runID, sourceID string, items []UnobservedListing) error {
	if len(items) == 0 {
		return nil
	}
	if s == nil || s.db == nil {
		return errors.New("jobqueue: database is not configured")
	}
	if runID == "" || sourceID == "" {
		return errors.New("jobqueue: run and source are required")
	}
	rows := make([]UnobservedListingRecord, 0, len(items))
	for _, it := range items {
		rows = append(rows, UnobservedListingRecord{
			RunID: runID, SourceID: sourceID, Reason: it.Reason,
			ExternalID: strings.TrimSpace(it.ExternalID), ApplyURL: strings.TrimSpace(it.ApplyURL),
			SourceURL: strings.TrimSpace(it.SourceURL),
		})
	}
	if err := s.db(ctx, false).WithContext(ctx).Exec(`INSERT INTO unobserved_listings
		(id, run_id, source_id, external_id, apply_url, source_url, reason, created_at, updated_at)
		SELECT u.id, u.run_id, u.source_id, u.external_id, u.apply_url, u.source_url, u.reason, now(), now()
		FROM unnest(?::text[], ?::text[], ?::text[], ?::text[], ?::text[], ?::text[], ?::text[])
			AS u(id, run_id, source_id, external_id, apply_url, source_url, reason)
		ON CONFLICT (run_id, external_id, apply_url, source_url) DO NOTHING`,
		column(rows, func(UnobservedListingRecord) string { return util.IDString() }),
		column(rows, func(r UnobservedListingRecord) string { return r.RunID }),
		column(rows, func(r UnobservedListingRecord) string { return r.SourceID }),
		column(rows, func(r UnobservedListingRecord) string { return r.ExternalID }),
		column(rows, func(r UnobservedListingRecord) string { return r.ApplyURL }),
		column(rows, func(r UnobservedListingRecord) string { return r.SourceURL }),
		column(rows, func(r UnobservedListingRecord) string { return r.Reason }),
	).Error; err != nil {
		return fmt.Errorf("record unobserved listings of run %s: %w", runID, err)
	}
	return nil
}

func column(rows []UnobservedListingRecord, f func(UnobservedListingRecord) string) any {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = f(r)
	}
	return pq.Array(out)
}

// unobservedOf reads the run's unobserved listings (crawl database). more
// reports that the run has more than maxUnobservedPerRun.
func (s *Store) unobservedOf(ctx context.Context, runID string) (items []UnobservedListing, more bool, err error) {
	if runID == "" {
		return nil, false, nil
	}
	var rows []UnobservedListingRecord
	if err := s.db(ctx, false).WithContext(ctx).Where("run_id = ?", runID).Order("id").
		Limit(maxUnobservedPerRun + 1).Find(&rows).Error; err != nil {
		return nil, false, fmt.Errorf("read unobserved listings of run %s: %w", runID, err)
	}
	if len(rows) > maxUnobservedPerRun {
		return nil, true, nil
	}
	for _, r := range rows {
		items = append(items, UnobservedListing{ExternalID: r.ExternalID, ApplyURL: r.ApplyURL, SourceURL: r.SourceURL, Reason: r.Reason})
	}
	return items, false, nil
}

// errUnobservedAmbiguous refuses a reconcile: a listing the run could not
// store matches no held lineage, yet may be one of the listings the
// reconcile would take down.
var errUnobservedAmbiguous = errors.New("an unobserved listing may be a held listing")

// observeUnobserved runs inside the reconcile transaction. Every held
// lineage of the source matching an unobserved listing (by external_id,
// apply_url or source_url) is marked observed by the run (last_seen_at moves
// to at least seenAt), so the reconcile keeps it. An unobserved listing that
// matches none is only a risk when it could be a held listing under another
// identity: when it has no identity at all, or when it carries no
// external_id (only a page URL) and some lineage the reconcile would take
// down has no source_url to compare it with (rows from before the column).
// That refuses the reconcile (errUnobservedAmbiguous); otherwise the
// listing was never held, and one persistently unreadable posting does not
// block the board.
func observeUnobserved(tx *gorm.DB, sourceID string, items []UnobservedListing, seenAt, staleBefore time.Time) (observed int64, err error) {
	var legacy *bool
	for _, it := range items {
		keys := it.keys()
		if len(keys) == 0 {
			return observed, fmt.Errorf("%w: a listing with no identity", errUnobservedAmbiguous)
		}
		res := tx.Exec(`UPDATE opportunity_sources SET last_seen_at = GREATEST(last_seen_at, ?)
			WHERE source_id = ? AND active
			  AND (external_id = ANY(?) OR apply_url = ANY(?) OR source_url = ANY(?))`,
			seenAt, sourceID, pq.Array(keys), pq.Array(keys), pq.Array(keys))
		if res.Error != nil {
			return observed, fmt.Errorf("observe held lineage: %w", res.Error)
		}
		observed += res.RowsAffected
		if res.RowsAffected > 0 || strings.TrimSpace(it.ExternalID) != "" {
			continue
		}
		if legacy == nil {
			var n int64
			if err := tx.Raw(`SELECT count(*) FROM opportunity_sources
				WHERE source_id = ? AND active AND last_seen_at < ? AND source_url IS NULL`,
				sourceID, staleBefore).Scan(&n).Error; err != nil {
				return observed, fmt.Errorf("count lineage without source_url: %w", err)
			}
			v := n > 0
			legacy = &v
		}
		if *legacy {
			return observed, fmt.Errorf("%w: page %s matches no held listing, and some listings it could be have no page URL recorded yet",
				errUnobservedAmbiguous, it.SourceURL)
		}
	}
	return observed, nil
}
