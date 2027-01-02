package destination

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// Record is the enrichment state of one listing: a leased work item in the
// product database (beside opportunities, keyed by canonical_id) that
// re-checks the destination on a schedule.
//
// Like the other catalogue tables (jobqueue.OpportunityRecord) it carries no
// tenancy columns: the catalogue is global, and frame's fail-closed RLS would
// otherwise enrol the table.
type Record struct {
	CanonicalID string `gorm:"primaryKey;type:varchar(20)"`
	// Status is the last outcome (pending until the first run).
	Status string `gorm:"type:varchar(24);not null;default:pending;index"`
	Reason string `gorm:"type:text;not null;default:''"`
	// ListingKey fingerprints the board lineage (apply URLs and content
	// hashes) the enrichment read; a change re-queues the listing.
	ListingKey string `gorm:"type:varchar(32);not null;default:''"`
	ListingURL string `gorm:"type:text;not null;default:''"`
	// DestinationURL is the page the board's link resolved to and
	// DestinationFetchedAt when it was last read.
	DestinationURL       string     `gorm:"type:text;not null;default:''"`
	DestinationDomain    string     `gorm:"type:text;not null;default:'';index"`
	DestinationFetchedAt *time.Time `gorm:"type:timestamptz"`
	// ApplyURL is the clean public apply URL merged into the listing.
	ApplyURL string `gorm:"type:text;not null;default:''"`
	Method   string `gorm:"type:varchar(32);not null;default:''"`
	// FieldSources records where each merged field came from
	// ({"description":"destination","deadline":"listing",...}).
	FieldSources json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
	// DescriptionHash is the sha256 of the destination description last
	// handed to the how-to-apply peel (a repeat is not re-peeled).
	DescriptionHash string `gorm:"type:varchar(64);not null;default:''"`
	// ListingChars and DestinationChars are the description lengths (plain
	// text) before and after, for the improvement metric.
	ListingChars     int `gorm:"not null;default:0"`
	DestinationChars int `gorm:"not null;default:0"`
	// ClosedSightings counts consecutive closed observations.
	ClosedSightings int `gorm:"not null;default:0"`
	// Attempts counts consecutive transient failures (backoff).
	Attempts    int        `gorm:"not null;default:0"`
	NextCheckAt time.Time  `gorm:"type:timestamptz;not null;default:now();index:opportunity_destinations_due_idx"`
	MergedAt    *time.Time `gorm:"type:timestamptz"`
	ClosedAt    *time.Time `gorm:"type:timestamptz"`
	LeaseOwner  *string    `gorm:"type:varchar(32)"`
	// LeaseExpiresAt reserves the row for its claimer.
	LeaseExpiresAt *time.Time `gorm:"type:timestamptz"`
	LastError      *string    `gorm:"type:text"`
	CreatedAt      time.Time  `gorm:"type:timestamptz;not null;default:now()"`
	UpdatedAt      time.Time  `gorm:"type:timestamptz;not null;default:now()"`
}

// TableName implements gorm's tabler.
func (Record) TableName() string { return "opportunity_destinations" }

// Schema is the destination-enrichment schema (product database).
func Schema() []any { return []any{&Record{}} }

// DBFunc returns a gorm handle (Frame pool.DB).
type DBFunc func(ctx context.Context, readOnly bool) *gorm.DB

// Policy decides when a listing is checked again and what is merged.
type Policy struct {
	// Recheck: a merged listing's destination is read again after this
	// (expiry, edits).
	Recheck time.Duration
	// ClosingRecheck: the confirmation check after a first closed sighting.
	ClosingRecheck time.Duration
	// ClosedRecheck: a closed listing is checked for a re-opening.
	ClosedRecheck time.Duration
	// QuietRecheck: no destination, direct, mismatch, no content.
	QuietRecheck time.Duration
	// TrapRecheck: traps and refusals.
	TrapRecheck time.Duration
	// RetryBase and RetryMax bound the transient-failure backoff.
	RetryBase, RetryMax time.Duration
	// RewriteApplyURL makes the destination the public apply URL.
	RewriteApplyURL bool
	// Lease reserves a claimed row.
	Lease time.Duration
}

// DefaultPolicy is the production schedule.
func DefaultPolicy() Policy {
	return Policy{
		Recheck: 72 * time.Hour, ClosingRecheck: 6 * time.Hour, ClosedRecheck: 7 * 24 * time.Hour,
		QuietRecheck: 14 * 24 * time.Hour, TrapRecheck: 7 * 24 * time.Hour,
		RetryBase: time.Hour, RetryMax: 72 * time.Hour, RewriteApplyURL: true, Lease: 15 * time.Minute,
	}
}

func (p Policy) withDefaults() Policy {
	d := DefaultPolicy()
	set := func(v *time.Duration, def time.Duration) {
		if *v <= 0 {
			*v = def
		}
	}
	set(&p.Recheck, d.Recheck)
	set(&p.ClosingRecheck, d.ClosingRecheck)
	set(&p.ClosedRecheck, d.ClosedRecheck)
	set(&p.QuietRecheck, d.QuietRecheck)
	set(&p.TrapRecheck, d.TrapRecheck)
	set(&p.RetryBase, d.RetryBase)
	set(&p.RetryMax, d.RetryMax)
	set(&p.Lease, d.Lease)
	return p
}

// Store persists enrichment state and merges results into opportunities.
type Store struct {
	db     DBFunc
	policy Policy
}

// NewStore builds a Store on the product database.
func NewStore(db DBFunc, policy Policy) *Store {
	return &Store{db: db, policy: policy.withDefaults()}
}

// Policy returns the store's effective policy.
func (s *Store) Policy() Policy { return s.policy }

// listingKeySQL fingerprints a listing's active board lineage.
const listingKeySQL = `(SELECT md5(COALESCE(string_agg(os.apply_url || '|' || COALESCE(os.content_hash,''), ',' ORDER BY os.source_id, os.external_id), ''))
	FROM opportunity_sources os WHERE os.canonical_id = o.canonical_id AND os.active)`

// listingURLsSQL lists a listing's active board apply URLs, newest first.
const listingURLsSQL = `(SELECT COALESCE(jsonb_agg(os.apply_url ORDER BY os.last_seen_at DESC), '[]'::jsonb)
	FROM opportunity_sources os WHERE os.canonical_id = o.canonical_id AND os.active)`

// restrictedSQL is true for a listing whose source attaches reuse terms to
// it (crawlpolicy: no redistribution, link-back): the source stamps them at
// ingest (attributes.source_terms), and rows ingested before the stamp are
// recognised by a board lineage on such a source. These listings are never
// enriched: their apply URL must stay the source's own (the link-back the
// terms require), and a rewritten one would also hide a no-redistribution
// source from the guards that read it.
//
// The pattern has no "?" (gorm reads every ? in the SQL as a placeholder,
// even in a literal): {0,1} and \x3f stand in for it.
var restrictedSQL = func() string {
	hosts := crawlpolicy.RestrictedSourceHosts()
	for i, h := range hosts {
		hosts[i] = strings.ReplaceAll(h, ".", `\.`)
	}
	return `(COALESCE(o.attributes->>'` + crawlpolicy.SourceTermsAttr + `','') <> ''
	OR EXISTS (SELECT 1 FROM opportunity_sources rs WHERE rs.canonical_id = o.canonical_id
		AND rs.apply_url ~* '^https{0,1}://([a-z0-9-]+\.)*(` + strings.Join(hosts, "|") + `)(:[0-9]+){0,1}(/|\x3f|#|$)'))`
}()

// Seed queues up to limit live job listings that were never enriched,
// newest first: new listings go ahead of the backfill, and the backfill of
// the existing catalogue proceeds at this bounded rate.
func (s *Store) Seed(ctx context.Context, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	res := s.db(ctx, false).WithContext(ctx).Exec(`
INSERT INTO opportunity_destinations (canonical_id, status, next_check_at, created_at, updated_at)
SELECT o.canonical_id, 'pending', now(), now(), now()
  FROM opportunities o
 WHERE o.kind = 'job' AND o.status = 'active' AND NOT o.hidden
   AND NOT `+restrictedSQL+`
   AND NOT EXISTS (SELECT 1 FROM opportunity_destinations d WHERE d.canonical_id = o.canonical_id)
 ORDER BY o.first_seen_at DESC
 LIMIT ?
ON CONFLICT (canonical_id) DO NOTHING`, limit)
	if res.Error != nil {
		return 0, fmt.Errorf("destination: seed: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// RequeueChanged makes due, at once, up to limit enriched listings whose
// board lineage changed since they were read (a new apply URL, edited
// content, another board joined), so the merge follows the listing.
func (s *Store) RequeueChanged(ctx context.Context, limit int) (int64, error) {
	if limit <= 0 {
		return 0, nil
	}
	res := s.db(ctx, false).WithContext(ctx).Exec(`
UPDATE opportunity_destinations d SET next_check_at = now(), updated_at = now()
  FROM (SELECT d2.canonical_id
          FROM opportunity_destinations d2
          JOIN opportunities o ON o.canonical_id = d2.canonical_id
         WHERE d2.next_check_at > now() AND d2.status <> 'pending'
           AND o.status IN ('active','closed') AND NOT o.hidden
           AND o.updated_at > d2.updated_at -- only rows written since the last read can have changed
           AND d2.listing_key IS DISTINCT FROM `+listingKeySQL+`
         LIMIT ?) c
 WHERE d.canonical_id = c.canonical_id`, limit)
	if res.Error != nil {
		return 0, fmt.Errorf("destination: requeue changed: %w", res.Error)
	}
	return res.RowsAffected, nil
}

// listingRow is the scan target of a claimed listing.
type listingRow struct {
	CanonicalID     string
	Kind            string
	Title           string
	Company         string
	Description     string
	DescriptionRaw  string
	PeelMark        string
	Status          string
	Hidden          bool
	Country         string
	Region          string
	City            string
	Deadline        *time.Time
	AmountMin       float64
	AmountMax       float64
	Currency        string
	Attributes      string
	ListingKey      string
	ListingURLs     string
	PriorStatus     string
	PriorKey        string
	PriorDescHash   string
	ClosedSightings int
	Attempts        int
	LeaseOwner      string
	Restricted      bool
}

var listingSelect = `
SELECT o.canonical_id, o.kind, o.title, COALESCE(o.issuing_entity,'') AS company,
       COALESCE(o.description,'') AS description, COALESCE(o.description_raw,'') AS description_raw,
       COALESCE(o.attributes->>'how_to_apply_peel','') AS peel_mark, o.status, o.hidden,
       COALESCE(o.country,'') AS country, COALESCE(o.region,'') AS region, COALESCE(o.city,'') AS city,
       o.deadline, COALESCE(o.amount_min,0) AS amount_min, COALESCE(o.amount_max,0) AS amount_max,
       COALESCE(o.currency,'') AS currency, COALESCE(o.attributes,'{}'::jsonb)::text AS attributes,
       ` + listingKeySQL + ` AS listing_key, ` + listingURLsSQL + `::text AS listing_urls,
       d.status AS prior_status, d.listing_key AS prior_key, d.description_hash AS prior_desc_hash,
       d.closed_sightings, d.attempts, COALESCE(d.lease_owner,'') AS lease_owner,
       ` + restrictedSQL + ` AS restricted
  FROM opportunity_destinations d
  JOIN opportunities o ON o.canonical_id = d.canonical_id`

// Claim leases up to limit due listings for owner and loads them. Rows of
// listings that are gone, hidden or not jobs are parked for QuietRecheck.
// A listing whose source has reuse terms (restrictedSQL) is parked too, and
// any hold an earlier enrichment has on it is released first: its fields,
// and its apply URL back to the board's.
func (s *Store) Claim(ctx context.Context, owner string, limit int) ([]Listing, error) {
	if limit <= 0 {
		return nil, nil
	}
	db := s.db(ctx, false).WithContext(ctx)
	claimed := make([]string, 0, limit)
	seen := map[string]bool{}
	for attempt := 0; len(claimed) < limit && attempt < 1000; attempt++ {
		var candidates []string
		queryLimit := limit - len(claimed) + len(seen)
		if err := db.Raw(`SELECT canonical_id FROM opportunity_destinations
			WHERE next_check_at <= now() AND (lease_expires_at IS NULL OR lease_expires_at < now())
			ORDER BY next_check_at
			LIMIT ?`, queryLimit).Scan(&candidates).Error; err != nil {
			return nil, fmt.Errorf("destination: list claimable: %w", err)
		}
		if len(candidates) == 0 {
			break
		}
		progress := false
		for _, id := range candidates {
			if seen[id] {
				continue
			}
			seen[id] = true
			var got []string
			err := db.Transaction(func(tx *gorm.DB) error {
				if err := dataguard.Claim(tx, "opportunity_destination:"+id); err != nil {
					return err
				}
				return tx.Raw(`UPDATE opportunity_destinations
					SET lease_owner = ?, lease_expires_at = now() + make_interval(secs => ?), updated_at = now()
					WHERE canonical_id = ? AND next_check_at <= now()
					  AND (lease_expires_at IS NULL OR lease_expires_at < now())
					RETURNING canonical_id`, owner, s.policy.Lease.Seconds(), id).Scan(&got).Error
			})
			if err != nil {
				return nil, fmt.Errorf("destination: claim %s: %w", id, err)
			}
			if len(got) == 0 {
				continue
			}
			claimed = append(claimed, got[0])
			progress = true
			if len(claimed) >= limit {
				break
			}
		}
		if !progress {
			// The candidates seen were claimed by other workers or stopped
			// qualifying; retry against the newly committed state.
			seen = map[string]bool{}
		}
	}
	if len(claimed) == 0 {
		return nil, nil
	}
	var rows []listingRow
	if err := db.Raw(listingSelect+` WHERE d.canonical_id IN ? AND d.lease_owner = ?`, claimed, owner).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("destination: load claimed: %w", err)
	}
	found := map[string]bool{}
	out := make([]Listing, 0, len(rows))
	var park []string
	for _, r := range rows {
		found[r.CanonicalID] = true
		var urls []string
		_ = json.Unmarshal([]byte(r.ListingURLs), &urls)
		if r.Restricted {
			if err := s.release(ctx, r.CanonicalID, urls); err != nil {
				return out, err
			}
			park = append(park, r.CanonicalID)
			continue
		}
		if r.Kind != "job" || r.Hidden || (r.Status != "active" && r.Status != "closed") {
			park = append(park, r.CanonicalID)
			continue
		}
		out = append(out, Listing{
			CanonicalID: r.CanonicalID, Title: r.Title, Company: r.Company, ListingURLs: urls, ListingKey: r.ListingKey,
			Description: r.Description, DescriptionRaw: r.DescriptionRaw, PeelMark: r.PeelMark, Status: r.Status,
			Country: r.Country, Region: r.Region, City: r.City, Deadline: r.Deadline,
			AmountMin: r.AmountMin, AmountMax: r.AmountMax, Currency: r.Currency, Attributes: []byte(r.Attributes),
			Prior: Prior{Status: r.PriorStatus, ListingKey: r.PriorKey, DescriptionHash: r.PriorDescHash,
				ClosedSightings: r.ClosedSightings, Attempts: r.Attempts},
		})
	}
	for _, id := range claimed {
		if !found[id] {
			park = append(park, id) // the opportunity row is gone or its lease changed
		}
	}
	if len(park) > 0 {
		if err := db.Exec(`UPDATE opportunity_destinations SET status = 'skipped', lease_owner = NULL, lease_expires_at = NULL,
			next_check_at = now() + make_interval(secs => ?), updated_at = now() WHERE canonical_id IN ? AND lease_owner = ?`,
			s.policy.QuietRecheck.Seconds(), park, owner).Error; err != nil {
			return out, fmt.Errorf("destination: park: %w", err)
		}
	}
	return out, nil
}

// Defer gives back owner's leases on ids without enriching them: they are
// due again after d (the runner's per-host budget).
func (s *Store) Defer(ctx context.Context, owner string, ids []string, d time.Duration) error {
	if len(ids) == 0 {
		return nil
	}
	if err := s.db(ctx, false).WithContext(ctx).Exec(`UPDATE opportunity_destinations
		SET lease_owner = NULL, lease_expires_at = NULL, next_check_at = now() + make_interval(secs => ?), updated_at = now()
		WHERE canonical_id IN ? AND lease_owner = ?`, d.Seconds(), ids, owner).Error; err != nil {
		return fmt.Errorf("destination: defer: %w", err)
	}
	return nil
}

// ErrLostLease: the row's lease was taken over before the result was saved.
var ErrLostLease = errors.New("destination: lease lost")

// destinationAttr is attributes.destination on an opportunity: the merge's
// provenance, and the lock the catalogue upsert honours
// (jobqueue.destinationLockSQL).
type destinationAttr struct {
	URL      string `json:"url,omitempty"`
	ApplyURL string `json:"apply_url,omitempty"`
	// BoardApplyURL is the apply URL the listing had before the destination
	// rewrote it, restored when the hold is dropped (unlock).
	BoardApplyURL string            `json:"board_apply_url,omitempty"`
	Method        string            `json:"method,omitempty"`
	Status        string            `json:"status"`
	ListingURLs   []string          `json:"listing_urls"`
	Fields        map[string]string `json:"fields"`
}

// opportunityRow is the locked current state of the listing at save time.
type opportunityRow struct {
	ApplyURL       string
	Description    string
	DescriptionRaw string
	Status         string
	Attributes     string
	ListingKey     string
}

// Save applies a result: merges a matching destination into the listing,
// records a closed destination (a signal only, never a status change), and
// schedules the next check. The listing and its destination state are
// claimed with optimistic guards; when its lineage changed since the claim
// nothing is merged and the row is due again at once.
func (s *Store) Save(ctx context.Context, owner string, l Listing, res Result) error {
	return s.db(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := dataguard.Claim(tx, "opportunity:"+l.CanonicalID, "opportunity_destination:"+l.CanonicalID); err != nil {
			return fmt.Errorf("destination: claim listing: %w", err)
		}
		var cur []opportunityRow
		if err := tx.Raw(`SELECT o.apply_url, COALESCE(o.description,'') AS description, COALESCE(o.description_raw,'') AS description_raw,
				o.status, COALESCE(o.attributes,'{}'::jsonb)::text AS attributes, `+listingKeySQL+` AS listing_key
			FROM opportunities o WHERE o.canonical_id = ?`, l.CanonicalID).Scan(&cur).Error; err != nil {
			return fmt.Errorf("destination: read listing: %w", err)
		}
		var lease []string
		if err := tx.Raw(`SELECT canonical_id FROM opportunity_destinations WHERE canonical_id = ? AND lease_owner = ?`,
			l.CanonicalID, owner).Scan(&lease).Error; err != nil {
			return fmt.Errorf("destination: read state: %w", err)
		}
		if len(lease) == 0 {
			return ErrLostLease
		}
		if len(cur) == 0 {
			if err := tx.Exec(`DELETE FROM opportunity_destinations WHERE canonical_id = ?`, l.CanonicalID).Error; err != nil {
				return fmt.Errorf("destination: drop state of a gone listing: %w", err)
			}
			return nil
		}
		row := cur[0]
		if row.ListingKey != l.ListingKey {
			if err := tx.Exec(`UPDATE opportunity_destinations SET lease_owner = NULL, lease_expires_at = NULL, next_check_at = now(), updated_at = now()
				WHERE canonical_id = ?`, l.CanonicalID).Error; err != nil {
				return fmt.Errorf("destination: requeue changed listing: %w", err)
			}
			return nil
		}
		attrs := map[string]any{}
		_ = json.Unmarshal([]byte(row.Attributes), &attrs)
		prevDest := readDestinationAttr(attrs)

		st := stateUpdate{status: res.Outcome, reason: res.Reason}
		switch res.Outcome {
		case OutcomeMerged:
			if err := s.merge(tx, l, row, attrs, prevDest, res, &st); err != nil {
				return err
			}
		case OutcomeClosed:
			if err := s.close(tx, l, attrs, prevDest, res); err != nil {
				return err
			}
		case OutcomeMismatch:
			// The destination is now another job: it no longer vouches for
			// the listing. Drop the lock so the boards' values apply again.
			// (Not for
			// no_destination: failing to find the link is not evidence.)
			if err := s.unlock(tx, l.CanonicalID, row, l.ListingURLs, attrs, prevDest, res.Outcome); err != nil {
				return err
			}
		}
		return s.saveState(tx, l, res, st)
	})
}

type stateUpdate struct {
	status, reason   string
	fields           map[string]string
	descHash         string
	listingChars     int
	destinationChars int
	merged           bool
}

func readDestinationAttr(attrs map[string]any) *destinationAttr {
	raw, ok := attrs["destination"]
	if !ok {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var d destinationAttr
	if json.Unmarshal(b, &d) != nil {
		return nil
	}
	return &d
}

func hashText(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Merge field keys (attributes.destination.fields; the catalogue upsert
// keeps a field the destination supplied).
const (
	FieldDescription = "description"
	FieldApplyURL    = "apply_url"
	FieldDeadline    = "deadline"
	FieldLocation    = "location"
	FieldSalary      = "salary"
)

const (
	fromDestination = "destination"
	fromListing     = "listing"
)

// merge writes the destination's fields over the listing's.
func (s *Store) merge(tx *gorm.DB, l Listing, row opportunityRow, attrs map[string]any, prev *destinationAttr, res Result, st *stateUpdate) error {
	p := res.Posting
	fields := map[string]string{FieldDescription: fromListing, FieldApplyURL: fromListing, FieldDeadline: fromListing,
		FieldLocation: fromListing, FieldSalary: fromListing}
	sets := map[string]any{}
	resetPeel := false

	// Description: the destination's text, routed through the how-to-apply
	// peel like any crawled text: it is stored privately in description_raw
	// and only the peeled part becomes public, so application instructions
	// stay paywalled.
	listingText := plainText(l.Description)
	if t := plainText(l.DescriptionRaw); len(t) > len(listingText) {
		listingText = t
	}
	destText := p.DescriptionText()
	st.listingChars, st.destinationChars = utf8Len(listingText), utf8Len(destText)
	useDesc := utf8Len(destText) >= jobqueue.MinPeelRunes
	if p.Method == MethodReadable || p.Method == MethodLLM {
		// Unstructured reads only win when they are not a teaser.
		useDesc = useDesc && float64(st.destinationChars) >= 0.6*float64(st.listingChars)
	}
	if useDesc {
		fields[FieldDescription] = fromDestination
		h := hashText(p.DescriptionHTML)
		st.descHash = h
		locked := prev != nil && prev.Fields[FieldDescription] == fromDestination
		if h != l.Prior.DescriptionHash || !locked {
			raw, mark := planDescription(row.DescriptionRaw, l.PeelMark, p.DescriptionHTML)
			sets["description_raw"] = raw
			attrs[jobqueue.PeelMarkKey] = mark
			resetPeel = true
		}
	}
	if s.policy.RewriteApplyURL && res.ApplyURL != "" && crawlpolicy.ListingTerms(attrs) == "" {
		fields[FieldApplyURL] = fromDestination
		if res.ApplyURL != row.ApplyURL {
			sets["apply_url"] = res.ApplyURL
		}
	}
	now := time.Now()
	// A deadline only ever moves later: an earlier (or a first) deadline
	// from the destination would expire the listing sooner than its boards
	// do, and enrichment never takes a listing down.
	if p.Deadline != nil && l.Deadline != nil && domain.DeadlineOpen(p.Deadline, now) &&
		domain.DeadlineClosesAt(*p.Deadline).After(domain.DeadlineClosesAt(*l.Deadline)) {
		fields[FieldDeadline] = fromDestination
		sets["deadline"] = *p.Deadline
	}
	if p.Country != "" && (l.Country == "" || strings.EqualFold(l.Country, p.Country)) {
		fields[FieldLocation] = fromDestination
		if !strings.EqualFold(l.Country, p.Country) {
			sets["country"] = p.Country
		}
		if p.City != "" && p.City != l.City {
			sets["city"] = p.City
		}
		if p.Region != "" && p.Region != l.Region {
			sets["region"] = p.Region
		}
	}
	if (p.SalaryMin > 0 || p.SalaryMax > 0) && len(p.Currency) == 3 {
		fields[FieldSalary] = fromDestination
		lo, hi := p.SalaryMin, p.SalaryMax
		if lo == 0 {
			lo = hi
		}
		if hi == 0 {
			hi = lo
		}
		if lo != l.AmountMin || hi != l.AmountMax || !strings.EqualFold(p.Currency, l.Currency) {
			sets["amount_min"], sets["amount_max"], sets["currency"] = lo, hi, p.Currency
		}
	}
	dest := destinationAttr{URL: res.DestinationURL, ApplyURL: res.ApplyURL, Method: p.Method, Status: OutcomeMerged,
		ListingURLs: l.ListingURLs, Fields: fields}
	if fields[FieldApplyURL] == fromDestination {
		dest.BoardApplyURL = boardApplyURL(row, prev)
	}
	changedAttr := prev == nil || !sameDestination(*prev, dest)
	st.fields, st.merged = fields, true
	if len(sets) == 0 && !changedAttr && !resetPeel {
		return nil
	}
	attrs["destination"] = dest
	if resetPeel {
		for _, k := range []string{jobqueue.PeelAttemptsKey, jobqueue.PeelFailedAtKey, "how_to_apply_peel_unavailable_at", "how_to_apply_peel_unavailable_count"} {
			delete(attrs, k)
		}
	}
	return writeRow(tx, l.CanonicalID, sets, attrs)
}

// planDescription decides how new destination text enters the peel: text
// already waiting (held or edited) is replaced and keeps its marker; a
// listing whose public description is a peel result (or a legacy row) is
// marked stale, so its public description stays until the re-peel
// publishes the destination text.
func planDescription(raw, mark, text string) (newRaw, newMark string) {
	if jobqueue.TrimPeelText(raw) != "" || mark == jobqueue.PeelPending || mark == jobqueue.PeelFailed {
		if mark == jobqueue.PeelStale {
			return text, jobqueue.PeelStale
		}
		return text, jobqueue.PeelPending
	}
	return text, jobqueue.PeelStale
}

func sameDestination(a, b destinationAttr) bool {
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	return string(ja) == string(jb)
}

func writeRow(tx *gorm.DB, id string, sets map[string]any, attrs map[string]any) error {
	b, err := json.Marshal(attrs)
	if err != nil {
		return fmt.Errorf("destination: marshal attributes: %w", err)
	}
	updates := map[string]any{"attributes": gorm.Expr("?::jsonb", string(b)), "updated_at": gorm.Expr("now()")}
	for k, v := range sets {
		updates[k] = v
	}
	if err := tx.Table("opportunities").Where("canonical_id = ?", id).Updates(updates).Error; err != nil {
		return fmt.Errorf("destination: merge listing: %w", err)
	}
	return nil
}

// close records that the destination says the job is closed. It is a signal
// only (attributes.destination.status and the opportunity_destinations
// row): enrichment never changes a listing's status or visibility. Taking a
// listing down is the reconcile's and expiry's business, which read the
// boards' own observations.
func (s *Store) close(tx *gorm.DB, l Listing, attrs map[string]any, prev *destinationAttr, res Result) error {
	fields := map[string]string{}
	if prev != nil && prev.Fields != nil {
		fields = prev.Fields
	}
	dest := destinationAttr{URL: res.DestinationURL, Method: res.Method(), Status: OutcomeClosed, ListingURLs: l.ListingURLs, Fields: fields}
	if prev != nil {
		dest.ApplyURL, dest.BoardApplyURL = prev.ApplyURL, prev.BoardApplyURL
	}
	attrs["destination"] = dest
	return writeRow(tx, l.CanonicalID, nil, attrs)
}

// boardApplyURL is the apply URL the listing had before the destination's
// hold: recorded by the hold already in place, else the current one (no
// hold yet, so it is still the board's). A hold recorded before the field
// existed has none: "" (unlock then falls back to the board lineage).
func boardApplyURL(row opportunityRow, prev *destinationAttr) string {
	if prev != nil && prev.Fields[FieldApplyURL] == fromDestination {
		return prev.BoardApplyURL
	}
	return row.ApplyURL
}

// restoreApplyURL is the apply URL a dropped hold gives back: the one the
// listing had before enrichment while a board still sends it, else the
// newest board apply URL (listingURLs, newest first), else "".
func restoreApplyURL(prev *destinationAttr, listingURLs []string) string {
	if b := prev.BoardApplyURL; b != "" && (len(listingURLs) == 0 || slices.Contains(listingURLs, b)) {
		return b
	}
	if len(listingURLs) > 0 {
		return listingURLs[0]
	}
	return ""
}

// unlock removes the destination's hold on the listing's fields. An apply
// URL the destination wrote goes back at once, rather than at the board's
// next crawl: the one the listing had before enrichment, or the newest
// board apply URL when that is no longer sent (restoreApplyURL).
func (s *Store) unlock(tx *gorm.DB, id string, row opportunityRow, listingURLs []string, attrs map[string]any, prev *destinationAttr, outcome string) error {
	if prev == nil {
		return nil
	}
	sets := map[string]any{}
	if prev.Fields[FieldApplyURL] == fromDestination {
		if u := restoreApplyURL(prev, listingURLs); u != "" && u != row.ApplyURL {
			sets["apply_url"] = u
		}
	}
	attrs["destination"] = destinationAttr{URL: prev.URL, Status: outcome, ListingURLs: prev.ListingURLs, Fields: map[string]string{}}
	return writeRow(tx, id, sets, attrs)
}

// release drops an earlier enrichment's hold on a listing that may no
// longer be enriched (restrictedSQL), restoring the board's apply URL.
func (s *Store) release(ctx context.Context, id string, listingURLs []string) error {
	return s.db(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := dataguard.Claim(tx, "opportunity:"+id); err != nil {
			return fmt.Errorf("destination: claim restricted listing: %w", err)
		}
		var cur []opportunityRow
		if err := tx.Raw(`SELECT o.apply_url, COALESCE(o.attributes,'{}'::jsonb)::text AS attributes
			FROM opportunities o WHERE o.canonical_id = ?`, id).Scan(&cur).Error; err != nil {
			return fmt.Errorf("destination: read restricted listing: %w", err)
		}
		if len(cur) == 0 {
			return nil
		}
		attrs := map[string]any{}
		_ = json.Unmarshal([]byte(cur[0].Attributes), &attrs)
		prev := readDestinationAttr(attrs)
		if prev == nil || prev.Status == OutcomeRestricted {
			return nil
		}
		return s.unlock(tx, id, cur[0], listingURLs, attrs, prev, OutcomeRestricted)
	})
}

// next is when a result is checked again.
func (s *Store) next(res Result, attempts int) time.Duration {
	p := s.policy
	switch res.Outcome {
	case OutcomeMerged:
		return p.Recheck
	case OutcomeClosing:
		return p.ClosingRecheck
	case OutcomeClosed:
		return p.ClosedRecheck
	case OutcomeTrap, OutcomeBlocked:
		return p.TrapRecheck
	case OutcomeRateLimited:
		// The host asked us to slow down: not a failure, so no attempt is
		// counted, but never sooner than it asked.
		return max(res.RetryAfter, p.RetryBase)
	case OutcomeUnreachable:
		d := p.RetryBase
		for i := 1; i < attempts && d < p.RetryMax; i++ {
			d *= 2
		}
		return min(d, p.RetryMax)
	default:
		return p.QuietRecheck
	}
}

func (s *Store) saveState(tx *gorm.DB, l Listing, res Result, st stateUpdate) error {
	attempts := 0
	if res.Outcome == OutcomeUnreachable {
		attempts = l.Prior.Attempts + 1
	}
	sightings := 0
	switch res.Outcome {
	case OutcomeClosing:
		sightings = l.Prior.ClosedSightings + 1
	case OutcomeClosed:
		sightings = max(l.Prior.ClosedSightings, 1) + 1
	}
	updates := map[string]any{
		"status": res.Outcome, "reason": res.Reason, "listing_key": l.ListingKey,
		"attempts": attempts, "closed_sightings": sightings,
		"next_check_at": gorm.Expr("now() + make_interval(secs => ?)", s.next(res, attempts).Seconds()),
		"lease_owner":   nil, "lease_expires_at": nil, "last_error": nil, "updated_at": gorm.Expr("now()"),
	}
	if len(l.ListingURLs) > 0 {
		updates["listing_url"] = l.ListingURLs[0]
	}
	if res.DestinationURL != "" {
		updates["destination_url"] = res.DestinationURL
		updates["destination_domain"] = RegistrableDomain(res.DestinationURL)
		updates["destination_fetched_at"] = res.FetchedAt
	} else if res.BlockedDomain != "" {
		updates["destination_domain"] = res.BlockedDomain
	}
	if m := res.Method(); m != "" {
		updates["method"] = m
	}
	if st.merged {
		fs, _ := json.Marshal(st.fields)
		updates["field_sources"] = gorm.Expr("?::jsonb", string(fs))
		updates["apply_url"] = res.ApplyURL
		updates["merged_at"] = gorm.Expr("now()")
		updates["listing_chars"] = st.listingChars
		updates["destination_chars"] = st.destinationChars
		if st.descHash != "" {
			updates["description_hash"] = st.descHash
		}
	}
	switch res.Outcome {
	case OutcomeClosed:
		updates["closed_at"] = gorm.Expr("COALESCE(closed_at, now())")
	case OutcomeMerged:
		updates["closed_at"] = nil
	}
	if err := tx.Model(&Record{}).Where("canonical_id = ?", l.CanonicalID).Updates(updates).Error; err != nil {
		return fmt.Errorf("destination: save state: %w", err)
	}
	return nil
}

// StatusCount is one row of Stats.
type StatusCount struct {
	Status string `json:"status"`
	Count  int64  `json:"count"`
	// Improved counts merged listings whose description grew by at least
	// 10% (or replaced a placeholder).
	Improved int64 `json:"improved"`
}

// Stats counts enrichment rows by status.
func (s *Store) Stats(ctx context.Context) ([]StatusCount, error) {
	var out []StatusCount
	err := s.db(ctx, true).WithContext(ctx).Raw(`
SELECT status, count(*) AS count,
       count(*) FILTER (WHERE destination_chars > 0 AND destination_chars >= listing_chars * 1.1) AS improved
  FROM opportunity_destinations GROUP BY status ORDER BY count(*) DESC`).Scan(&out).Error
	if err != nil {
		return nil, fmt.Errorf("destination: stats: %w", err)
	}
	return out, nil
}

// BlockedDomains lists the destination domains that refused us most.
func (s *Store) BlockedDomains(ctx context.Context, limit int) ([]StatusCount, error) {
	var out []StatusCount
	err := s.db(ctx, true).WithContext(ctx).Raw(`
SELECT destination_domain AS status, count(*) AS count, 0 AS improved
  FROM opportunity_destinations WHERE status IN ('blocked','trap') AND destination_domain <> ''
 GROUP BY destination_domain ORDER BY count(*) DESC LIMIT ?`, limit).Scan(&out).Error
	if err != nil {
		return nil, fmt.Errorf("destination: blocked domains: %w", err)
	}
	return out, nil
}
