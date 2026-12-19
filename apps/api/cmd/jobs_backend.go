// Package main contains the PostgreSQL-backed opportunities read API.
//
// 1-month default time window: every list / count query that doesn't
// explicitly pass `since` filters on `last_seen_at >= now() - 1 month`.
// Callers that want a wider range pass `since` as either an ISO8601
// timestamp (`since=2025-01-01T00:00:00Z`) or the literal `alltime`
// to drop the filter entirely.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/pitabwire/util"
	"golang.org/x/sync/errgroup"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/attribution"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/geocode"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
	"github.com/stawi-opportunities/opportunities/pkg/roles"
)

// job is the canonical in-memory representation shared by all endpoint
// handlers. PostgreSQL populates Slug and CanonicalID.
type job struct {
	// Public string identifier (opportunities.slug).
	Slug string `json:"slug,omitempty"`
	// CanonicalID is the xid that worker.canonical assigns.
	CanonicalID string `json:"canonical_id,omitempty"`
	// Polymorphic discriminator: job, scholarship, tender, deal, funding.
	Kind        string `json:"kind,omitempty"`
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
	// HasHowToApply is true when paywalled application instructions exist.
	// The body itself is never loaded on this public read path.
	HasHowToApply     bool           `json:"has_how_to_apply,omitempty"`
	IssuingEntity     string         `json:"issuing_entity,omitempty"`
	Categories        []int64        `json:"categories,omitempty"`
	Country           string         `json:"country,omitempty"`
	Region            string         `json:"region,omitempty"`
	City              string         `json:"city,omitempty"`
	Lat               float64        `json:"lat,omitempty"`
	Lon               float64        `json:"lon,omitempty"`
	Remote            bool           `json:"remote,omitempty"`
	GeoScope          string         `json:"geo_scope,omitempty"`
	PostedAt          *time.Time     `json:"posted_at,omitempty"`
	Deadline          *time.Time     `json:"deadline,omitempty"`
	AmountMin         float64        `json:"amount_min,omitempty"`
	AmountMax         float64        `json:"amount_max,omitempty"`
	Currency          string         `json:"currency,omitempty"`
	EmploymentType    string         `json:"employment_type,omitempty"`
	Seniority         string         `json:"seniority,omitempty"`
	FieldOfStudy      string         `json:"field_of_study,omitempty"`
	DegreeLevel       string         `json:"degree_level,omitempty"`
	ProcurementDomain string         `json:"procurement_domain,omitempty"`
	FundingFocus      string         `json:"funding_focus,omitempty"`
	DiscountPercent   float64        `json:"discount_percent,omitempty"`
	ApplyURL          string         `json:"apply_url"`
	Attributes        map[string]any `json:"attributes,omitempty"`
	SourceID          uint64         `json:"source_id,omitempty"`
	// Visibility is the listing's public state: visibilityLive (served),
	// visibilityHidden (moderation, flags, reconcile: never acknowledged
	// publicly) or visibilityClosed (inactive or past its deadline).
	Visibility string `json:"-"`
	// DuplicateOf is the survivor's canonical id when this listing is
	// hidden as a duplicate merged into it (jobqueue.DuplicateOf). Only
	// GetBySlug reads it, from the hidden_reason it already selects.
	DuplicateOf string `json:"-"`
	// Category is the first attributes.categories label (the functional
	// category ingest derives for jobs).
	Category string `json:"-"`
}

// JobsBackend is the read API every public endpoint uses.
type JobsBackend interface {
	// GetBySlug returns one opportunity by its public string slug, or
	// (nil, nil) when no row matches.
	GetBySlug(ctx context.Context, slug string) (*job, error)

	// SourceCredit returns the credit the listing's sources require on its
	// page (attribution.For over its live lineage), or nil when none does.
	SourceCredit(ctx context.Context, canonicalID string) (*attribution.Listing, error)

	// Related reads one listing, its nearest neighbours by embedding and its
	// employer's other live listings in a single round trip. Source is nil
	// when no row matches.
	Related(ctx context.Context, slug string, q relatedQuery) (relatedRows, error)

	// Count returns the total active rows matching filter. Filter is
	// the filter clauses used by the HTTP handlers.
	// Nil filter → 1-month default window applied.
	Count(ctx context.Context, filter []map[string]any) (int, error)

	// Top returns up-to-limit active opportunities ordered by recency.
	// minScore is reserved for quality filtering.
	Top(ctx context.Context, minScore float64, limit int) ([]job, error)

	// Latest returns up-to-limit active opportunities by posted_at
	// desc, filtered to the 1-month default window.
	Latest(ctx context.Context, limit int) ([]job, error)

	// Facets returns term-aggregations across the active set. Keys are
	// the public facet family names (kind, country, geo_scope, …).
	Facets(ctx context.Context) (map[string]map[string]int, error)

	// FacetsFor is Facets for one kind ("" for every kind).
	FacetsFor(ctx context.Context, kind string) (map[string]map[string]int, error)

	// CategoryCounts counts live listings per category and kind
	// (category → kind → count), for one kind or every kind ("").
	CategoryCounts(ctx context.Context, kind string) (map[string]map[string]int, error)

	// SearchFiltered returns the top-N rows matching the filter, sorted
	// by sortField desc. Used by the feed endpoints.
	SearchFiltered(ctx context.Context, filter []map[string]any, limit int, sortField string) ([]job, error)

	// Search runs a full-text search with filters, paging, and
	// term-aggregations in one round trip. Returns (hits, total, aggs).
	// q is the free-text query (empty for filter-only); non-empty queries
	// use pg_search BM25.
	// SitemapPage lists live listings for sitemaps, in canonical-id keyset
	// pages (after "" starts at the beginning).
	SitemapPage(ctx context.Context, after string, limit int, withTotal bool) (sitemapPage, error)

	// FreshJobs returns a pool of recent jobs, newest first (fresh.go).
	FreshJobs(ctx context.Context, f freshPool) ([]searchResult, error)

	// SearchPage is Search one keyset page at a time.
	SearchPage(ctx context.Context, r searchRequest) (searchPage, error)

	Search(
		ctx context.Context,
		q string,
		filter []map[string]any,
		sort string,
		limit int,
		offset int,
		aggs map[string]any,
	) ([]job, int, map[string]map[string]int, error)
}

// ---------------------------------------------------------------------------
// Postgres backend
// ---------------------------------------------------------------------------

// jobsPostgres satisfies JobsBackend against the product opportunities
// table (CNPG or Neon) populated by the ingestion worker.
//
// We hold Frame's GORM pool factory (same shape pkg/variantstate uses)
// and pull a *sql.DB out of it per call. Read-only queries go through
// the ro pool when one is configured.
type jobsPostgres struct {
	pool          func(ctx context.Context, readOnly bool) *gorm.DB
	searchBackend string // searchBackendTSVector | searchBackendPlain

	// aggs caches counts and facets; nil reads them fresh every time.
	aggs *aggregateCache

	// bm25 caches whether the lakebase_text BM25 ranking is installed, so a
	// text search does not spend a catalog query finding out.
	bm25Mu      sync.Mutex
	bm25OK      bool
	bm25Checked time.Time
}

// Search backends (SEARCH_BACKEND).
const (
	// searchBackendTSVector matches q against the search_tsv GIN index and
	// ranks by lakebase_text BM25 when installed, else ts_rank. Default.
	searchBackendTSVector = "tsvector"
	// searchBackendPlain matches q with ILIKE substrings: a sequential scan
	// of the live rows. Kept only as an operator escape hatch.
	searchBackendPlain = "plain"
)

// facetParallelism bounds the facet GROUP BY queries one request runs at
// once, so a cold facet read holds at most this many pool connections.
const facetParallelism = 3

// bm25ProbeTTL is how long the lakebase_text availability answer is reused.
const bm25ProbeTTL = 5 * time.Minute

func newJobsPostgres(pool func(ctx context.Context, readOnly bool) *gorm.DB) *jobsPostgres {
	return &jobsPostgres{pool: pool, searchBackend: searchBackendTSVector}
}

func (p *jobsPostgres) withSearchBackend(backend string) *jobsPostgres {
	if p == nil {
		return p
	}
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case "plain", "none", "off":
		util.Log(context.Background()).Warn("SEARCH_BACKEND=plain: text queries scan every live row; prefer tsvector")
		p.searchBackend = searchBackendPlain
	case "pg_search", "paradedb":
		// Deprecated: map to the search_tsv path. Never use @@@.
		util.Log(context.Background()).Warn("SEARCH_BACKEND=pg_search is retired; using tsvector")
		p.searchBackend = searchBackendTSVector
	default:
		// "", "tsvector", "lakebase_text" (its old name) and anything else.
		p.searchBackend = searchBackendTSVector
	}
	return p
}

// withAggregateCache caches counts and facets for ttl (0 disables).
func (p *jobsPostgres) withAggregateCache(c *aggregateCache) *jobsPostgres {
	if p != nil {
		p.aggs = c
	}
	return p
}

// sqlDB returns the underlying *sql.DB for the read-only or read-write
// connection. Surfaced as a single helper so the per-method query
// sites stay terse.
//
// Frame's DatastoreManager returns nil from the readOnly factory when
// the cluster doesn't have a separate REPLICA_DATABASE_URL wired —
// which is our case, the api speaks only to pooler-rw. Fall back to
// the RW pool transparently so callers don't have to branch.
func (p *jobsPostgres) sqlDB(ctx context.Context, readOnly bool) (*sql.DB, error) {
	if p == nil || p.pool == nil {
		return nil, errors.New("jobsPostgres: pool not wired")
	}
	gdb := p.pool(ctx, readOnly)
	if gdb == nil && readOnly {
		gdb = p.pool(ctx, false) // RW fallback
	}
	if gdb == nil {
		return nil, errors.New("jobsPostgres: gorm pool returned nil")
	}
	return gdb.DB()
}

// defaultSince returns the start of the 1-month window applied to
// every API-serving query that doesn't override `since`.
func defaultSince() time.Time {
	return time.Now().UTC().AddDate(0, -1, 0)
}

// activePred returns the universal predicate that keeps live rows. The
// visibility column of selectColumns is 'live' for exactly these rows.
func activePred() string {
	return `hidden = false
	  AND status = 'active'
	  AND ` + domain.DeadlineOpenSQL("deadline")
}

// scanJob reads a row from the standard column-select used by every
// jobsPostgres method.
// extra receives any columns selected after selectColumns (sort keys).
func scanJob(rows *sql.Rows, extra ...any) (job, error) {
	var (
		j           job
		desc        sql.NullString
		issuer      sql.NullString
		country     sql.NullString
		region      sql.NullString
		city        sql.NullString
		remote      sql.NullBool
		apply       sql.NullString
		postedAt    sql.NullTime
		deadline    sql.NullTime
		currency    sql.NullString
		amountMin   sql.NullFloat64
		amountMax   sql.NullFloat64
		quality     sql.NullFloat64
		attrsRaw    sql.RawBytes
		categoryRaw sql.RawBytes
	)
	var hasHowToApply bool
	dest := []any{
		&j.CanonicalID, &j.Slug, &j.Kind,
		&j.Title, &desc, &hasHowToApply, &issuer,
		&country, &region, &city,
		&remote, &apply,
		&postedAt, &deadline,
		&currency, &amountMin, &amountMax,
		&quality, &attrsRaw, &categoryRaw, &j.Visibility,
	}
	if err := rows.Scan(append(dest, extra...)...); err != nil {
		return j, err
	}
	j.Description = desc.String
	j.HasHowToApply = hasHowToApply
	j.IssuingEntity = issuer.String
	j.Country = country.String
	j.City = city.String
	// Display form: a subdivision name, never a bucket or a bare code.
	j.Region = geocode.RegionName(j.Country, j.City, region.String)
	j.Remote = remote.Bool
	j.Currency = currency.String
	j.AmountMin = amountMin.Float64
	j.AmountMax = amountMax.Float64
	j.ApplyURL = apply.String
	if postedAt.Valid {
		t := postedAt.Time.UTC()
		j.PostedAt = &t
	}
	if deadline.Valid {
		t := deadline.Time.UTC()
		j.Deadline = &t
	}
	// Pull the sparse facet keys exposed by the search response from
	// opportunities.attributes.
	if len(attrsRaw) > 0 {
		var attrs map[string]any
		if err := json.Unmarshal(attrsRaw, &attrs); err == nil {
			delete(attrs, "how_to_apply")
			j.Attributes = attrs
			if v, ok := attrs["employment_type"].(string); ok {
				// The facet's key, so a card's type is the one it filters by.
				j.EmploymentType, _ = canonicalEmploymentType(v)
			}
			if v, ok := attrs["seniority"].(string); ok {
				j.Seniority = v
			}
			if v, ok := attrs["field_of_study"].(string); ok {
				j.FieldOfStudy = v
			}
			if v, ok := attrs["degree_level"].(string); ok {
				j.DegreeLevel = v
			}
			if v, ok := attrs["procurement_domain"].(string); ok {
				j.ProcurementDomain = v
			}
			if v, ok := attrs["funding_focus"].(string); ok {
				j.FundingFocus = v
			}
			j.Category = firstCategory(attrs)
		}
	}
	_ = categoryRaw
	_ = quality
	return j, nil
}

// Public visibility states of a listing (job.Visibility).
const (
	visibilityLive   = "live"
	visibilityHidden = "hidden"
	visibilityClosed = "closed"
)

// selectColumns: a listing with no posted date reads its first-seen date
// (as the sitemap does), so every live listing has the datePosted its
// JobPosting needs. The output is not named posted_at: ORDER BY posted_at
// must keep meaning the column (keyset paging and its indexes).
var selectColumns = `canonical_id, slug, kind,
	title, description,
	(how_to_apply IS NOT NULL AND btrim(how_to_apply) <> '') AS has_how_to_apply,
	issuing_entity,
	country, region, city,
	remote, apply_url,
	COALESCE(posted_at, first_seen_at) AS posted_or_first_seen_at, deadline,
	currency, amount_min, amount_max,
	quality_score, attributes, NULL::text AS categories_placeholder,
	CASE WHEN hidden THEN 'hidden'
	     WHEN status <> 'active' OR NOT ` + domain.DeadlineOpenSQL("deadline") + ` THEN 'closed'
	     ELSE 'live' END AS visibility`

// SourceCredit returns the credit a listing's page owes its source
// (pkg/attribution): the first live lineage row, most recently seen first,
// whose board URL (source_url, then apply_url) is on a credited source's
// host. The lineage is the source's own record of the listing, so the
// credit holds whatever apply_url the listing displays.
func (p *jobsPostgres) SourceCredit(ctx context.Context, canonicalID string) (*attribution.Listing, error) {
	if canonicalID == "" {
		return nil, nil
	}
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("postgres: pool: %w", err)
	}
	rows, err := db.QueryContext(ctx, `SELECT coalesce(source_url, ''), apply_url FROM opportunity_sources
		WHERE canonical_id = $1 AND active ORDER BY last_seen_at DESC, source_id, external_id`, canonicalID)
	if err != nil {
		return nil, fmt.Errorf("postgres: source credit: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var sourceURL, applyURL string
		if err := rows.Scan(&sourceURL, &applyURL); err != nil {
			return nil, fmt.Errorf("postgres: source credit: %w", err)
		}
		for _, u := range []string{sourceURL, applyURL} {
			if c, ok := attribution.For(u); ok {
				return &c, nil
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("postgres: source credit: %w", err)
	}
	return nil, nil
}

// GetBySlug fetches one row by opportunities.slug. Postgres-side this
// is a unique-index hit, so latency is ~0.5ms. Also accepts canonical_id
// so dashboard feed cards that only hold opportunity_id still resolve.
func (p *jobsPostgres) GetBySlug(ctx context.Context, slug string) (*job, error) {
	if slug == "" {
		return nil, nil
	}
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return nil, fmt.Errorf("postgres: pool: %w", err)
	}
	// Prefer slug (public URLs); fall back to canonical_id for feed IDs.
	// A hidden row's reason rides along, so a merged duplicate names its
	// survivor without a second read.
	q := `SELECT ` + selectColumns + `, CASE WHEN hidden THEN hidden_reason END
		FROM opportunities WHERE slug = $1 OR canonical_id = $1 LIMIT 1`
	rows, err := db.QueryContext(ctx, q, slug)
	if err != nil {
		return nil, fmt.Errorf("postgres: get by slug: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, nil
	}
	var hiddenReason sql.NullString
	j, err := scanJob(rows, &hiddenReason)
	if err != nil {
		return nil, fmt.Errorf("postgres: scan: %w", err)
	}
	if survivor, ok := jobqueue.DuplicateOf(hiddenReason.String); ok {
		j.DuplicateOf = survivor
	}
	return &j, nil
}

// Count returns the count of active rows matching the caller-supplied
// filter. The 1-month default window is applied automatically; pass a
// {"since": "alltime"} clause in filter to opt out.
func (p *jobsPostgres) Count(ctx context.Context, filter []map[string]any) (int, error) {
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return 0, err
	}
	where, args := postgresWhere(filter)
	q := `SELECT count(*) FROM opportunities WHERE ` + activePred() + where
	return p.cachedCount(ctx, "count", nil, filter, func(ctx context.Context) (int, error) {
		var n int
		if err := db.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
			return 0, fmt.Errorf("postgres: count: %w", err)
		}
		return n, nil
	})
}

// cachedCount runs load through the aggregate cache when one is wired. mode
// separates queries whose SQL differs for the same text and filter.
func (p *jobsPostgres) cachedCount(ctx context.Context, mode string, terms []string, filter []map[string]any,
	load func(context.Context) (int, error)) (int, error) {
	if p.aggs == nil {
		return load(ctx)
	}
	key := countCacheKey(p.searchBackend+"/"+mode, strings.Join(terms, "\x1d"), filter)
	return cachedAggregate(ctx, p.aggs, p.aggs.counts, key, load)
}

// CountCompanies returns the number of distinct employers with a live
// listing: issuing_entity compared case- and space-insensitively. The
// companies table is never populated, so counting it reported 0.
func (p *jobsPostgres) CountCompanies(ctx context.Context) (int, error) {
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return 0, err
	}
	var n int
	q := `SELECT count(DISTINCT lower(btrim(issuing_entity))) FROM opportunities
	      WHERE ` + activePred() + ` AND btrim(coalesce(issuing_entity, '')) <> ''`
	if err := db.QueryRowContext(ctx, q).Scan(&n); err != nil {
		return 0, fmt.Errorf("postgres: count companies: %w", err)
	}
	return n, nil
}

// Top returns up-to-limit recent rows. minScore is ignored (kept for
// JobsBackend signature parity).
func (p *jobsPostgres) Top(ctx context.Context, _ float64, limit int) ([]job, error) {
	// Prefer posted_at so "top" surfaces the freshest listings for users.
	return p.list(ctx, nil, limit, "posted_at")
}

// Latest returns up-to-limit rows by posted_at desc within the 1-month
// default window.
func (p *jobsPostgres) Latest(ctx context.Context, limit int) ([]job, error) {
	return p.list(ctx, nil, limit, "posted_at")
}

// SearchFiltered is the feed endpoint's path — filter clauses + sort.
func (p *jobsPostgres) SearchFiltered(ctx context.Context, filter []map[string]any, limit int, sortField string) ([]job, error) {
	return p.list(ctx, filter, limit, sortField)
}

func (p *jobsPostgres) list(ctx context.Context, filter []map[string]any, limit int, sortField string) ([]job, error) {
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return nil, err
	}
	orderBy := orderByClause(sortField)
	where, args := postgresWhere(filter)
	// Default: newest posted first; last_seen_at breaks ties when posted_at is null.
	// closing_soon: soonest deadline first (expiry-primary browse).
	q := `SELECT ` + selectColumns + `
	      FROM opportunities
	      WHERE ` + activePred() + where + `
	      ORDER BY ` + orderBy + `
	      LIMIT $` + intToStr(len(args)+1)
	args = append(args, limit)
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]job, 0, limit)
	for rows.Next() {
		j, scanErr := scanJob(rows)
		if scanErr != nil {
			util.Log(ctx).WithError(scanErr).Warn("postgres: scan row failed")
			continue
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

// facetFamilies are the term aggregations every facet response carries:
// the shared columns, then the descriptive attributes of the non-job kinds
// (definitions/opportunity-kinds search_facets).
//
// A kind's attribute families are only computed when that kind is
// searched: they have no index, so every one is a scan of the live rows.
var facetFamilies = []struct{ name, expr, kind string }{
	{"kind", "kind", ""},
	{"country", "country", ""},
	{"geo_scope", "geo_scope", ""},
	{"employment_type", "employment_type", ""},
	{"seniority", "seniority", ""},
	{"field_of_study", "attributes->>'field_of_study'", "scholarship"},
	{"degree_level", "attributes->>'degree_level'", "scholarship"},
	{"procurement_domain", "attributes->>'procurement_domain'", "tender"},
	{"focus_area", "attributes->>'focus_area'", "funding"},
}

// Facets returns terms aggregations across every kind as
// map[name]map[bucket]count.
func (p *jobsPostgres) Facets(ctx context.Context) (map[string]map[string]int, error) {
	return p.FacetsFor(ctx, "")
}

// FacetsFor returns the term aggregations of one kind's live listings (all
// kinds when kind is empty), one GROUP BY per family, plus the category
// facet from attributes.categories. The GROUP BYs run concurrently, at most
// facetParallelism at a time, and the result is cached per kind when an
// aggregate cache is wired. These are the facets of an unfiltered list;
// matchFacets counts a filtered or searched one.
func (p *jobsPostgres) FacetsFor(ctx context.Context, kind string) (map[string]map[string]int, error) {
	load := func(ctx context.Context) (map[string]map[string]int, error) {
		args := []any{defaultSince()}
		where := ` AND last_seen_at >= $1`
		if kind != "" {
			args = append(args, kind)
			where += ` AND kind = $2`
		}
		return p.loadFacets(ctx, kind, func(string) (string, []any) { return where, args })
	}
	if p.aggs == nil {
		return load(ctx)
	}
	return cachedAggregate(ctx, p.aggs, p.aggs.facets, kind, load)
}

// facetScope returns the WHERE fragment (appended to activePred()) and its
// arguments that one facet family counts over.
type facetScope func(family string) (string, []any)

func (p *jobsPostgres) loadFacets(ctx context.Context, kind string, scope facetScope) (map[string]map[string]int, error) {
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return nil, err
	}
	scan := func(ctx context.Context, name, q string, args []any) (map[string]int, error) {
		rows, err := db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, fmt.Errorf("postgres: facet %s: %w", name, err)
		}
		defer func() { _ = rows.Close() }()
		buckets := map[string]int{}
		for rows.Next() {
			var k sql.NullString
			var n int
			if err := rows.Scan(&k, &n); err != nil {
				return nil, fmt.Errorf("postgres: facet %s scan: %w", name, err)
			}
			if k.Valid && k.String != "" {
				buckets[k.String] = n
			}
		}
		return buckets, rows.Err()
	}

	type facetQuery struct {
		name, sql string
		args      []any
	}
	queries := make([]facetQuery, 0, len(facetFamilies))
	out := map[string]map[string]int{}
	for _, f := range facetFamilies {
		if f.kind != "" && f.kind != kind {
			out[f.name] = map[string]int{}
			continue
		}
		where, args := scope(f.name)
		queries = append(queries, facetQuery{f.name, `SELECT ` + f.expr + ` AS bucket, count(*)
		      FROM opportunities
		      WHERE ` + activePred() + where + `
		        AND ` + f.expr + ` IS NOT NULL
		        AND ` + f.expr + ` <> ''
		      GROUP BY bucket
		      ORDER BY count(*) DESC
		      LIMIT 200`, args})
	}
	results := make([]map[string]int, len(queries))
	var cats map[string]int
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(facetParallelism)
	for i, fq := range queries {
		g.Go(func() error {
			buckets, err := scan(gctx, fq.name, fq.sql, fq.args)
			results[i] = buckets
			return err
		})
	}
	catWhere, catArgs := scope("categories")
	g.Go(func() error {
		var err error
		cats, err = scan(gctx, "categories", `SELECT lower(c) AS bucket, count(*)
		      FROM opportunities,
		           jsonb_array_elements_text(COALESCE(opportunities.attributes->'categories', '[]'::jsonb)) c
		      WHERE `+activePred()+catWhere+`
		        AND btrim(c) <> ''
		      GROUP BY bucket
		      ORDER BY count(*) DESC
		      LIMIT 200`, catArgs)
		if err != nil {
			// Non-fatal: rows whose categories are not a string array still
			// serve the other facets.
			util.Log(ctx).WithError(err).Warn("postgres: category facet failed")
			cats = map[string]int{}
		}
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, err
	}
	for i, fq := range queries {
		out[fq.name] = results[i]
	}
	out["employment_type"] = foldEmploymentTypeBuckets(out["employment_type"])
	out["categories"] = cats
	return out, nil
}

// CategoryCounts counts live listings per category and kind
// (category → kind → count), for one kind or all when kind is empty. It
// has no last_seen_at window, so the counts match the category pages.
func (p *jobsPostgres) CategoryCounts(ctx context.Context, kind string) (map[string]map[string]int, error) {
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return nil, err
	}
	q := `SELECT lower(btrim(c)) AS category, o.kind, count(*)
	      FROM opportunities o,
	           jsonb_array_elements_text(CASE WHEN jsonb_typeof(o.attributes->'categories') = 'array'
	                                          THEN o.attributes->'categories' ELSE '[]'::jsonb END) c
	      WHERE ` + activePred() + ` AND btrim(c) <> ''`
	args := []any{}
	if kind != "" {
		q += ` AND o.kind = $1`
		args = append(args, kind)
	}
	q += ` GROUP BY 1, 2`
	rows, err := db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("postgres: category counts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]map[string]int{}
	for rows.Next() {
		var category, k string
		var n int
		if err := rows.Scan(&category, &k, &n); err != nil {
			return nil, err
		}
		if out[category] == nil {
			out[category] = map[string]int{}
		}
		out[category][k] = n
	}
	return out, rows.Err()
}

// filterKind returns the kind an equals clause of filter pins, or "".
func filterKind(filter []map[string]any) string {
	for _, clause := range filter {
		if eq, ok := clause["equals"].(map[string]any); ok {
			if v, ok := eq["kind"].(string); ok {
				return v
			}
		}
	}
	return ""
}

// searchRequest is one page of a listing query.
type searchRequest struct {
	Q string
	// TitleQ is the text the relevance order's graded title key compares
	// with the title: the "what" of a listing query without its location,
	// so a pasted title keeps its exact-title rank when l= is set. Empty
	// grades titles by their word match only.
	TitleQ string
	// AnyTerms, when set and Q is empty, matches listings carrying any one of
	// the terms (OR), where Q requires them all. Related listings use it.
	AnyTerms []string
	Filter   []map[string]any
	Sort     string
	Limit    int
	// After is the opaque cursor of the previous page (keyset paging).
	After string
	// Offset is legacy offset paging, for callers that jump to page N;
	// ignored when After is set. Offsets over tied orders can repeat or
	// skip rows under concurrent writes; cursors cannot.
	Offset int
	// Count asks for the total number of matches (one more query).
	Count bool
	// Facets asks for the term aggregations (several more queries).
	Facets bool
	// LocalFirst, when set and Q is empty, orders the listing by the
	// visitor's geography before recency (local_first.go). A cursor cut
	// from a local-first order resumes that order, whatever LocalFirst says.
	LocalFirst *localFirst
	// Varied, when set and Q is empty, deals recent listings in rounds of
	// one per country and employer (varied.go). A cursor cut from that order
	// keeps its window.
	Varied *variedOrder
}

// searchPage is one page of results. Next is the cursor of the page after
// it, "" on the last page. Total is -1 when not counted.
type searchPage struct {
	Hits   []job
	Total  int
	Next   string
	Facets map[string]map[string]int
}

// searchPlan is the SQL of one SearchPage call: the page query and the
// count over the same matches.
type searchPlan struct {
	query      string
	args       []any
	countWhere string // appended to activePred() for the count
	countArgs  []any
	keys       []sortKey
	sig        string
	order      string // the cursor's order context (cursorWire.Order)
	limit      int
	terms      []string
	anyMode    bool
}

// countSQL is the count over the plan's matches.
func (pl searchPlan) countSQL() string {
	return `SELECT count(*) FROM opportunities WHERE ` + activePred() + pl.countWhere
}

// planSearch builds the SQL of r.
func (p *jobsPostgres) planSearch(ctx context.Context, db *sql.DB, r searchRequest) (searchPlan, error) {
	q := normalizeSearchQuery(r.Q)
	titleQ := normalizeSearchQuery(r.TitleQ)
	terms := []string{}
	anyMode := false
	if q == "" && len(r.AnyTerms) > 0 {
		// websearch_to_tsquery reads a bare "or" between words as OR.
		q, terms = anyTermsQuery(r.AnyTerms)
		anyMode = len(terms) > 0
	} else if q != "" {
		// The occupation's other names (roles.QueryVariants) match too:
		// "mpishi" finds a Cook, "askari" a Security Guard.
		terms = append([]string{q}, roles.QueryVariants(q, maxQueryVariants)...)
	}
	limit := r.Limit
	if limit <= 0 {
		limit = 20
	}
	where, args := postgresWhere(r.Filter)
	args = append(args, searchSince(r.Filter))
	// The 1-month window (unless the filter asks for alltime) applies to
	// the text match and the listing alike.
	where += ` AND last_seen_at >= $` + intToStr(len(args))

	textSearch := q != "" && p.searchBackend != searchBackendPlain
	var keys []sortKey
	order, join := "", ""
	// The count shares the match but not the ranking, so its arguments are
	// taken before the ranking-only ones.
	countWhere, countArgs, counted := "", []any(nil), false
	snapshotCount := func() {
		countWhere, countArgs, counted = where, append([]any{}, args...), true
	}
	// A cursor cut before its listing had the order it has now resumes plain
	// recency, so a tab open across a release keeps paging.
	resumed, plain := "", false
	if q == "" && (r.LocalFirst != nil || r.Varied != nil) {
		resumed, plain = plainCursor(r.After)
	}
	switch {
	case plain:
		keys, r.After = browseKeys("recent"), resumed
	case q == "" && r.LocalFirst != nil:
		lf := *r.LocalFirst
		if c, ok := cursorLocalFirst(r.After); ok {
			lf = c
		}
		keys, order = lf.keys(), lf.String()
	case q == "" && r.Varied != nil:
		v := *r.Varied
		if c, ok := cursorVariedOrder(r.After); ok {
			v = c
		}
		keys, order, join = v.keys(), v.String(), v.join(where)
	case q == "":
		keys = browseKeys(r.Sort)
	case !textSearch:
		// Q is one substring; AnyTerms matches a listing holding any term.
		matches := make([]string, 0, len(terms))
		for _, t := range terms {
			args = append(args, "%"+escapeLike(t)+"%")
			like := `$` + intToStr(len(args))
			matches = append(matches, `title ILIKE `+like+` ESCAPE '\' OR description ILIKE `+like+
				` ESCAPE '\' OR issuing_entity ILIKE `+like+` ESCAPE '\'`)
		}
		where += ` AND ((` + strings.Join(matches, `) OR (`) + `))`
		keys = browseKeys(r.Sort)
	default:
		tsText, acronyms := q, []stopwordAcronym(nil)
		if !anyMode {
			tsText, acronyms = splitStopwordAcronyms(q)
		}
		hasLexemes := true
		if len(acronyms) > 0 {
			var err error
			if hasLexemes, err = p.hasLexemes(ctx, db, tsText); err != nil {
				return searchPlan{}, err
			}
		}
		// The acronyms the english dictionary drops as stop words match
		// as whole words of the title instead.
		acronymPreds := make([]string, 0, len(acronyms))
		for _, a := range acronyms {
			args = append(args, a.pattern())
			acronymPreds = append(acronymPreds, `title `+a.operator()+` $`+intToStr(len(args)))
		}
		var titleMatch, score string
		scoreDesc := true
		if hasLexemes {
			args = append(args, tsText)
			qIdx := len(args)
			// User text goes through plainto_tsquery (no operators; see
			// normalizeSearchQuery). The AnyTerms text is built from bare
			// words joined by " or ", so only that path needs websearch
			// syntax.
			tsqFn := "plainto_tsquery"
			if anyMode {
				tsqFn = "websearch_to_tsquery"
			}
			tsq := tsqFn + `('english', $` + intToStr(qIdx) + `)`
			if !anyMode {
				// Each other name of an occupation the query names is an
				// alternative match (tsquery OR). The name is matched as a
				// phrase, so "house help" needs the two words next to each
				// other, not "house" anywhere and "help" anywhere else. A
				// hyphenated word still splits into its parts ("In-house
				// Help Desk" lexes to in-hous, hous, help, …), so a name's
				// Unless words ("in-house") rule such listings out. The rest
				// of the query (a town, say) still matches as plain words.
				if alts := roles.Alternatives(tsText, maxQueryVariants); len(alts) > 0 {
					for _, a := range alts {
						args = append(args, a.Name)
						alt := `phraseto_tsquery('english', $` + intToStr(len(args)) + `)`
						if a.Rest != "" {
							args = append(args, a.Rest)
							alt = `(` + alt + ` && plainto_tsquery('english', $` + intToStr(len(args)) + `))`
						}
						for _, u := range a.Unless {
							args = append(args, u)
							alt = `(` + alt + ` && !!plainto_tsquery('english', $` + intToStr(len(args)) + `))`
						}
						tsq += ` || ` + alt
					}
					tsq = `(` + tsq + `)`
				}
			}
			where += ` AND search_tsv @@ ` + tsq
			titleMatch = titleMatchExpr(tsq)
			score = `ts_rank(search_tsv, ` + tsq + `)`
			if p.lakebaseBM25Available(ctx, db) {
				// BM25 distances are negative: ascending is most relevant.
				score = `search_tsv <@> to_bm25query(to_tsvector('english', $` + intToStr(qIdx) + `), 'opportunities_search_bm25')`
				scoreDesc = false
			}
		} else {
			// Only acronyms ("IT"): every hit matches them in its title,
			// so there is nothing further to score.
			score = `0`
		}
		if len(acronymPreds) > 0 {
			acr := strings.Join(acronymPreds, ` AND `)
			where += ` AND ` + acr
			if titleMatch == "" {
				titleMatch = `(` + acr + `)`
			} else {
				titleMatch = `(` + titleMatch + ` AND ` + acr + `)`
			}
		}
		snapshotCount()
		keys = queryKeys(r.Sort, titleMatch, score, scoreDesc)
		if !anyMode && titleQ != "" {
			// Bound only when the order uses the title key: PostgreSQL
			// rejects a parameter no expression references.
			rank := titleRankExpr(len(args)+1, len(args)+2, titleMatch)
			if ranked := queryKeys(r.Sort, rank, score, scoreDesc); usesExpr(ranked, rank) {
				args = append(args, titleQ, "%"+escapeLike(titleQ)+"%")
				keys = ranked
			}
		}
	}
	if !counted {
		snapshotCount()
	}

	sig := orderSignature(keys, q, titleQ)
	page := `LIMIT $` + intToStr(len(args)+1)
	if r.After != "" {
		vals, err := decodeCursor(r.After, sig, keys)
		if err != nil {
			return searchPlan{}, err
		}
		where += ` AND ` + afterSQL(keys, len(args)+1)
		args = append(args, vals...)
		page = `LIMIT $` + intToStr(len(args)+1)
		args = append(args, limit+1)
	} else {
		args = append(args, limit+1)
		if r.Offset > 0 {
			args = append(args, r.Offset)
			page += ` OFFSET $` + intToStr(len(args))
		}
	}
	query := `SELECT ` + selectColumns + `, ` + selectKeysSQL(keys) + `
	          FROM opportunities` + join + `
	          WHERE ` + activePred() + where + `
	          ORDER BY ` + orderBySQL(keys) + `
	          ` + page

	return searchPlan{
		query: query, args: args, countWhere: countWhere, countArgs: countArgs,
		keys: keys, sig: sig, order: order, limit: limit, terms: terms, anyMode: anyMode,
	}, nil
}

// SearchPage runs a full-text query (or a plain listing when Q is empty)
// with filters, one keyset page at a time.
//
//	filter: search_tsv @@ websearch_to_tsquery
//	rank:   title match first, then lakebase_bm25 (<@>) when available,
//	        else ts_rank (tests / no extension)
//	plain:  ILIKE substring fallback (SEARCH_BACKEND=plain)
//
// Every order ends with canonical_id, and the next page starts strictly
// after the last row's sort tuple, so pages of unchanged rows never repeat or
// skip one. The varied order (varied.go) is the exception to what happens
// under writes: a listing's place there depends on its neighbours, so one
// that closes mid-walk can make a few others repeat or be skipped.
func (p *jobsPostgres) SearchPage(ctx context.Context, r searchRequest) (searchPage, error) {
	if p.aggs != nil && sharesVariedPage(r) {
		return p.sharedVariedPage(ctx, r)
	}
	return p.readPage(ctx, r)
}

// readPage is SearchPage read from the database.
func (p *jobsPostgres) readPage(ctx context.Context, r searchRequest) (searchPage, error) {
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return searchPage{}, err
	}
	plan, err := p.planSearch(ctx, db, r)
	if err != nil {
		return searchPage{}, err
	}
	limit, terms, anyMode := plan.limit, plan.terms, plan.anyMode
	query, args, keys, sig := plan.query, plan.args, plan.keys, plan.sig
	countArgs := plan.countArgs

	// The count and the facets do not depend on the page, so they run
	// beside it: a counted, faceted search costs the slowest of its queries,
	// not their sum. At most 1 (page) + 1 (count) + facetParallelism pool
	// connections are held at once, and only while the facets are cold.
	out := searchPage{Hits: make([]job, 0, limit), Total: -1}
	g, gctx := errgroup.WithContext(ctx)
	if r.Count {
		mode := "search"
		if anyMode {
			mode = "search-any"
		}
		g.Go(func() error {
			n, cerr := p.cachedCount(gctx, mode, terms, r.Filter, func(ctx context.Context) (int, error) {
				var n int
				if cerr := db.QueryRowContext(ctx, plan.countSQL(), countArgs...).Scan(&n); cerr != nil {
					return 0, fmt.Errorf("postgres: search count: %w", cerr)
				}
				return n, nil
			})
			out.Total = n
			if cerr != nil {
				out.Total = -1
			}
			return cerr
		})
	}
	if r.Facets {
		// Facets describe the kind the caller filtered to, so a
		// scholarship search shows scholarship categories and fields of
		// study. Best-effort: a failed facet read leaves them empty.
		// A filtered or searched list counts its own matches, so every
		// option it offers leads somewhere.
		g.Go(func() error {
			var ferr error
			if needsMatchFacets(r) {
				out.Facets, ferr = p.matchFacets(gctx, db, r)
			} else {
				out.Facets, ferr = p.FacetsFor(gctx, filterKind(r.Filter))
			}
			if ferr != nil && gctx.Err() == nil {
				util.Log(ctx).WithError(ferr).Warn("postgres: search facets failed; serving none")
			}
			return nil
		})
	}
	hits, next, err := p.scanSearchPage(gctx, db, query, args, keys, sig, plan.order, limit)
	err = firstRootCause(err, g.Wait())
	if err != nil {
		return searchPage{}, err
	}
	out.Hits, out.Next = hits, next
	return out, nil
}

// scanSearchPage runs one page query and reads up to limit hits; the row
// past the limit only yields the next page's cursor.
func (p *jobsPostgres) scanSearchPage(ctx context.Context, db *sql.DB, query string, args []any,
	keys []sortKey, sig, order string, limit int) ([]job, string, error) {
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("postgres: search: %w", err)
	}
	defer func() { _ = rows.Close() }()
	hits := make([]job, 0, limit)
	next := ""
	var last []any
	for rows.Next() {
		holders := sortValueHolders(keys)
		j, scanErr := scanJob(rows, holders...)
		if scanErr != nil {
			return nil, "", fmt.Errorf("postgres: search scan: %w", scanErr)
		}
		if len(hits) == limit {
			next = encodeCursor(sig, order, keys, last)
			break
		}
		hits = append(hits, j)
		last = derefSortValues(holders)
	}
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("postgres: search rows: %w", err)
	}
	return hits, next, nil
}

// Search is SearchPage with offset paging, a total and (when aggs is
// non-nil) facets. Kept for callers that want one plain page.
func (p *jobsPostgres) Search(
	ctx context.Context,
	q string,
	filter []map[string]any,
	sort string,
	limit int,
	offset int,
	aggs map[string]any,
) ([]job, int, map[string]map[string]int, error) {
	page, err := p.SearchPage(ctx, searchRequest{
		Q: q, TitleQ: q, Filter: filter, Sort: sort, Limit: limit, Offset: offset, Count: true, Facets: aggs != nil,
	})
	if err != nil {
		return nil, 0, nil, err
	}
	return page.Hits, page.Total, page.Facets, nil
}

// escapeLike escapes the ILIKE wildcards of user text (ESCAPE '\').
func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// allTimeFilter is the filter clause that drops Search's 1-month
// last_seen_at window (see the package comment).
func allTimeFilter() map[string]any {
	return map[string]any{"since": "alltime"}
}

// searchSince is the lower bound of Search's last_seen_at window: one month
// back, or no bound when filter carries allTimeFilter.
func searchSince(filter []map[string]any) time.Time {
	for _, clause := range filter {
		if v, ok := clause["since"].(string); ok && v == "alltime" {
			return time.Time{}
		}
	}
	return defaultSince()
}

// titleMatchExpr is true when the tsquery tsq matches the title itself.
// Relevance ordering puts those rows first: someone searching "nurse" wants
// nursing roles before listings that only mention nurses in the body, which
// BM25 or ts_rank over the whole search_tsv cannot tell apart.
func titleMatchExpr(tsq string) string {
	return `(to_tsvector('english', coalesce(title, '')) @@ ` + tsq + `)`
}

// usesExpr reports whether any key's expression contains expr.
func usesExpr(keys []sortKey, expr string) bool {
	return slices.ContainsFunc(keys, func(k sortKey) bool { return strings.Contains(k.expr, expr) })
}

// normTitle is the title with every whitespace run (U+00A0 included, which
// a regex \s does not match in every locale) collapsed to one space and the
// ends trimmed, as normalizeSearchQuery treats the query.
const normTitle = `btrim(regexp_replace(title, '[\s\u00a0]+', ' ', 'g'))`

// titleRankExpr grades how closely the title matches the query text, for
// the relevance order's first key:
//
//	3  the title is the query (a pasted title; case and spacing ignored)
//	2  the title contains the query verbatim and matches its words
//	   ("C++ Developer" over "C# Developer", which both lex to 'c'; the
//	   word match keeps "Nursery" out of "nurse")
//	1  the title matches its words (titleMatch)
//	0  only the body, employer or location matches
//
// exactIdx binds the query, likeIdx its ILIKE '%…%' pattern.
func titleRankExpr(exactIdx, likeIdx int, titleMatch string) string {
	return `CASE WHEN lower(` + normTitle + `) = lower($` + intToStr(exactIdx) + `) THEN 3` +
		` WHEN ` + normTitle + ` ILIKE $` + intToStr(likeIdx) + ` ESCAPE '\' AND ` + titleMatch + ` THEN 2` +
		` WHEN ` + titleMatch + ` THEN 1 ELSE 0 END`
}

// hasLexemes reports whether plainto_tsquery keeps any word of text, which
// only the english dictionary's stop-word list can tell.
func (p *jobsPostgres) hasLexemes(ctx context.Context, db *sql.DB, text string) (bool, error) {
	if text == "" {
		return false, nil
	}
	var ok bool
	if err := db.QueryRowContext(ctx,
		`SELECT numnode(plainto_tsquery('english', $1)) > 0`, text).Scan(&ok); err != nil {
		return false, fmt.Errorf("postgres: search lexemes: %w", err)
	}
	return ok, nil
}

// lakebaseBM25Available reports whether lakebase_text ranking can be used.
// The answer is reused for bm25ProbeTTL: extension state changes only with a
// deploy, and probing it on every text search cost one more query each.
func (p *jobsPostgres) lakebaseBM25Available(ctx context.Context, db *sql.DB) bool {
	p.bm25Mu.Lock()
	if !p.bm25Checked.IsZero() && time.Since(p.bm25Checked) < bm25ProbeTTL {
		ok := p.bm25OK
		p.bm25Mu.Unlock()
		return ok
	}
	p.bm25Mu.Unlock()

	var ok bool
	err := db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM pg_extension WHERE extname = 'lakebase_text'
		) AND EXISTS (
			SELECT 1 FROM pg_class c
			JOIN pg_namespace n ON n.oid = c.relnamespace
			WHERE c.relname = 'opportunities_search_bm25' AND n.nspname = 'public'
		)`).Scan(&ok)
	if err != nil {
		// Not cached: a transient failure must not pin ts_rank for 5 minutes.
		util.Log(ctx).WithError(err).Debug("lakebase_text availability probe failed")
		return false
	}
	p.bm25Mu.Lock()
	p.bm25OK, p.bm25Checked = ok, time.Now()
	p.bm25Mu.Unlock()
	return ok
}

// firstCategory returns the first category label stored under
// attributes.categories, or "".
func firstCategory(attrs map[string]any) string {
	list, _ := attrs["categories"].([]any)
	for _, v := range list {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Filter translation
// ---------------------------------------------------------------------------

// postgresWhere converts API filter clauses into a SQL fragment and args:
//
//	{"equals": {"country": "KE"}}
//	{"equals": {"categories": 123456789}}
//	{"range":  {"amount_min": {"gte": 500}}}
//	{"range":  {"amount_max": {"lte": 5000}}}
//
// Unknown shapes are skipped; this is intentionally not a general SQL DSL.
func postgresWhere(filter []map[string]any) (string, []any) {
	var b strings.Builder
	args := []any{}
	for _, clause := range filter {
		if eq, ok := clause["equals"].(map[string]any); ok {
			for col, raw := range eq {
				if s, isStr := raw.(string); col == "employment_type" && isStr {
					// Every spelling of the type, as the facet merged them. The
					// worker stores the type lower-cased, so the plain column
					// (and its partial index) is compared.
					if forms := employmentTypeStoredForms(s); len(forms) > 0 {
						ph := make([]string, len(forms))
						for i, f := range forms {
							args = append(args, f)
							ph[i] = "$" + intToStr(len(args))
						}
						b.WriteString(" AND employment_type IN (" + strings.Join(ph, ", ") + ")")
						continue
					}
				}
				colExpr, colArg, ok := translateEquals(col, raw, len(args)+1)
				if !ok {
					continue
				}
				b.WriteString(" AND ")
				b.WriteString(colExpr)
				args = append(args, colArg)
			}
			continue
		}
		if rng, ok := clause["range"].(map[string]any); ok {
			for col, raw := range rng {
				spec, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if gte, ok := spec["gte"]; ok {
					b.WriteString(" AND ")
					b.WriteString(quoteSafeCol(col))
					b.WriteString(" >= $" + intToStr(len(args)+1))
					args = append(args, gte)
				}
				if lte, ok := spec["lte"]; ok {
					b.WriteString(" AND ")
					b.WriteString(quoteSafeCol(col))
					b.WriteString(" <= $" + intToStr(len(args)+1))
					args = append(args, lte)
				}
			}
			continue
		}
	}
	return b.String(), args
}

// translateEquals maps an API filter name to a PostgreSQL column or JSONB
// expression. It returns false for unknown filters.
func translateEquals(col string, val any, pidx int) (string, any, bool) {
	switch col {
	case "kind", "country", "region", "city", "currency":
		return quoteSafeCol(col) + " = $" + intToStr(pidx), val, true
	case "geo_scope", "employment_type", "seniority":
		// Frequently-filtered fields are top-level columns.
		return col + " = $" + intToStr(pidx), val, true
	case "field_of_study", "degree_level", "procurement_domain", "focus_area":
		// Kind attributes, under attributes JSONB.
		return "attributes->>'" + col + "' = $" + intToStr(pidx), val, true
	case "categories", "category":
		// attributes.categories is a jsonb string array of human labels.
		// Case-insensitive membership.
		return `EXISTS (
			SELECT 1 FROM jsonb_array_elements_text(COALESCE(attributes->'categories','[]'::jsonb)) c
			 WHERE lower(c) = lower($` + intToStr(pidx) + `)
		)`, val, true
	case "remote":
		return "remote = $" + intToStr(pidx), val, true
	}
	return "", nil, false
}

// quoteSafeCol is a tiny allowlist guard for column names that ride
// in unquoted via filter or sort. Anything not in the allowlist is
// quoted and prefixed with `_invalid_` so the query fails fast in
// development rather than executing with attacker-influenced SQL.
func quoteSafeCol(col string) string {
	allowed := map[string]bool{
		"kind": true, "country": true, "region": true, "city": true,
		"currency": true, "remote": true,
		"amount_min": true, "amount_max": true,
		"posted_at": true, "deadline": true,
		"last_seen_at": true, "first_seen_at": true, "created_at": true,
		"employment_type": true, "seniority": true, "geo_scope": true,
	}
	if allowed[col] {
		return col
	}
	return `"_invalid_` + col + `"`
}

// orderByClause returns a full ORDER BY expression (column + direction +
// tie-breakers). closing_soon puts the soonest deadline first so users
// act on expiring opportunities before they age out of the catalog.
// SPA values "recent" / "quality" / "relevance" / "closing_soon" map onto
// safe columns; unknown keys fall back to newest posted_at.
func orderByClause(s string) string {
	switch strings.TrimSpace(strings.ToLower(s)) {
	case "closing_soon", "deadline_asc":
		return "deadline ASC NULLS LAST, posted_at DESC NULLS LAST, last_seen_at DESC NULLS LAST"
	case "deadline":
		return "deadline DESC NULLS LAST, posted_at DESC NULLS LAST, last_seen_at DESC NULLS LAST"
	case "salary_high", "amount_max":
		return "amount_max DESC NULLS LAST, posted_at DESC NULLS LAST, last_seen_at DESC NULLS LAST"
	case "amount_min":
		return "amount_min DESC NULLS LAST, posted_at DESC NULLS LAST, last_seen_at DESC NULLS LAST"
	case "last_seen_at":
		return "last_seen_at DESC NULLS LAST"
	case "first_seen_at":
		return "first_seen_at DESC NULLS LAST"
	default:
		// recent / quality / relevance / posted_at / empty
		return "posted_at DESC NULLS LAST, last_seen_at DESC NULLS LAST"
	}
}

// intToStr converts a small positive int to a decimal string without
// pulling in fmt. Placeholder numbering hits this 5–10× per query.
func intToStr(n int) string {
	if n < 0 {
		return "0"
	}
	if n < 10 {
		return string('0' + byte(n))
	}
	// 99 placeholders is the de-facto Postgres safety ceiling; up to
	// 999 covers any pathological caller.
	if n < 100 {
		return string('0'+byte(n/10)) + string('0'+byte(n%10))
	}
	return string('0'+byte(n/100)) + string('0'+byte((n/10)%10)) + string('0'+byte(n%10))
}

// Compile-time check that jobsPostgres satisfies JobsBackend.
var _ JobsBackend = (*jobsPostgres)(nil)

// firstRootCause picks the error to report from the page scan and the
// concurrent count/facets group. A failure in one cancels the shared context
// and surfaces as "context canceled" in the other, so a cancellation never
// hides a real error: the first error that is not a cancellation wins.
func firstRootCause(errs ...error) error {
	var first error
	for _, e := range errs {
		if e == nil {
			continue
		}
		if !errors.Is(e, context.Canceled) {
			return e
		}
		if first == nil {
			first = e
		}
	}
	return first
}
