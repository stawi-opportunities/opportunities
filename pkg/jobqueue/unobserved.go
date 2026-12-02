package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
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
	// NotDetail: the source's explicit detail-URL pattern rules the page
	// out as a job-detail page (connectors.UnusablePage.NotDetail).
	NotDetail bool
}

// keys are the listing's identity values: its external id, apply URL and
// page URL, trimmed, empty ones dropped, each once.
func (u UnobservedListing) keys() []string {
	var out []string
	for _, k := range []string{u.ExternalID, u.ApplyURL, u.SourceURL} {
		if k = strings.TrimSpace(k); k != "" && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	return out
}

// pageOnly reports whether the listing's only identity is its page URL: no
// external id or apply URL of its own beyond the page (a connector falls
// back to the page URL for both, e.g. the sitemap connector's external id).
func (u UnobservedListing) pageOnly() bool {
	page := strings.TrimSpace(u.SourceURL)
	for _, k := range []string{u.ExternalID, u.ApplyURL} {
		if k = strings.TrimSpace(k); k != "" && k != page {
			return false
		}
	}
	return true
}

// MaxUnobservedRunAge is the oldest run whose reconcile still reads its
// unobserved listings. Retention keeps them 30 days
// (repository.RetentionPolicy.Unobserved); an older run's reconcile is
// aborted rather than applied without them.
const MaxUnobservedRunAge = 25 * 24 * time.Hour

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
			SourceURL: strings.TrimSpace(it.SourceURL), NotDetail: it.NotDetail,
		})
	}
	if err := s.db(ctx, false).WithContext(ctx).Exec(`INSERT INTO unobserved_listings
		(id, run_id, source_id, external_id, apply_url, source_url, reason, not_detail, created_at, updated_at)
		SELECT u.id, u.run_id, u.source_id, u.external_id, u.apply_url, u.source_url, u.reason, u.not_detail::boolean, now(), now()
		FROM unnest(?::text[], ?::text[], ?::text[], ?::text[], ?::text[], ?::text[], ?::text[], ?::text[])
			AS u(id, run_id, source_id, external_id, apply_url, source_url, reason, not_detail)
		ON CONFLICT (run_id, external_id, apply_url, source_url) DO NOTHING`,
		column(rows, func(UnobservedListingRecord) string { return util.IDString() }),
		column(rows, func(r UnobservedListingRecord) string { return r.RunID }),
		column(rows, func(r UnobservedListingRecord) string { return r.SourceID }),
		column(rows, func(r UnobservedListingRecord) string { return r.ExternalID }),
		column(rows, func(r UnobservedListingRecord) string { return r.ApplyURL }),
		column(rows, func(r UnobservedListingRecord) string { return r.SourceURL }),
		column(rows, func(r UnobservedListingRecord) string { return r.Reason }),
		column(rows, func(r UnobservedListingRecord) string { return strconv.FormatBool(r.NotDetail) }),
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
		items = append(items, UnobservedListing{ExternalID: r.ExternalID, ApplyURL: r.ApplyURL, SourceURL: r.SourceURL,
			Reason: r.Reason, NotDetail: r.NotDetail})
	}
	return items, false, nil
}

// errUnobservedAmbiguous refuses a reconcile: a listing the run could not
// store matches no held lineage, yet may be one of the listings the
// reconcile would take down.
var errUnobservedAmbiguous = errors.New("an unobserved listing may be a held listing")

// heldLineage is one opportunity_sources row of a source.
type heldLineage struct{ CanonicalID, ExternalID string }

// observeUnobserved runs inside the reconcile transaction, before the
// impact is measured. Every held lineage of the source that an unobserved
// listing identifies is marked observed by the run (last_seen_at moves to
// at least seenAt), so the measurement and the reconcile keep it; the
// caller rolls the transaction back unless the reconcile applies, so a
// dry-run or parked reconcile writes nothing.
//
// A listing identifies a lineage by a per-listing value only: its external
// id, apply URL or page URL matching exactly one active lineage of the
// source (external_id, apply_url or source_url). A value several lineages
// share (an API page URL, a fallback apply link) says nothing about which
// listing it is and is ignored, so one refused record cannot shield a
// whole page or tenant.
//
// A listing that identifies none is only a risk when it could be a held
// listing under another identity, which refuses the reconcile
// (errUnobservedAmbiguous):
//   - it has no usable identity at all;
//   - a value of it is carried by several held listings (a generic careers
//     page as its apply link) and it has no page URL of its own that
//     matches nothing;
//   - its only usable identity is its page URL (no external id or apply
//     URL of its own, a connector's fallback external id being the page
//     URL, or its other values shared) and some lineage the reconcile
//     would take down has no source_url to compare it with (rows from
//     before the column).
//
// Only a listing none of whose values matches any held lineage, with an
// identity of its own beyond its page, was never held; one persistently
// unreadable posting of that kind does not block the board. A page the
// source's explicit detail pattern rules out (NotDetail) cannot be a
// listing and is skipped.
func observeUnobserved(tx *gorm.DB, sourceID string, items []UnobservedListing, seenAt, staleBefore time.Time) error {
	var legacy *bool
	for _, it := range items {
		if it.NotDetail {
			continue
		}
		keys := it.keys()
		if len(keys) == 0 {
			return fmt.Errorf("%w: a listing with no identity", errUnobservedAmbiguous)
		}
		matched, hits, conflict, err := identify(tx, sourceID, keys)
		if err != nil {
			return err
		}
		if conflict {
			return fmt.Errorf("%w: a listing whose identities name different held listings", errUnobservedAmbiguous)
		}
		if matched != nil {
			if err := tx.Exec(`UPDATE opportunity_sources SET last_seen_at = GREATEST(last_seen_at, ?)
				WHERE source_id = ? AND canonical_id = ? AND external_id = ?`,
				seenAt, sourceID, matched.CanonicalID, matched.ExternalID).Error; err != nil {
				return fmt.Errorf("observe held lineage: %w", err)
			}
			continue
		}
		shared := false
		for _, n := range hits {
			shared = shared || n > 0
		}
		page := strings.TrimSpace(it.SourceURL)
		switch {
		case !shared && !it.pageOnly():
			// Every value matched nothing, and it has an identity of its
			// own beyond its page: never held.
			continue
		case shared && (page == "" || hits[page] > 0):
			// A value several held listings carry (a generic careers page as
			// the apply link) and no page URL of its own to tell them apart:
			// it may be any of them.
			return fmt.Errorf("%w: a listing whose identity several held listings share", errUnobservedAmbiguous)
		}
		// Only its page URL can tell whether it is a held listing (its other
		// values are fallbacks to the page, or shared): decisive once every
		// listing the reconcile would take down has its page URL recorded.
		if legacy == nil {
			var n int64
			if err := tx.Raw(`SELECT count(*) FROM opportunity_sources
				WHERE source_id = ? AND active AND last_seen_at < ? AND source_url IS NULL`,
				sourceID, staleBefore).Scan(&n).Error; err != nil {
				return fmt.Errorf("count lineage without source_url: %w", err)
			}
			v := n > 0
			legacy = &v
		}
		if *legacy {
			return fmt.Errorf("%w: page %s matches no held listing, and some listings it could be have no page URL recorded yet",
				errUnobservedAmbiguous, it.SourceURL)
		}
	}
	return nil
}

// identify finds the one active lineage of the source a listing's keys
// name: a key matching exactly one lineage names it. hits counts, per key,
// the lineages beyond one it matches (0: none or exactly one; 1: two or
// more, so not a per-listing value). conflict: two keys name different
// lineages.
func identify(tx *gorm.DB, sourceID string, keys []string) (matched *heldLineage, hits map[string]int, conflict bool, err error) {
	hits = map[string]int{}
	for _, k := range keys {
		var rows []heldLineage
		if err := tx.Raw(`SELECT canonical_id, external_id FROM opportunity_sources
			WHERE source_id = ? AND active AND (external_id = ? OR apply_url = ? OR source_url = ?)
			LIMIT 2`, sourceID, k, k, k).Scan(&rows).Error; err != nil {
			return nil, nil, false, fmt.Errorf("match held lineage: %w", err)
		}
		switch {
		case len(rows) > 1:
			hits[k] = 1
		case len(rows) == 1:
			if matched != nil && *matched != rows[0] {
				return nil, hits, true, nil
			}
			matched = &rows[0]
		}
	}
	return matched, hits, false, nil
}
