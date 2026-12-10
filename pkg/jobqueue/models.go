package jobqueue

import (
	"encoding/json"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// SmokeTestSourceID is the designated source of synthetic listings that
// platform smoke tests write. Such a listing is never public: the schema
// (opportunities_smoke_source_hidden) refuses it unless it is hidden, and
// every public read already excludes hidden rows.
const SmokeTestSourceID = "zz-smoke-test"

// QueueRecord is mutable leased work. It deliberately remains an ordinary
// PostgreSQL table because workers update claims, attempts, and terminal state.
type QueueRecord struct {
	ID             string          `gorm:"primaryKey;type:varchar(20)"`
	VariantID      string          `gorm:"type:varchar(20);not null;uniqueIndex"`
	SourceID       string          `gorm:"type:varchar(20);not null;index;index:idx_job_ingest_queue_source_run_open,priority:1,where:status IN ('pending'\\,'retry'\\,'processing'\\,'dead')"`
	CrawlRunID     *string         `gorm:"type:varchar(20);index:idx_job_ingest_queue_source_run_open,priority:2"`
	CrawlJobID     *string         `gorm:"type:varchar(20)"`
	IdempotencyKey string          `gorm:"type:text;not null;uniqueIndex"`
	Payload        json.RawMessage `gorm:"type:jsonb;not null"`
	Status         string          `gorm:"type:varchar(16);not null;default:pending;index;check:job_ingest_queue_status_valid,status IN ('pending','processing','retry','processed','rejected','dead')"`
	Attempt        int             `gorm:"not null;default:0"`
	AvailableAt    time.Time       `gorm:"not null;default:now();index;index:job_ingest_queue_claim_idx,priority:1,where:status IN ('pending'\\,'retry')"`
	ClaimedAt      *time.Time
	LeaseExpiresAt *time.Time `gorm:"index;index:job_ingest_queue_lease_idx,where:status = 'processing'"`
	ClaimedBy      *string
	LastError      *string
	CreatedAt      time.Time  `gorm:"not null;default:now();index;index:job_ingest_queue_claim_idx,priority:2"`
	UpdatedAt      time.Time  `gorm:"not null;default:now()"`
	ProcessedAt    *time.Time `gorm:"index"`
}

func (QueueRecord) TableName() string { return "job_ingest_queue" }

type OpportunityRecord struct {
	// opportunities_sitemap_idx covers the sitemap feed's keyset scan of
	// live listings (canonical_id order; slug, kind, posted_at,
	// first_seen_at and deadline read from the index).
	CanonicalID string  `gorm:"primaryKey;type:varchar(20);index:opportunities_sitemap_idx,priority:1,where:hidden=false AND status='active'"`
	Slug        string  `gorm:"type:text;not null;uniqueIndex;index:opportunities_sitemap_idx,priority:2"`
	Kind        string  `gorm:"type:text;not null;index;index:opportunities_kind_country_idx,priority:1,where:hidden=false AND status='active';index:opportunities_sitemap_idx,priority:3"`
	SourceID    *string `gorm:"type:varchar(20);index;check:opportunities_smoke_source_hidden,source_id IS DISTINCT FROM 'zz-smoke-test' OR hidden"`
	Title       string  `gorm:"type:text;not null"`
	Description *string `gorm:"type:text"`
	// HowToApply holds paywalled application instructions (sanitized HTML).
	// Omitted from the public jobs API; served only to subscribed members.
	HowToApply *string `gorm:"type:text"`
	// DescriptionRaw is the unpeeled text awaiting the how-to-apply peel. It
	// can hold paywalled instructions: never serve it publicly.
	DescriptionRaw *string    `gorm:"type:text" json:"-"`
	IssuingEntity  *string    `gorm:"type:text"`
	Country        *string    `gorm:"type:text;index;index:opportunities_kind_country_idx,priority:2"`
	Region         *string    `gorm:"type:text"`
	City           *string    `gorm:"type:text"`
	Remote         bool       `gorm:"not null;default:false"`
	ApplyURL       string     `gorm:"type:text;not null;check:opportunities_apply_url_required,btrim(apply_url) <> ''"`
	PostedAt       *time.Time `gorm:"index;index:opportunities_company_idx,priority:2,sort:desc nulls last;index:opportunities_active_closing_soon_idx,priority:2,sort:desc nulls last;index:opportunities_sitemap_idx,priority:4"`
	Deadline       *time.Time `gorm:"index;index:opportunities_active_closing_soon_idx,priority:1,where:hidden=false AND status='active';index:opportunities_sitemap_idx,priority:6"`
	Currency       *string    `gorm:"type:text"`
	AmountMin      *float64
	AmountMax      *float64
	EmploymentType *string `gorm:"type:text;index:opportunities_employment_type_idx,where:hidden=false AND status='active' AND employment_type IS NOT NULL"`
	Seniority      *string `gorm:"type:text;index:opportunities_seniority_idx,where:hidden=false AND status='active' AND seniority IS NOT NULL"`
	GeoScope       *string `gorm:"type:text;index:opportunities_geo_scope_idx,where:hidden=false AND status='active' AND geo_scope IS NOT NULL"`
	// Status is active, or expired by the age retention rule
	// (RetentionPolicy: recomputed on every sighting and by each expiry
	// sweep). Public reads serve only active rows; the detail endpoint
	// answers 410 for any other status.
	Status      string    `gorm:"type:text;not null;default:active;index"`
	FirstSeenAt time.Time `gorm:"not null;default:now();index:opportunities_peel_backlog_v2_idx,priority:2,sort:desc;index:opportunities_sitemap_idx,priority:5"`
	LastSeenAt  time.Time `gorm:"not null;default:now();index;index:opportunities_active_recent_idx,sort:desc,where:hidden=false AND status='active';index:opportunities_kind_country_idx,priority:3,sort:desc"`
	// Attributes carries the peel marker; opportunities_peel_backlog_v2_idx serves
	// howtoapply.FetchBatch, whose predicate (backlogPredicate) it repeats.
	Attributes json.RawMessage `gorm:"type:jsonb;not null;default:'{}';index:opportunities_peel_backlog_v2_idx,priority:1,expression:(COALESCE(attributes->>'how_to_apply_peel'\\,'') = 'stale') DESC,where:hidden=false AND status='active' AND COALESCE(attributes->>'how_to_apply_peel'\\,'') <> 'failed' AND (description_raw IS NOT NULL OR (COALESCE(attributes->>'how_to_apply_peel'\\,'') = '' AND (how_to_apply IS NULL OR btrim(how_to_apply)='')) OR (attributes->>'how_to_apply_peel' IN ('ok'\\,'none') AND COALESCE(attributes->>'how_to_apply_peel_src'\\,'') <> '' AND attributes->>'how_to_apply_peel_src' NOT LIKE 'v2:%'))"`
	// Embedding is the pgvector column the worker writes and matching reads
	// with raw SQL; gorm only creates it (no read or write permission).
	Embedding *string `gorm:"type:vector(1024);->:false;<-:false;index:opportunities_embedding_hnsw,type:hnsw,expression:embedding vector_cosine_ops,where:embedding IS NOT NULL AND hidden=false AND status='active'"`
	// EmbeddedContentHash is the FreshnessKey of the input the stored embedding
	// was last written for (SetEmbedding). Re-observations skip the embed and
	// fan-out only while it matches the observation's key; NULL until the
	// first embed written after this column existed.
	EmbeddedContentHash *string `gorm:"type:text"`
	// EmbeddingVersion is the extraction.DocumentEmbedVersion the stored
	// vector was built with (0: none or before versioning); the worker's
	// re-embed loop brings older rows up to date.
	EmbeddingVersion int `gorm:"not null;default:0;index:opportunities_embedding_version_idx,where:hidden=false AND status='active'"`
	// EmbeddingAttempts counts failed re-embeds of this row; the loop skips a
	// row after reembedMaxAttempts so one bad listing never stalls the rest.
	EmbeddingAttempts int `gorm:"not null;default:0"`
	// EmbeddingLeaseUntil: a worker replica re-embedding this row holds it
	// until then (ClaimStaleEmbeddings), so replicas never embed the same row.
	EmbeddingLeaseUntil *time.Time
	// SearchTSV is the generated full-text column the jobs API searches
	// (search_tsv @@ plainto_tsquery), served by a GIN index; gorm only
	// creates it.
	SearchTSV *string `gorm:"column:search_tsv;index:opportunities_search_tsv_gin,type:gin;type:tsvector GENERATED ALWAYS AS (to_tsvector('english', coalesce(title, '') || ' ' || coalesce(description, '') || ' ' || coalesce(issuing_entity, '') || ' ' || coalesce(city, '') || ' ' || coalesce(region, '') || ' ' || coalesce(country, '') || ' ' || coalesce(employment_type, '') || ' ' || coalesce(seniority, '') || ' ' || coalesce(slug, ''))) STORED;->:false;<-:false"`
	// CompanyKey is the employer name folded for grouping (domain.EmployerKey:
	// case, punctuation, a leading "the" and trailing legal forms like Ltd or
	// GmbH dropped). opportunities_company_idx serves the related endpoint's
	// "more from this employer" list: live rows of one key, newest first. gorm
	// only creates it.
	CompanyKey   *string `gorm:"column:company_key;type:text GENERATED ALWAYS AS (NULLIF(regexp_replace(regexp_replace(btrim(regexp_replace(replace(regexp_replace(replace(replace(replace(replace(replace(replace(translate(coalesce(issuing_entity, ''), 'ABCDEFGHIJKLMNOPQRSTUVWXYZ', 'abcdefghijklmnopqrstuvwxyz'), '&amp', '&'), '&quot', ' '), '&nbsp', ' '), '&apos', ' '), '&lt', ' '), '&gt', ' '), '&#[0-9]+', ' ', 'g'), '&', ' and '), '[^a-z0-9\\u00c0-\\u1fff\\u2070-\\u2fff\\u3040-\\U0010ffff]+', ' ', 'g')), '^the (?=.)', ''), '(?<=.)( (ltd|limited|plc|inc|incorporated|llc|gmbh|ag|pty|corp|corporation|co|sa|sas|bv|nv|llp|kg|se))+$', ''), '')) STORED;->:false;<-:false;index:opportunities_company_idx,priority:1,where:company_key IS NOT NULL AND hidden=false AND status='active'"`
	QualityScore *float64
	Hidden       bool                      `gorm:"not null;default:false;index"`
	HiddenReason *string                   `gorm:"type:text"`
	CreatedAt    time.Time                 `gorm:"not null;default:now()"`
	UpdatedAt    time.Time                 `gorm:"not null;default:now()"`
	Sources      []OpportunitySourceRecord `gorm:"foreignKey:CanonicalID;references:CanonicalID;constraint:OnDelete:CASCADE" json:"-"`
	// HeldAt is when the listing became held for review (hidden with a
	// "held:" reason), NULL when it is not held. The database keeps it
	// (EnsureHeldAt): set when a row turns held, kept while it stays held,
	// cleared when it is released. gorm reads it, never writes it.
	HeldAt *time.Time `gorm:"<-:false"`
}

func (OpportunityRecord) TableName() string { return "opportunities" }

// OpportunityIdentityRecord maps a board posting's hard key to its
// canonical. One canonical has several hard keys when boards list the same
// opportunity (see OpportunityDedupeKeyRecord).
type OpportunityIdentityRecord struct {
	HardKey     string    `gorm:"primaryKey;type:text"`
	CanonicalID string    `gorm:"type:varchar(20);not null;index:opportunity_identities_canonical_idx"`
	CreatedAt   time.Time `gorm:"not null;default:now()"`
}

func (OpportunityIdentityRecord) TableName() string { return "opportunity_identities" }

// OpportunityDedupeKeyRecord maps a cross-source identity
// (domain.BuildDedupeKey: kind, employer, title, place, country) to the
// canonical that owns it, so a listing first seen on another board joins
// that canonical instead of becoming a duplicate. opportunity_identities
// stays the within-source identity (one hard key per board posting).
type OpportunityDedupeKeyRecord struct {
	DedupeKey   string `gorm:"primaryKey;type:varchar(64)"`
	CanonicalID string `gorm:"type:varchar(20);not null;index"`
	// HardKey is the board posting whose sighting registered the key, so a
	// posting whose title or place changed can retire the key it left behind.
	// Null on rows written before the column existed; they register it when
	// their canonical is next sighted.
	HardKey   *string   `gorm:"type:text;index"`
	CreatedAt time.Time `gorm:"not null;default:now()"`
	UpdatedAt time.Time `gorm:"not null;default:now()"`
}

func (OpportunityDedupeKeyRecord) TableName() string { return "opportunity_dedupe_keys" }

// OpportunityListingKeyRecord is a canonical's loose identity
// (domain.ListingKey: kind, title without the employer mention, country and
// the employer's first word), computed from the stored row on every
// sighting. Unlike a dedupe key it is not unique: listings of one employer
// in two towns share it, and a new posting is compared in full
// (domain.SameListing) with each live canonical holding it.
type OpportunityListingKeyRecord struct {
	CanonicalID string    `gorm:"primaryKey;type:varchar(20)"`
	ListingKey  string    `gorm:"type:varchar(64);not null;index:opportunity_listing_keys_key_idx"`
	UpdatedAt   time.Time `gorm:"not null;default:now()"`
}

func (OpportunityListingKeyRecord) TableName() string { return "opportunity_listing_keys" }

type OpportunitySourceRecord struct {
	CanonicalID string `gorm:"primaryKey;type:varchar(20);not null;index"`
	SourceID    string `gorm:"primaryKey;type:varchar(20);not null;index;index:opportunity_sources_source_idx,priority:1"`
	ExternalID  string `gorm:"primaryKey;type:text;not null;default:''"`
	ApplyURL    string `gorm:"type:text;not null;check:opportunity_sources_apply_url_required,btrim(apply_url) <> ''"`
	// SourceURL is the board page the listing was last read from. Null on
	// rows written before the column existed; set on their next sighting.
	// Its (source_id, source_url) index is deliberately not declared here:
	// AutoMigrate would build it with a plain CREATE INDEX, blocking writes
	// on a large table. The product setup step builds it CONCURRENTLY
	// (apps/matching/service/migrate: OpportunitySourcesSourceURLIndex).
	SourceURL      *string   `gorm:"type:text"`
	ContentHash    *string   `gorm:"type:varchar(64)"`
	FirstSeenAt    time.Time `gorm:"not null;default:now()"`
	LastSeenAt     time.Time `gorm:"not null;default:now();index;index:opportunity_sources_source_idx,priority:2,sort:desc"`
	LastCrawlRunID *string   `gorm:"type:varchar(20)"`
	InactiveAfter  *time.Time
	Active         bool `gorm:"not null;default:true;index"`
}

func (OpportunitySourceRecord) TableName() string { return "opportunity_sources" }

// IngestEventRecord is an append-only Postgres ledger table; the crawl
// capability SQL adds the append-only triggers after AutoMigrate creates it.
type IngestEventRecord struct {
	EventID    string          `gorm:"primaryKey;type:varchar(20)"`
	OccurredAt time.Time       `gorm:"primaryKey;not null;default:now();index:job_ingest_events_ingest_time_idx,priority:2,sort:desc"`
	IngestID   string          `gorm:"type:varchar(20);not null;index;index:job_ingest_events_ingest_time_idx,priority:1"`
	VariantID  string          `gorm:"type:varchar(20);not null"`
	SourceID   string          `gorm:"type:varchar(20);not null;index"`
	EventType  string          `gorm:"type:varchar(32);not null;index"`
	Attempt    int             `gorm:"not null;default:0"`
	Details    json.RawMessage `gorm:"type:jsonb;not null;default:'{}'"`
}

func (IngestEventRecord) TableName() string { return "job_ingest_events" }

// CatalogCommandRecord is a crawl-plane request for a change to the product
// catalog. The crawler cannot reach the product database, so it records the
// intent here and the dual-DB worker applies it (see catalog.go).
type CatalogCommandRecord struct {
	ID       string `gorm:"primaryKey;type:varchar(20)"`
	Kind     string `gorm:"type:varchar(32);not null;check:catalog_commands_kind_valid,kind IN ('deactivate_source','reconcile_source')"`
	SourceID string `gorm:"type:varchar(20);not null;index"`
	Reason   string `gorm:"type:text;not null;default:''"`
	// CutoffAt (reconcile_source): the completed full crawl's start. Listings
	// of the source last seen before it were not observed by that crawl.
	CutoffAt *time.Time `gorm:"type:timestamptz"`
	// RunID and JobsEmitted (reconcile_source): the crawl run whose pass
	// completed, and how many listings it emitted.
	RunID       string `gorm:"type:varchar(20);not null;default:''"`
	JobsEmitted int    `gorm:"not null;default:0"`
	// Force bypasses the reconcile blast-radius breaker (ForceReconcile).
	Force bool `gorm:"not null;default:false"`
	// Outcome is what processing did (applied, dry_run, parked, aborted,
	// superseded); the missed-passes rule counts completed passes by it.
	Outcome        string     `gorm:"type:varchar(16);not null;default:''"`
	Followup       bool       `gorm:"not null;default:false"`
	Status         string     `gorm:"type:varchar(16);not null;default:pending;index:idx_catalog_commands_claimable,priority:1;check:catalog_commands_status_valid,status IN ('pending','processing','done','superseded','dead')"`
	Attempt        int        `gorm:"not null;default:0"`
	AvailableAt    time.Time  `gorm:"not null;default:now();index:idx_catalog_commands_claimable,priority:2"`
	LeaseExpiresAt *time.Time `gorm:"type:timestamptz"`
	ClaimedBy      *string    `gorm:"type:text"`
	LastError      *string    `gorm:"type:text"`
	CreatedAt      time.Time  `gorm:"not null;default:now()"`
	UpdatedAt      time.Time  `gorm:"not null;default:now()"`
	ProcessedAt    *time.Time `gorm:"type:timestamptz"`
}

func (CatalogCommandRecord) TableName() string { return "catalog_commands" }

// ClosedSourceParkRecord is a source the expiry sweep parked because the
// crawl opt-out list has closed it to the crawler past the grace
// period (see ExpiryPolicy.ClosedGrace). Nothing of the source is hidden
// automatically: an operator reviews it and releases it (ReleaseClosedSource)
// or lets it be. One row per source; the sweep refreshes the counts.
type ClosedSourceParkRecord struct {
	domain.BaseModel `gorm:"embedded"`
	SourceID         string    `gorm:"type:varchar(20);not null;uniqueIndex"`
	WaitingState     string    `gorm:"type:varchar(32);not null"`
	WaitingSince     time.Time `gorm:"type:timestamptz;not null"`
	// Active and WouldHide: the source's active listings, and how many a
	// release would hide (last seen before WaitingSince, carried by no
	// other source).
	Active     int64      `gorm:"not null;default:0"`
	WouldHide  int64      `gorm:"not null;default:0"`
	ParkedAt   time.Time  `gorm:"type:timestamptz;not null;default:now()"`
	ReleasedAt *time.Time `gorm:"type:timestamptz"`
	ReleasedBy string     `gorm:"type:varchar(64);not null;default:''"`
	// Released is how many listings the release hid.
	Released int64 `gorm:"not null;default:0"`
}

func (ClosedSourceParkRecord) TableName() string { return "closed_source_parks" }

// UnobservedListingRecord is a listing a crawl run saw on the board but
// could not store: the accept gate refused it, or its page answered but
// yielded nothing usable (a challenge page). The run did not observe it,
// yet it may be a listing the source already holds. When the run's pass
// reconciles, the worker treats a held lineage matching it (external_id,
// apply_url or source_url) as observed rather than taking it down, and
// refuses the reconcile when it cannot rule out that it is one
// (Store.RecordUnobserved, runReconcile). Rows are written as the run's
// pages are read, so a slice that crashes or loses its lease loses none.
type UnobservedListingRecord struct {
	domain.BaseModel `gorm:"embedded"`
	RunID            string `gorm:"type:varchar(20);not null;uniqueIndex:unobserved_listings_identity_idx,priority:1"`
	SourceID         string `gorm:"type:varchar(20);not null;index"`
	ExternalID       string `gorm:"type:text;not null;default:'';uniqueIndex:unobserved_listings_identity_idx,priority:2"`
	ApplyURL         string `gorm:"type:text;not null;default:'';uniqueIndex:unobserved_listings_identity_idx,priority:3"`
	SourceURL        string `gorm:"type:text;not null;default:'';uniqueIndex:unobserved_listings_identity_idx,priority:4"`
	// Reason: rejected (the accept gate) or unusable (the page).
	Reason string `gorm:"type:varchar(16);not null"`
	// NotDetail: the source's explicit detail-URL pattern rules the page
	// out as a job-detail page, so it cannot be a held listing.
	NotDetail bool `gorm:"not null;default:false"`
}

func (UnobservedListingRecord) TableName() string { return "unobserved_listings" }
