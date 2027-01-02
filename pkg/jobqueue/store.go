// Package jobqueue implements the PostgreSQL-backed ingestion queue and the
// atomic canonical-opportunity write path.
package jobqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/lib/pq"
	"github.com/rs/xid"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/backoff"
	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
)

type DBFunc func(context.Context, bool) *gorm.DB

type Store struct {
	db         DBFunc
	productDB  DBFunc // optional product SoT (Neon); nil → same as db
	maxPending int64
	// ingestLease is the worker's claim lease (WithIngestLease); it sizes the
	// post-deactivation follow-up sweep.
	ingestLease time.Duration
	// unpeeled is what an unpeeled listing publishes (WithUnpeeledMode);
	// empty means UnpeeledHold.
	unpeeled UnpeeledMode
	// reconcile is the source-reconciliation policy (WithReconcilePolicy);
	// nil uses DefaultReconcilePolicy (enforce).
	reconcile *ReconcilePolicy
	// retention is the age retention policy (WithRetention); the zero
	// policy expires nothing.
	retention RetentionPolicy
	// lineageNoSourceURL: the product database has no
	// opportunity_sources.source_url yet (DetectLineageColumns).
	lineageNoSourceURL bool
	// unpeeledFn and reconcileFn, when set, are read on every use instead of
	// the fixed values above (runtime settings: an admin change applies
	// without a restart).
	unpeeledFn  func() UnpeeledMode
	reconcileFn func() ReconcilePolicy
	// postTrustedAfterApprovals is WithPostTrustedAfterApprovals; nil uses
	// DefaultPostTrustedAfterApprovals.
	postTrustedAfterApprovals *int
}

// lineageUpsertSQL upserts one opportunity_sources row; %[1]s and %[2]s
// carry the source_url column, value and update (empty when the column is
// absent).
const lineageUpsertSQL = `INSERT INTO opportunity_sources
	(canonical_id, source_id, external_id, apply_url%[1]s, content_hash, first_seen_at, last_seen_at, last_crawl_run_id, inactive_after, active)
	VALUES (?, ?, ?, ?%[2]s, NULLIF(?,''), ?, ?, NULLIF(?,''), NULL, true)
	ON CONFLICT (canonical_id,source_id,external_id) DO UPDATE SET
	apply_url=EXCLUDED.apply_url,%[3]s
	content_hash=COALESCE(EXCLUDED.content_hash,opportunity_sources.content_hash),
	last_seen_at=GREATEST(EXCLUDED.last_seen_at,opportunity_sources.last_seen_at),
	last_crawl_run_id=CASE WHEN EXCLUDED.last_seen_at >= opportunity_sources.last_seen_at THEN EXCLUDED.last_crawl_run_id ELSE opportunity_sources.last_crawl_run_id END,
	active=CASE WHEN EXCLUDED.last_seen_at >= COALESCE(opportunity_sources.inactive_after,'-infinity'::timestamptz) THEN true ELSE opportunity_sources.active END,
	inactive_after=CASE WHEN EXCLUDED.last_seen_at >= COALESCE(opportunity_sources.inactive_after,'-infinity'::timestamptz) THEN NULL ELSE opportunity_sources.inactive_after END`

var (
	lineageWithSourceURL    = fmt.Sprintf(lineageUpsertSQL, ", source_url", ", NULLIF(?,'')", "\n\tsource_url=COALESCE(EXCLUDED.source_url,opportunity_sources.source_url),")
	lineageWithoutSourceURL = fmt.Sprintf(lineageUpsertSQL, "", "", "")
)

// lineageUpsert is the lineage upsert and its arguments. While the product
// database lacks opportunity_sources.source_url (a worker rolled out before
// the matching setup Job added it; DetectLineageColumns), the page URL is
// not written rather than every ingest failing.
func (s *Store) lineageUpsert(canonicalID string, c Canonical, contentHash, runID string) (string, []any) {
	if s.lineageNoSourceURL {
		return lineageWithoutSourceURL, []any{canonicalID, c.SourceID, c.ExternalID, c.ApplyURL, contentHash, c.SeenAt, c.SeenAt, runID}
	}
	return lineageWithSourceURL, []any{canonicalID, c.SourceID, c.ExternalID, c.ApplyURL, strings.TrimSpace(c.SourceURL),
		contentHash, c.SeenAt, c.SeenAt, runID}
}

// DetectLineageColumns checks, once at worker start, whether the product
// database has opportunity_sources.source_url. Without it (the setup Job
// that adds it has not finished) the lineage upsert leaves it out, so
// ingest does not fail. Transitional: remove once every environment runs
// the release that adds the column. A failed check is treated as absent.
func (s *Store) DetectLineageColumns(ctx context.Context) (hasSourceURL bool, err error) {
	if s == nil {
		return false, errors.New("jobqueue: store is not configured")
	}
	var n int64
	err = s.product()(ctx, true).WithContext(ctx).Raw(`SELECT count(*) FROM information_schema.columns
		WHERE table_schema = current_schema() AND table_name = 'opportunity_sources' AND column_name = 'source_url'`).Scan(&n).Error
	s.lineageNoSourceURL = err != nil || n == 0
	if err != nil {
		return false, fmt.Errorf("check opportunity_sources.source_url: %w", err)
	}
	return n > 0, nil
}

// WithUnpeeledMode sets what the public description shows for a listing
// whose how_to_apply is not peeled yet (HOW_TO_APPLY_UNPEELED_MODE).
func (s *Store) WithUnpeeledMode(m UnpeeledMode) *Store {
	if s != nil {
		s.unpeeled = m
	}
	return s
}

// WithUnpeeledModeFunc makes the store read the unpeeled mode from fn on
// every ingest (runtime settings). It takes precedence over WithUnpeeledMode.
func (s *Store) WithUnpeeledModeFunc(fn func() UnpeeledMode) *Store {
	if s != nil {
		s.unpeeledFn = fn
	}
	return s
}

func (s *Store) unpeeledMode() UnpeeledMode {
	if s == nil {
		return UnpeeledHold
	}
	m := s.unpeeled
	if s.unpeeledFn != nil {
		m = s.unpeeledFn()
	}
	if m == "" {
		return UnpeeledHold
	}
	return m
}

func New(db DBFunc) *Store { return &Store{db: db} }

// WithProductDB sets a separate database for catalog/serving writes
// (opportunities, identities, lineage, embeddings). Queue claim/ack and
// ingest events stay on the crawl DB (db). When productDB is nil, Complete
// uses a single transaction on db (legacy single-database mode).
func (s *Store) WithProductDB(product DBFunc) *Store {
	if s == nil {
		return s
	}
	s.productDB = product
	return s
}

func (s *Store) product() DBFunc {
	if s != nil && s.productDB != nil {
		return s.productDB
	}
	return s.db
}

func (s *Store) dualDB() bool {
	return s != nil && s.productDB != nil
}

// NewProducer adds a hard queue-credit ceiling for crawler processes.
func NewProducer(db DBFunc, maxPending int64) *Store {
	return &Store{db: db, maxPending: maxPending}
}

var ErrCapacity = errors.New("jobqueue: pending capacity exhausted")

// ErrLostLease means the item's lease expired and another worker reclaimed
// it; this worker's result must be dropped.
var ErrLostLease = errors.New("jobqueue: lease lost to another worker")

type EnqueueRequest struct {
	VariantID, SourceID, CrawlRunID, CrawlJobID string
	IdempotencyKey                              string
	Payload                                     []byte
}

// Enqueue durably records work. A repeated crawl-page delivery is idempotent.
func (s *Store) Enqueue(ctx context.Context, r EnqueueRequest) error {
	if s == nil || s.db == nil {
		return errors.New("jobqueue: database is not configured")
	}
	if r.VariantID == "" || r.SourceID == "" || r.IdempotencyKey == "" || !json.Valid(r.Payload) {
		return errors.New("jobqueue: invalid enqueue request")
	}
	id := xid.New().String()
	return s.db(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if s.maxPending > 0 {
			if err := dataguard.Claim(tx, "job_ingest_queue_capacity"); err != nil {
				return err
			}
			var exists bool
			if err := tx.Raw(`SELECT EXISTS(SELECT 1 FROM job_ingest_queue WHERE idempotency_key=?)`, r.IdempotencyKey).Scan(&exists).Error; err != nil {
				return err
			}
			if exists {
				return nil
			}
			var pending int64
			if err := tx.Raw(`SELECT count(*) FROM job_ingest_queue WHERE status IN ('pending','retry','processing')`).Scan(&pending).Error; err != nil {
				return err
			}
			if pending >= s.maxPending {
				return ErrCapacity
			}
		}
		result := tx.Exec(`INSERT INTO job_ingest_queue
			(id, variant_id, source_id, crawl_run_id, crawl_job_id, idempotency_key, payload)
			VALUES (?, ?, ?, NULLIF(?,''), NULLIF(?,''), ?, ?::jsonb)
			ON CONFLICT (idempotency_key) DO NOTHING`,
			id, r.VariantID, r.SourceID, r.CrawlRunID, r.CrawlJobID, r.IdempotencyKey, string(r.Payload))
		if result.Error != nil {
			return fmt.Errorf("enqueue job: %w", result.Error)
		}
		if result.RowsAffected == 0 {
			return nil
		}
		return appendEvent(tx, id, r.VariantID, r.SourceID, "enqueued", 0, `{}`)
	})
}

// RecordRejected appends an immutable audit fact for a record rejected before
// it became queue work.
func (s *Store) RecordRejected(ctx context.Context, variantID, sourceID string, details any) error {
	if s == nil || s.db == nil {
		return errors.New("jobqueue: database is not configured")
	}
	b, err := json.Marshal(details)
	if err != nil {
		return err
	}
	return appendEvent(s.db(ctx, false).WithContext(ctx), xid.New().String(), variantID, sourceID, "rejected", 0, string(b))
}

type Item struct {
	ID, VariantID, SourceID, CrawlRunID, CrawlJobID string
	// ClaimedBy is the lease owner; acks, retries and discards are fenced on
	// it so a worker whose lease expired cannot resolve someone else's claim.
	ClaimedBy string
	Payload   []byte
	Attempt   int
}

// Claim leases disjoint work across replicas and reclaims expired leases.
// Each claim is a conditional update that rechecks the due predicate at
// commit time, so concurrent workers never receive the same row.
func (s *Store) Claim(ctx context.Context, owner string, limit int, lease time.Duration) ([]Item, error) {
	if limit <= 0 {
		limit = 100
	}
	if lease <= 0 {
		lease = 2 * time.Minute
	}
	rows := make([]Item, 0, limit)
	for attempt := 0; len(rows) < limit && attempt < 1000; attempt++ {
		var batch []Item
		err := s.db(ctx, false).WithContext(ctx).Raw(`WITH picked AS (
		SELECT id FROM job_ingest_queue
		WHERE ((status IN ('pending','retry') AND available_at <= now())
		    OR (status = 'processing' AND lease_expires_at < now()))
		ORDER BY available_at, created_at
		LIMIT ?
	)
	UPDATE job_ingest_queue q SET status='processing', attempt=q.attempt+1,
		claimed_at=now(), lease_expires_at=now()+make_interval(secs => ?),
		claimed_by=?, updated_at=now()
	FROM picked WHERE q.id=picked.id
	  AND ((q.status IN ('pending','retry') AND q.available_at <= now())
	    OR (q.status = 'processing' AND q.lease_expires_at < now()))
	RETURNING q.id, q.variant_id, q.source_id,
		COALESCE(q.crawl_run_id,''), COALESCE(q.crawl_job_id,''),
		q.claimed_by, q.payload::text AS payload, q.attempt`, limit-len(rows), lease.Seconds(), owner).Scan(&batch).Error
		if err != nil {
			return nil, fmt.Errorf("claim jobs: %w", err)
		}
		if len(batch) > 0 {
			rows = append(rows, batch...)
			break
		}
		var due bool
		if err := s.db(ctx, false).WithContext(ctx).Raw(`SELECT EXISTS (
			SELECT 1 FROM job_ingest_queue
			WHERE ((status IN ('pending','retry') AND available_at <= now())
			    OR (status = 'processing' AND lease_expires_at < now())))`).Scan(&due).Error; err != nil {
			return nil, fmt.Errorf("claim jobs: %w", err)
		}
		if !due {
			break
		}
	}
	return rows, nil
}

type Stats struct {
	Pending   int64
	OldestAge time.Duration
}

func (s *Store) Stats(ctx context.Context) (Stats, error) {
	var row struct {
		Pending       int64
		OldestSeconds float64
	}
	err := s.db(ctx, true).WithContext(ctx).Raw(`SELECT count(*) AS pending,
		COALESCE(EXTRACT(epoch FROM now()-min(created_at)),0) AS oldest_seconds
		FROM job_ingest_queue WHERE status IN ('pending','retry','processing')`).Scan(&row).Error
	return Stats{Pending: row.Pending, OldestAge: time.Duration(row.OldestSeconds * float64(time.Second))}, err
}

// DeactivateSource removes one source's lineage and hides canonicals that no
// longer have any active source behind them. Catalog tables live on the
// product database; the crawler (crawl DB only) must use
// RequestSourceDeactivation instead.
func (s *Store) DeactivateSource(ctx context.Context, sourceID, reason string) error {
	return s.product()(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Exec(`UPDATE opportunity_sources SET active=false WHERE source_id=?`, sourceID).Error; err != nil {
			return err
		}
		return tx.Exec(`UPDATE opportunities o SET hidden=true, hidden_reason=?, updated_at=now()
			WHERE o.hidden = false
			AND EXISTS (SELECT 1 FROM opportunity_sources os WHERE os.canonical_id=o.canonical_id AND os.source_id=? )
			AND NOT EXISTS (SELECT 1 FROM opportunity_sources active WHERE active.canonical_id=o.canonical_id AND active.active=true)`, reason, sourceID).Error
	})
}

// systemHiddenReasons are the hidden_reason values the catalogue itself
// writes (lineage-derived hides, recomputed from the lineage on every
// ingest). Any other reason on a hidden listing is a moderator's (admin
// hide, flag resolution, operator removal) and survives re-crawls.
var systemHiddenReasons = []string{"smoke-test source", reconcileHiddenReason, expiredHiddenReason}

// systemHiddenReasonPrefix: DeactivateSource reasons ("source stopped: ...").
const systemHiddenReasonPrefix = domain.HiddenSourceStopped

// HeldHiddenReason is the hidden_reason of a listing held for review for
// reason (crawlaccept hold reasons), "" for none. Discriminatory holds
// (gender, age, tribe, religion) are named as such; other reasons are the
// suspected scam holds. Either is not a system reason, so crawls keep the
// listing hidden and a moderator's release ends the hold for good.
func HeldHiddenReason(reason string) string {
	if reason == "" {
		return ""
	}
	if crawlaccept.IsDiscriminatoryHoldReason(reason) {
		return "held: discriminatory ad (" + reason + ")"
	}
	return "held: suspected scam (" + reason + ")"
}

// moderatedSQL is the predicate "this row is hidden by a moderator" for the
// opportunities table or alias a.
func moderatedSQL(a string) string {
	quoted := make([]string, len(systemHiddenReasons))
	for i, r := range systemHiddenReasons {
		quoted[i] = "'" + r + "'"
	}
	return "(" + a + ".hidden AND COALESCE(" + a + ".hidden_reason,'') NOT IN (" + strings.Join(quoted, ",") +
		") AND COALESCE(" + a + ".hidden_reason,'') NOT LIKE '" + systemHiddenReasonPrefix + "%')"
}

type Canonical struct {
	CandidateID, HardKey, Kind, SourceID, ExternalID, Title string
	Description, HowToApply, IssuingEntity                  string
	Country, Region, City                                   string
	ApplyURL, Currency, EmploymentType, Seniority, GeoScope string
	// SourceURL is the board page the listing was read from (lineage).
	SourceURL            string
	Remote               bool
	AmountMin, AmountMax float64
	PostedAt, Deadline   *time.Time
	// PostedAtClamped marks a PostedAt the ingest capped at the read time
	// (the source said a future date): it is no real posting date, so it
	// only ever moves a stored date back, never forward.
	PostedAtClamped bool
	SeenAt          time.Time
	Attributes      map[string]any
	// BoardDefaultDeadline marks a source that stamps a crawl-day + 30
	// deadline on listings stating none (domain.StampsBoardDefaultDeadline):
	// when this observation carries no deadline, a stored one matching that
	// default is cleared rather than kept.
	BoardDefaultDeadline bool
	// HoldReason, when set, keeps a new listing off the site for review
	// (crawlaccept.HoldReason: a suspected scam or a discriminatory ad): it
	// is stored hidden with this as its hidden_reason, which a crawl never
	// clears, until a moderator unhides it. A listing already in the
	// catalogue is not held again.
	HoldReason string
}

// SetEmbedding writes a pgvector embedding for an opportunity. Fail-open
// callers should log and continue when this returns an error — a missing
// vector degrades search to non-ANN paths rather than blocking ingest.
// vec must match the column width (vector(1024)).
//
// contentHash is the FreshnessKey carried by the embed job; it is stored as
// embedded_content_hash so a later observation of the same input is known to
// be embedded already. Empty (an old payload, a backfill) leaves the stored
// key unchanged, which at worst costs one extra re-embed.
func (s *Store) SetEmbedding(ctx context.Context, canonicalID string, vec []float32, contentHash string) error {
	if s == nil || s.db == nil {
		return errors.New("jobqueue: database is not configured")
	}
	if canonicalID == "" || len(vec) == 0 {
		return errors.New("jobqueue: invalid embedding write")
	}
	lit := vectorLiteral(vec)
	return s.product()(ctx, false).WithContext(ctx).Exec(
		`UPDATE opportunities SET embedding = ?::vector, embedding_version = ?,
		   embedded_content_hash = COALESCE(NULLIF(?, ''), embedded_content_hash), updated_at = now()
		 WHERE canonical_id = ?`,
		lit, extraction.DocumentEmbedVersion, contentHash, canonicalID,
	).Error
}

// StaleEmbedding is a live listing whose vector predates
// extraction.DocumentEmbedVersion.
type StaleEmbedding struct {
	CanonicalID   string
	Title         string
	IssuingEntity string
	Description   string
}

// ClaimStaleEmbeddings leases up to limit live listings whose stored vector
// was built with an older document format (or is missing), oldest version
// first, for lease. Each row is claimed by a conditional update, so
// concurrent replicas get disjoint rows and no transaction stays open while
// they embed.
func (s *Store) ClaimStaleEmbeddings(ctx context.Context, limit int, lease time.Duration) ([]StaleEmbedding, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("jobqueue: database is not configured")
	}
	if limit <= 0 {
		return nil, nil
	}
	rows := make([]StaleEmbedding, 0, limit)
	for attempt := 0; len(rows) < limit && attempt < 1000; attempt++ {
		var batch []StaleEmbedding
		err := s.product()(ctx, false).WithContext(ctx).Raw(
			`WITH picked AS (
			   SELECT canonical_id FROM opportunities
			    WHERE hidden = false AND status = 'active' AND embedding_version < ? AND embedding_attempts < ?
			      AND (embedding_lease_until IS NULL OR embedding_lease_until < now())
			    ORDER BY embedding_attempts, embedding_version, canonical_id
			    LIMIT ?
			 )
			 UPDATE opportunities o SET embedding_lease_until = now() + make_interval(secs => ?)
			 FROM picked
			 WHERE o.canonical_id = picked.canonical_id
			   AND o.hidden = false AND o.status = 'active' AND o.embedding_version < ? AND o.embedding_attempts < ?
			   AND (o.embedding_lease_until IS NULL OR o.embedding_lease_until < now())
			 RETURNING o.canonical_id, o.title, COALESCE(o.issuing_entity, '') AS issuing_entity,
			           COALESCE(o.description, '') AS description`,
			extraction.DocumentEmbedVersion, ReembedMaxAttempts, limit-len(rows), lease.Seconds(),
			extraction.DocumentEmbedVersion, ReembedMaxAttempts,
		).Scan(&batch).Error
		if err != nil {
			return nil, fmt.Errorf("jobqueue: claim stale embeddings: %w", err)
		}
		if len(batch) > 0 {
			rows = append(rows, batch...)
			break
		}
		var due bool
		if err := s.product()(ctx, false).WithContext(ctx).Raw(
			`SELECT EXISTS (SELECT 1 FROM opportunities
			 WHERE hidden = false AND status = 'active' AND embedding_version < ? AND embedding_attempts < ?
			   AND (embedding_lease_until IS NULL OR embedding_lease_until < now()))`,
			extraction.DocumentEmbedVersion, ReembedMaxAttempts).Scan(&due).Error; err != nil {
			return nil, fmt.Errorf("jobqueue: claim stale embeddings: %w", err)
		}
		if !due {
			break
		}
	}
	return rows, nil
}

// CountStaleEmbeddings is how many live listings still wait for the current
// document format (rows given up on excluded).
func (s *Store) CountStaleEmbeddings(ctx context.Context) (int64, error) {
	var n int64
	err := s.product()(ctx, false).WithContext(ctx).Raw(
		`SELECT count(*) FROM opportunities WHERE hidden = false AND status = 'active'
		   AND embedding_version < ? AND embedding_attempts < ?`, extraction.DocumentEmbedVersion, ReembedMaxAttempts,
	).Scan(&n).Error
	if err != nil {
		return 0, fmt.Errorf("jobqueue: count stale embeddings: %w", err)
	}
	return n, nil
}

// ReembedMaxAttempts is how many failed re-embeds a listing gets before the
// loop leaves it (its old vector stays in place).
const ReembedMaxAttempts = 5

// FailEmbedding records that the embedding service rejected one listing's
// input (not an outage: those are never counted).
func (s *Store) FailEmbedding(ctx context.Context, canonicalID string) error {
	if s == nil || s.db == nil {
		return errors.New("jobqueue: database is not configured")
	}
	return s.product()(ctx, false).WithContext(ctx).Exec(
		`UPDATE opportunities SET embedding_attempts = embedding_attempts + 1, embedding_lease_until = NULL
		 WHERE canonical_id = ?`, canonicalID,
	).Error
}

// SetEmbeddingVersioned stores a re-embedded vector unless the row was
// re-embedded at the current version meanwhile (the live embed handler).
func (s *Store) SetEmbeddingVersioned(ctx context.Context, canonicalID string, vec []float32) error {
	if s == nil || s.db == nil {
		return errors.New("jobqueue: database is not configured")
	}
	if canonicalID == "" || len(vec) == 0 {
		return errors.New("jobqueue: invalid embedding write")
	}
	return s.product()(ctx, false).WithContext(ctx).Exec(
		`UPDATE opportunities SET embedding = ?::vector, embedding_version = ?, embedding_lease_until = NULL
		 WHERE canonical_id = ? AND embedding_version < ?`,
		vectorLiteral(vec), extraction.DocumentEmbedVersion, canonicalID, extraction.DocumentEmbedVersion,
	).Error
}

// vectorLiteral renders a float32 slice as a pgvector text literal.
func vectorLiteral(v []float32) string {
	b := make([]byte, 0, 2+len(v)*12)
	b = append(b, '[')
	for i, f := range v {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, []byte(fmt.Sprintf("%g", f))...)
	}
	b = append(b, ']')
	return string(b)
}

// staleDeadlineSQL is true in the catalog upsert when the new observation
// carries no deadline and the stored one is a board's synthetic expiry: the
// day of the stored observation plus 30 days (normalize.IsBoardDefaultDeadline).
// The cleaning ingest no longer sends such a deadline, so keeping the old one
// (COALESCE) would let it expire a live listing. Only used for sources that
// stamp it (Canonical.BoardDefaultDeadline).
const staleDeadlineSQL = `(EXCLUDED.deadline IS NULL AND opportunities.deadline IS NOT NULL
	AND opportunities.deadline >= date_trunc('day', opportunities.last_seen_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' + interval '29 days 12 hours'
	AND opportunities.deadline <  date_trunc('day', opportunities.last_seen_at AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' + interval '31 days 12 hours')`

// ownsRowSQL is true when the sighting's source (the bound parameter) is the
// one that created the canonical row. A board that joined the canonical
// through the cross-source dedupe key must not rewrite its title, country
// or apply link on every sighting, or two boards would flip-flop them; it
// only fills what the creator left empty.
const ownsRowSQL = `(opportunities.source_id IS NULL OR opportunities.source_id = ?)`

// ownerStatesPaySQL is true when the sighting comes from the source that
// owns the row and states pay: its figures replace the stored ones (a
// misread no longer sticks), where other sources only raise them.
const ownerStatesPaySQL = `(` + ownsRowSQL + ` AND (EXCLUDED.amount_min IS NOT NULL OR EXCLUDED.amount_max IS NOT NULL))`

// ownerMaxSQL is the maximum an owner's sighting leaves: one that states
// only a minimum keeps a stored maximum still at or above it and clears
// one below it (never min > max).
const ownerMaxSQL = `CASE WHEN EXCLUDED.amount_max IS NULL AND opportunities.amount_max >= EXCLUDED.amount_min
	THEN opportunities.amount_max ELSE EXCLUDED.amount_max END`

// staleRegionSQL is true when the stored region is a board's "no location"
// placeholder (domain.PlaceholderCountryName) and the new observation has a
// real country and no region of its own.
const staleRegionSQL = `(EXCLUDED.region IS NULL AND EXCLUDED.country IS NOT NULL
	AND lower(btrim(COALESCE(opportunities.region, ''))) IN ('andorra'))`

// Complete resolves identity, merges the serving row and source lineage, and
// acknowledges queue work. Single-DB mode uses one transaction. Dual-DB mode
// (WithProductDB) commits product tables first, then acks the crawl queue —
// never ack on crawl before product commit. Product upserts are idempotent so
// redelivery after a failed crawl ack is safe.
func (s *Store) Complete(ctx context.Context, item Item, c Canonical) (string, error) {
	res, err := s.CompleteIngest(ctx, item, c)
	return res.CanonicalID, err
}

// CompleteIngest is Complete that also reports whether the stored embedding
// is still current for this observation (CompleteResult.EmbeddingCurrent).
func (s *Store) CompleteIngest(ctx context.Context, item Item, c Canonical) (CompleteResult, error) {
	if c.CandidateID == "" || c.HardKey == "" || c.Kind == "" || c.Title == "" || c.ApplyURL == "" {
		return CompleteResult{}, errors.New("jobqueue: canonical record misses required fields")
	}
	attrs, err := json.Marshal(c.Attributes)
	if err != nil {
		return CompleteResult{}, fmt.Errorf("marshal attributes: %w", err)
	}
	if c.SeenAt.IsZero() {
		c.SeenAt = time.Now().UTC()
	}
	normalizeCountry(&c)
	normalizeRegion(&c)
	// Drop any leaked paywalled body from attributes before persist —
	// attributes are returned on the public opportunities API.
	if c.Attributes != nil {
		delete(c.Attributes, "how_to_apply")
		attrs, err = json.Marshal(c.Attributes)
		if err != nil {
			return CompleteResult{}, fmt.Errorf("marshal attributes: %w", err)
		}
	}

	// The peel plan (planPeel) decides the public description, the private
	// description_raw and the peel marker: unpeeled text is held back from
	// the public description (HOW_TO_APPLY_UNPEELED_MODE), a peeled row keeps
	// its peeled description, and a source edit is queued for a re-peel.
	contentHash, _ := c.Attributes["content_hash"].(string)
	key := dedupeKey(c)
	var canonicalID string
	var embedCurrent, hiddenAfter bool
	var postedAfter *time.Time
	productWrite := func(tx *gorm.DB) error {
		id, idErr := resolveIdentity(tx, c, key)
		if idErr != nil {
			return idErr
		}
		canonicalID = id
		if err := dataguard.Claim(tx, "opportunity:"+canonicalID); err != nil {
			return fmt.Errorf("claim opportunity %s: %w", canonicalID, err)
		}
		prior, err := loadPeelPrior(tx, canonicalID, c.SourceID, c.ExternalID)
		if err != nil {
			return err
		}
		ePrior, err := loadEmbedPrior(tx, canonicalID, c.SourceID, c.ExternalID)
		if err != nil {
			return err
		}
		// The key and the embed job see the date the row will hold.
		c.PostedAt = mergedPostedAt(c, ePrior.PostedAt)
		postedAfter = c.PostedAt
		if c.PostedAtClamped && c.PostedAt != nil && c.Attributes != nil {
			// The attribute agrees with the column, not with today's read time.
			out := maps.Clone(c.Attributes)
			out["posted_at"] = c.PostedAt.UTC().Format(time.RFC3339)
			c.Attributes = out
			if attrs, err = json.Marshal(out); err != nil {
				return fmt.Errorf("marshal attributes: %w", err)
			}
		}
		embedCurrent = ePrior.current(FreshnessKey(c))
		plan, override := planPeel(s.unpeeledMode(), prior, c.Description, c.HowToApply, contentHash)
		if prior.Exists {
			held, herr := destinationHoldsDescription(tx, canonicalID, c.ApplyURL)
			if herr != nil {
				return herr
			}
			if held {
				// The destination's text (public, or waiting for its peel)
				// stays; the board's copy is not re-peeled over it.
				plan, override = peelPlan{Description: prior.Description, Raw: prior.Raw, Mark: prior.Mark}, true
			}
		}
		description, rowAttrs := c.Description, attrs
		if override {
			description = plan.Description
			if rowAttrs, err = withDescription(c.Attributes, plan.Description); err != nil {
				return err
			}
		}
		slug := makeSlug(c.Kind, c.Title, c.IssuingEntity, canonicalID)
		staleDeadline := "false"
		if c.BoardDefaultDeadline {
			staleDeadline = staleDeadlineSQL
		}
		postedAtSQL := "COALESCE(EXCLUDED.posted_at,opportunities.posted_at)"
		if c.PostedAtClamped {
			postedAtSQL = "LEAST(opportunities.posted_at,EXCLUDED.posted_at)"
		}
		var stored storedListing
		if err := tx.Raw(`INSERT INTO opportunities (
			canonical_id, slug, kind, source_id, title, description, how_to_apply, issuing_entity,
			country, region, city, remote, apply_url, posted_at, deadline, currency,
			amount_min, amount_max, employment_type, seniority, geo_scope, status,
			first_seen_at, last_seen_at, attributes, hidden, hidden_reason)
		VALUES (?, ?, ?, ?, ?, NULLIF(?,''), NULLIF(?,''), NULLIF(?,''), NULLIF(?,''), NULLIF(?,''),
			NULLIF(?,''), ?, ?, ?, ?, NULLIF(?,''), NULLIF(?,0), NULLIF(?,0),
			NULLIF(?,''), NULLIF(?,''), NULLIF(?,''), 'active', ?, ?, ?::jsonb, ?, NULLIF(?,''))
		ON CONFLICT (canonical_id) DO UPDATE SET
			title=CASE WHEN `+ownsRowSQL+` THEN COALESCE(NULLIF(EXCLUDED.title,''),opportunities.title) ELSE opportunities.title END,
			description=CASE WHEN length(COALESCE(EXCLUDED.description,'')) > length(COALESCE(opportunities.description,'')) THEN EXCLUDED.description ELSE opportunities.description END,
			how_to_apply=CASE
				WHEN length(COALESCE(EXCLUDED.how_to_apply,'')) > length(COALESCE(opportunities.how_to_apply,''))
				THEN EXCLUDED.how_to_apply
				ELSE COALESCE(NULLIF(EXCLUDED.how_to_apply,''), opportunities.how_to_apply)
			END,
			issuing_entity=COALESCE(EXCLUDED.issuing_entity,opportunities.issuing_entity),
			country=`+keepDestination("location", "country", "CASE WHEN "+ownsRowSQL+" THEN COALESCE(EXCLUDED.country,opportunities.country) ELSE COALESCE(opportunities.country,EXCLUDED.country) END")+`,
			region=`+keepDestination("location", "region", "CASE WHEN "+staleRegionSQL+" THEN NULL ELSE COALESCE(EXCLUDED.region,opportunities.region) END")+`,
			city=`+keepDestination("location", "city", "COALESCE(EXCLUDED.city,opportunities.city)")+`, remote=EXCLUDED.remote,
			apply_url=`+keepDestination("apply_url", "apply_url", "CASE WHEN "+ownsRowSQL+" THEN COALESCE(NULLIF(EXCLUDED.apply_url,''),opportunities.apply_url) ELSE COALESCE(NULLIF(opportunities.apply_url,''),EXCLUDED.apply_url) END")+`,
			posted_at=`+postedAtSQL+`,
			deadline=`+keepDestination("deadline", "deadline", "CASE WHEN "+staleDeadline+" THEN NULL ELSE COALESCE(EXCLUDED.deadline,opportunities.deadline) END")+`,
			currency=`+keepDestination("salary", "currency", "COALESCE(EXCLUDED.currency,opportunities.currency)")+`,
			amount_min=`+keepDestination("salary", "amount_min", "CASE WHEN "+ownerStatesPaySQL+" THEN EXCLUDED.amount_min ELSE GREATEST(COALESCE(EXCLUDED.amount_min,0),COALESCE(opportunities.amount_min,0)) END")+`,
			amount_max=`+keepDestination("salary", "amount_max", "CASE WHEN "+ownerStatesPaySQL+" THEN "+ownerMaxSQL+" ELSE GREATEST(COALESCE(EXCLUDED.amount_max,0),COALESCE(opportunities.amount_max,0)) END")+`,
			employment_type=COALESCE(EXCLUDED.employment_type,opportunities.employment_type),
			seniority=COALESCE(EXCLUDED.seniority,opportunities.seniority), geo_scope=COALESCE(EXCLUDED.geo_scope,opportunities.geo_scope),
			last_seen_at=GREATEST(EXCLUDED.last_seen_at,opportunities.last_seen_at),
			status='active',
			attributes=(opportunities.attributes
				- CASE WHEN `+staleDeadline+` THEN 'deadline' ELSE '' END
				- CASE WHEN `+staleRegionSQL+` THEN 'region' ELSE '' END) || EXCLUDED.attributes,
			hidden=(opportunities.source_id IS NOT DISTINCT FROM ?) OR `+moderatedSQL("opportunities")+`,
			hidden_reason=CASE WHEN `+moderatedSQL("opportunities")+` THEN opportunities.hidden_reason ELSE NULL END,
			updated_at=now()
		RETURNING kind, title, issuing_entity, country, source_id`,
			canonicalID, slug, c.Kind, c.SourceID, c.Title, description, c.HowToApply, c.IssuingEntity,
			c.Country, c.Region, c.City, c.Remote, c.ApplyURL, c.PostedAt, c.Deadline, c.Currency,
			c.AmountMin, c.AmountMax, c.EmploymentType, c.Seniority, c.GeoScope,
			c.SeenAt, c.SeenAt, string(rowAttrs), c.SourceID == SmokeTestSourceID || c.HoldReason != "", c.HoldReason,
			c.SourceID, c.SourceID, c.SourceID, c.SourceID, c.SourceID, SmokeTestSourceID).Scan(&stored).Error; err != nil {
			return fmt.Errorf("upsert opportunity: %w", err)
		}
		if override {
			if err := applyPeelPlan(tx, canonicalID, plan); err != nil {
				return err
			}
		}
		lineageSQL, lineageArgs := s.lineageUpsert(canonicalID, c, contentHash, item.CrawlRunID)
		if err := tx.Exec(lineageSQL, lineageArgs...).Error; err != nil {
			return fmt.Errorf("upsert source lineage: %w", err)
		}
		// A smoke-test listing stays hidden whatever its lineage says, and a
		// moderator's hide (an admin or flag takedown) is never undone by a
		// crawl: only lineage-derived hides are recomputed here.
		if err := tx.Raw(`UPDATE opportunities o SET
			hidden=(o.source_id IS NOT DISTINCT FROM @smoke) OR `+moderatedSQL("o")+`
				OR NOT EXISTS (SELECT 1 FROM opportunity_sources os WHERE os.canonical_id=o.canonical_id AND os.active=true),
			hidden_reason=CASE
				WHEN o.source_id IS NOT DISTINCT FROM @smoke THEN 'smoke-test source'
				WHEN `+moderatedSQL("o")+` THEN o.hidden_reason
				WHEN EXISTS (SELECT 1 FROM opportunity_sources os WHERE os.canonical_id=o.canonical_id AND os.active=true) THEN NULL
				ELSE 'not observed in latest full crawl' END
			WHERE o.canonical_id=@id RETURNING o.hidden`, map[string]any{"smoke": SmokeTestSourceID, "id": canonicalID}).
			Scan(&hiddenAfter).Error; err != nil {
			return fmt.Errorf("refresh opportunity visibility: %w", err)
		}
		// The upsert made the listing active; the age retention rule decides
		// whether it stays so. A sighting with a fresh posted date, or one
		// within the re-confirmation window below the ceiling, keeps (or
		// brings back) a listing; an old one expires again.
		expired, err := expireIfStale(tx, s.retention, canonicalID, time.Now())
		if err != nil {
			return err
		}
		// An expired listing is not public: like a hidden one, it is neither
		// embedded nor fanned out to candidates.
		hiddenAfter = hiddenAfter || expired
		if err := registerDedupeKey(tx, key, legacyDedupeKey(c, key), canonicalID, c.HardKey); err != nil {
			return err
		}
		return SetListingKey(tx, canonicalID, stored.listingKey())
	}

	ackCrawl := func(tx *gorm.DB) error {
		result := tx.Exec(`UPDATE job_ingest_queue SET status='processed', processed_at=now(),
			lease_expires_at=NULL, claimed_by=NULL, last_error=NULL, updated_at=now()
			WHERE id=? AND status='processing' AND claimed_by=?`, item.ID, item.ClaimedBy)
		if result.Error != nil || result.RowsAffected != 1 {
			return fmt.Errorf("complete queue item: affected=%d: %w", result.RowsAffected, result.Error)
		}
		return appendEvent(tx, item.ID, item.VariantID, item.SourceID, "processed", item.Attempt,
			fmt.Sprintf(`{"canonical_id":%q}`, canonicalID))
	}

	if s.dualDB() {
		if err := s.product()(ctx, false).WithContext(ctx).Transaction(productWrite); err != nil {
			return CompleteResult{}, err
		}
		if err := s.db(ctx, false).WithContext(ctx).Transaction(ackCrawl); err != nil {
			return CompleteResult{CanonicalID: canonicalID, EmbeddingCurrent: embedCurrent, Hidden: hiddenAfter, Committed: true, PostedAt: postedAfter}, fmt.Errorf("product committed; crawl ack failed (safe to retry): %w", err)
		}
		return CompleteResult{CanonicalID: canonicalID, EmbeddingCurrent: embedCurrent, Hidden: hiddenAfter, Committed: true, PostedAt: postedAfter}, nil
	}

	err = s.db(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := productWrite(tx); err != nil {
			return err
		}
		return ackCrawl(tx)
	})
	if err != nil {
		return CompleteResult{CanonicalID: canonicalID}, err
	}
	return CompleteResult{CanonicalID: canonicalID, EmbeddingCurrent: embedCurrent, Hidden: hiddenAfter, Committed: true, PostedAt: postedAfter}, nil
}

// ReconcileSource marks listings not observed in a completed full crawl as
// inactive, then hides canonicals with no remaining active source. It writes
// the product database, so only the dual-DB worker calls it (through the
// reconcile_source catalog command); the crawler records the request with
// RequestSourceReconcile.
//
// Lineage last seen before staleBefore (the crawl start minus the grace
// period) is deactivated with inactive_after = crawlStartedAt, so a later
// observation re-activates it. Listings already hidden for another reason
// (moderation) keep that reason.
func (s *Store) ReconcileSource(ctx context.Context, sourceID string, crawlStartedAt, staleBefore time.Time) error {
	err := s.product()(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return reconcileWrites(tx, sourceID, crawlStartedAt, staleBefore)
	})
	if err != nil {
		return fmt.Errorf("reconcile source %s: %w", sourceID, err)
	}
	return nil
}

func reconcileWrites(tx *gorm.DB, sourceID string, crawlStartedAt, staleBefore time.Time) error {
	_, err := deactivateStaleLineage(tx, sourceID, crawlStartedAt, staleBefore, reconcileHiddenReason)
	return err
}

// deactivateStaleLineage deactivates the source's lineage last seen before
// staleBefore (inactive_after = inactiveAfter, so a later observation
// re-activates it) and hides, with reason, the visible listings of the
// source left with no active lineage. It returns how many it hid.
func deactivateStaleLineage(tx *gorm.DB, sourceID string, inactiveAfter, staleBefore time.Time, reason string) (int64, error) {
	return deactivateStaleLineageOf(tx, sourceID, inactiveAfter, staleBefore, reason, nil)
}

// deactivateStaleLineageOf is deactivateStaleLineage limited, when only is
// non-nil, to the lineage of those canonicals (a chunk from oldestStale).
func deactivateStaleLineageOf(tx *gorm.DB, sourceID string, inactiveAfter, staleBefore time.Time, reason string, only []string) (int64, error) {
	// Only the canonicals whose lineage was just deactivated are candidates:
	// the hide count then equals what measureStaleLineage measured, and the
	// statement does not scan the source's whole catalogue.
	var deactivated []string
	q, args := `UPDATE opportunity_sources SET active=false, inactive_after=?
		WHERE source_id=? AND active AND last_seen_at < ?`, []any{inactiveAfter, sourceID, staleBefore}
	if only != nil {
		q += ` AND canonical_id = ANY(?)`
		args = append(args, pq.Array(only))
	}
	if err := tx.Raw(q+` RETURNING canonical_id`, args...).Scan(&deactivated).Error; err != nil {
		return 0, fmt.Errorf("deactivate unseen lineage: %w", err)
	}
	if len(deactivated) == 0 {
		return 0, nil
	}
	res := tx.Exec(`UPDATE opportunities o SET hidden=true, hidden_reason=?, updated_at=now()
		WHERE o.canonical_id = ANY(?) AND o.hidden = false
		AND NOT EXISTS (SELECT 1 FROM opportunity_sources active WHERE active.canonical_id=o.canonical_id AND active.active=true)`,
		reason, pq.Array(deactivated))
	if res.Error != nil {
		return 0, fmt.Errorf("hide unobserved listings: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (s *Store) Retry(ctx context.Context, item Item, cause error, maxAttempts int) error {
	if maxAttempts <= 0 {
		maxAttempts = 10
	}
	state, event := "retry", "retry_scheduled"
	if item.Attempt >= maxAttempts {
		state, event = "dead", "dead"
	}
	delay := backoff.Jittered(2*time.Second, 15*time.Minute, item.Attempt).Seconds()
	msg := cause.Error()
	if len(msg) > 2000 {
		msg = msg[:2000]
	}
	return s.db(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		res := tx.Exec(`UPDATE job_ingest_queue SET status=?, available_at=now()+make_interval(secs=>?),
			lease_expires_at=NULL, claimed_by=NULL, last_error=?, updated_at=now()
			WHERE id=? AND status='processing' AND claimed_by=?`,
			state, delay, msg, item.ID, item.ClaimedBy)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrLostLease
		}
		details, _ := json.Marshal(map[string]string{"error": msg})
		return appendEvent(tx, item.ID, item.VariantID, item.SourceID, event, item.Attempt, string(details))
	})
}

func appendEvent(tx *gorm.DB, ingestID, variantID, sourceID, eventType string, attempt int, details string) error {
	return tx.Exec(`INSERT INTO job_ingest_events
		(event_id, ingest_id, variant_id, source_id, event_type, attempt, details)
		VALUES (?, ?, ?, ?, ?, ?, ?::jsonb)`, xid.New().String(), ingestID, variantID, sourceID, eventType, attempt, details).Error
}
