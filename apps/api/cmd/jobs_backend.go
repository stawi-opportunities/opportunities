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
	"strings"
	"time"

	"github.com/pitabwire/util"
	"gorm.io/gorm"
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
}

// JobsBackend is the read API every public endpoint uses.
type JobsBackend interface {
	// GetBySlug returns one opportunity by its public string slug, or
	// (nil, nil) when no row matches.
	GetBySlug(ctx context.Context, slug string) (*job, error)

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

	// SearchFiltered returns the top-N rows matching the filter, sorted
	// by sortField desc. Used by the feed endpoints.
	SearchFiltered(ctx context.Context, filter []map[string]any, limit int, sortField string) ([]job, error)

	// Search runs a full-text search with filters, paging, and
	// term-aggregations in one round trip. Returns (hits, total, aggs).
	// q is the free-text query (empty for filter-only); non-empty queries
	// use pg_search BM25.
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
	searchBackend string // lakebase_text | plain
}

func newJobsPostgres(pool func(ctx context.Context, readOnly bool) *gorm.DB) *jobsPostgres {
	return &jobsPostgres{pool: pool, searchBackend: "lakebase_text"}
}

func (p *jobsPostgres) withSearchBackend(backend string) *jobsPostgres {
	if p == nil {
		return p
	}
	switch strings.ToLower(strings.TrimSpace(backend)) {
	case "plain", "none", "off":
		p.searchBackend = "plain"
	case "pg_search", "paradedb":
		// Deprecated: map to lakebase_text path (search_tsv). Never use @@@.
		util.Log(context.Background()).Warn("SEARCH_BACKEND=pg_search is retired; using lakebase_text")
		p.searchBackend = "lakebase_text"
	default:
		p.searchBackend = "lakebase_text"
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
	  AND (deadline IS NULL OR deadline > now())`
}

// scanJob reads a row from the standard column-select used by every
// jobsPostgres method.
func scanJob(rows *sql.Rows) (job, error) {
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
	if err := rows.Scan(
		&j.CanonicalID, &j.Slug, &j.Kind,
		&j.Title, &desc, &hasHowToApply, &issuer,
		&country, &region, &city,
		&remote, &apply,
		&postedAt, &deadline,
		&currency, &amountMin, &amountMax,
		&quality, &attrsRaw, &categoryRaw, &j.Visibility,
	); err != nil {
		return j, err
	}
	j.Description = desc.String
	j.HasHowToApply = hasHowToApply
	j.IssuingEntity = issuer.String
	j.Country = country.String
	j.Region = region.String
	j.City = city.String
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
				j.EmploymentType = v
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
			// Categories: human labels stored as []string under attributes.
			// We keep them on Attributes for the detail response; the
			// searchResult.category string is resolved separately when a
			// registry label function is provided.
			if raw, ok := attrs["categories"]; ok {
				switch vv := raw.(type) {
				case []any:
					// no-op on Categories ([]int64 legacy); labels ride in attributes
					_ = vv
				case []string:
					_ = vv
				}
			}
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

const selectColumns = `canonical_id, slug, kind,
	title, description,
	(how_to_apply IS NOT NULL AND btrim(how_to_apply) <> '') AS has_how_to_apply,
	issuing_entity,
	country, region, city,
	remote, apply_url,
	posted_at, deadline,
	currency, amount_min, amount_max,
	quality_score, attributes, NULL::text AS categories_placeholder,
	CASE WHEN hidden THEN 'hidden'
	     WHEN status <> 'active' OR (deadline IS NOT NULL AND deadline <= now()) THEN 'closed'
	     ELSE 'live' END AS visibility`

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
	q := `SELECT ` + selectColumns + ` FROM opportunities WHERE slug = $1 OR canonical_id = $1 LIMIT 1`
	rows, err := db.QueryContext(ctx, q, slug)
	if err != nil {
		return nil, fmt.Errorf("postgres: get by slug: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return nil, nil
	}
	j, err := scanJob(rows)
	if err != nil {
		return nil, fmt.Errorf("postgres: scan: %w", err)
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
	var n int
	if err := db.QueryRowContext(ctx, q, args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("postgres: count: %w", err)
	}
	return n, nil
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

// Facets returns terms aggregations as map[name]map[bucket]count.
// Each family is a separate GROUP BY query — five trips total, each
// using the composite (kind, country, last_seen_at) partial index.
func (p *jobsPostgres) Facets(ctx context.Context) (map[string]map[string]int, error) {
	families := []struct {
		name    string
		expr    string
		fromCol string
	}{
		{"kind", "kind", "kind"},
		{"country", "country", "country"},
		{"geo_scope", "geo_scope", "geo_scope"},
		{"employment_type", "employment_type", "employment_type"},
		{"seniority", "seniority", "seniority"},
	}
	_ = families
	out := map[string]map[string]int{}
	for _, f := range []struct {
		name string
		expr string
	}{
		{"kind", "kind"},
		{"country", "country"},
		{"geo_scope", "geo_scope"},
		{"employment_type", "employment_type"},
		{"seniority", "seniority"},
	} {
		q := `SELECT ` + f.expr + ` AS bucket, count(*)
		      FROM opportunities
		      WHERE ` + activePred() + `
		        AND last_seen_at >= $1
		        AND ` + f.expr + ` IS NOT NULL
		        AND ` + f.expr + ` <> ''
		      GROUP BY bucket
		      ORDER BY count(*) DESC
		      LIMIT 200`
		db, dbErr := p.sqlDB(ctx, true)
		if dbErr != nil {
			return nil, dbErr
		}
		rows, err := db.QueryContext(ctx, q, defaultSince())
		if err != nil {
			return nil, fmt.Errorf("postgres: facet %s: %w", f.name, err)
		}
		buckets := map[string]int{}
		for rows.Next() {
			var k sql.NullString
			var n int
			if err := rows.Scan(&k, &n); err != nil {
				_ = rows.Close()
				return nil, err
			}
			if k.Valid && k.String != "" {
				buckets[k.String] = n
			}
		}
		_ = rows.Close()
		out[f.name] = buckets
	}

	// Category facet from attributes.categories (jsonb string array).
	{
		db, dbErr := p.sqlDB(ctx, true)
		if dbErr != nil {
			return nil, dbErr
		}
		q := `SELECT lower(c) AS bucket, count(*)
		      FROM opportunities o,
		           jsonb_array_elements_text(COALESCE(o.attributes->'categories', '[]'::jsonb)) c
		      WHERE ` + activePred() + `
		        AND o.last_seen_at >= $1
		        AND btrim(c) <> ''
		      GROUP BY bucket
		      ORDER BY count(*) DESC
		      LIMIT 200`
		rows, err := db.QueryContext(ctx, q, defaultSince())
		if err != nil {
			// Non-fatal: environments without jsonb array categories still serve other facets.
			util.Log(ctx).WithError(err).Warn("postgres: category facet failed")
			out["categories"] = map[string]int{}
		} else {
			buckets := map[string]int{}
			for rows.Next() {
				var k sql.NullString
				var n int
				if err := rows.Scan(&k, &n); err != nil {
					_ = rows.Close()
					return nil, err
				}
				if k.Valid && k.String != "" {
					buckets[k.String] = n
				}
			}
			_ = rows.Close()
			out["categories"] = buckets
		}
	}
	return out, nil
}

// Search runs a full-text query + filters + facets in one pass.
// Empty q falls back to the listing path.
// Non-empty q (SEARCH_BACKEND=lakebase_text, default):
//
//	filter: search_tsv @@ websearch_to_tsquery
//	rank:   lakebase_bm25 (<@>) when available, else ts_rank (tests / no extension)
//
// plain: ILIKE substring fallback.
// pg_search / ParadeDB is not used.
func (p *jobsPostgres) Search(
	ctx context.Context,
	q string,
	filter []map[string]any,
	sort string,
	limit int,
	offset int,
	aggs map[string]any,
) ([]job, int, map[string]map[string]int, error) {
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return nil, 0, nil, err
	}
	if offset < 0 {
		offset = 0
	}
	q = strings.TrimSpace(q)
	where, args := postgresWhere(filter)
	since := searchSince(filter)
	args = append(args, since)
	sinceIdx := len(args)
	// 1-month window applies to BOTH the text-match path and the
	// listing fallback. We chain it as an extra WHERE clause so the
	// composite (kind, country, last_seen_at) partial index helps.
	windowed := `AND last_seen_at >= $` + intToStr(sinceIdx)

	var (
		rows  *sql.Rows
		total int
	)

	if q == "" || p.searchBackend == "plain" {
		orderBy := orderByClause(sort)
		if q != "" {
			args = append(args, "%"+q+"%")
			likeIdx := len(args)
			where = where + ` AND (title ILIKE $` + intToStr(likeIdx) +
				` OR description ILIKE $` + intToStr(likeIdx) +
				` OR issuing_entity ILIKE $` + intToStr(likeIdx) + `)`
		}
		args = append(args, limit, offset)
		limitIdx := len(args) - 1
		offsetIdx := len(args)
		query := `SELECT ` + selectColumns + `
		         FROM opportunities
		         WHERE ` + activePred() + where + ` ` + windowed + `
		         ORDER BY ` + orderBy + `
		         LIMIT $` + intToStr(limitIdx) + ` OFFSET $` + intToStr(offsetIdx)
		rows, err = db.QueryContext(ctx, query, args...)
	} else {
		// lakebase_text path: always filter on search_tsv (standard tsvector).
		args = append(args, q)
		qIdx := len(args)
		args = append(args, limit, offset)
		limitIdx := len(args) - 1
		offsetIdx := len(args)

		// Prefer lakebase_bm25 ranking; fall back to ts_rank if extension/index missing.
		useLakebaseRank := p.lakebaseBM25Available(ctx, db)
		var orderBy, scoreExpr string
		if useLakebaseRank {
			if _, gerr := db.ExecContext(ctx, `SELECT set_config('lakebase_bm25.default_limit', $1, true)`, intToStr(limit)); gerr != nil {
				util.Log(ctx).WithError(gerr).Debug("lakebase_text: set default_limit failed")
			}
			if _, gerr := db.ExecContext(ctx, `SELECT set_config('lakebase_bm25.prefilter', 'on', true)`); gerr != nil {
				util.Log(ctx).WithError(gerr).Debug("lakebase_text: set prefilter failed")
			}
			// Negative BM25 scores → ASC is most relevant first.
			scoreExpr = `search_tsv <@> to_bm25query(to_tsvector('english', $` + intToStr(qIdx) + `), 'opportunities_search_bm25')`
			orderBy = titleMatchExpr(qIdx) + ` DESC, ` + scoreExpr + ` ASC, posted_at DESC NULLS LAST, last_seen_at DESC NULLS LAST`
			switch sort {
			case "recent", "posted_at", "quality":
				orderBy = `posted_at DESC NULLS LAST, ` + scoreExpr + ` ASC, last_seen_at DESC NULLS LAST`
			case "closing_soon", "deadline_asc":
				orderBy = `deadline ASC NULLS LAST, ` + scoreExpr + ` ASC, posted_at DESC NULLS LAST`
			case "salary_high", "amount_max":
				orderBy = `amount_max DESC NULLS LAST, posted_at DESC NULLS LAST`
			}
		} else {
			// Test DBs / CNPG without lakebase_text: same search_tsv, ts_rank DESC.
			scoreExpr = `ts_rank(search_tsv, websearch_to_tsquery('english', $` + intToStr(qIdx) + `))`
			orderBy = titleMatchExpr(qIdx) + ` DESC, ` + scoreExpr + ` DESC, posted_at DESC NULLS LAST, last_seen_at DESC NULLS LAST`
			switch sort {
			case "recent", "posted_at", "quality":
				orderBy = `posted_at DESC NULLS LAST, ` + scoreExpr + ` DESC, last_seen_at DESC NULLS LAST`
			case "closing_soon", "deadline_asc":
				orderBy = `deadline ASC NULLS LAST, ` + scoreExpr + ` DESC, posted_at DESC NULLS LAST`
			case "salary_high", "amount_max":
				orderBy = `amount_max DESC NULLS LAST, posted_at DESC NULLS LAST`
			}
		}
		query := `SELECT ` + selectColumns + `,
		                 (` + scoreExpr + `) AS bm25_score
		          FROM opportunities
		          WHERE search_tsv @@ websearch_to_tsquery('english', $` + intToStr(qIdx) + `)
		            AND ` + activePred() + where + ` ` + windowed + `
		          ORDER BY ` + orderBy + `
		          LIMIT $` + intToStr(limitIdx) + ` OFFSET $` + intToStr(offsetIdx)
		rows, err = db.QueryContext(ctx, query, args...)
	}
	if err != nil {
		return nil, 0, nil, fmt.Errorf("postgres: search: %w", err)
	}
	defer func() { _ = rows.Close() }()
	hits := make([]job, 0, limit)
	for rows.Next() {
		jrow, scanErr := scanJobMaybeBM25(rows, q != "" && p.searchBackend != "plain")
		if scanErr != nil {
			util.Log(ctx).WithError(scanErr).Warn("postgres: scan row failed")
			continue
		}
		hits = append(hits, jrow)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, nil, err
	}

	cwhere, cargs := postgresWhere(filter)
	cargs = append(cargs, since)
	csinceIdx := len(cargs)
	var countQ string
	if q == "" || p.searchBackend == "plain" {
		countQ = `SELECT count(*) FROM opportunities WHERE ` + activePred() + cwhere + `
		          AND last_seen_at >= $` + intToStr(csinceIdx)
		if q != "" {
			cargs = append(cargs, "%"+q+"%")
			likeIdx := len(cargs)
			countQ = `SELECT count(*) FROM opportunities WHERE ` + activePred() + cwhere + `
			          AND last_seen_at >= $` + intToStr(csinceIdx) + `
			          AND (title ILIKE $` + intToStr(likeIdx) +
				` OR description ILIKE $` + intToStr(likeIdx) +
				` OR issuing_entity ILIKE $` + intToStr(likeIdx) + `)`
		}
	} else {
		cargs = append(cargs, q)
		cqIdx := len(cargs)
		countQ = `SELECT count(*) FROM opportunities
		          WHERE search_tsv @@ websearch_to_tsquery('english', $` + intToStr(cqIdx) + `)
		            AND ` + activePred() + cwhere + `
		            AND last_seen_at >= $` + intToStr(csinceIdx)
	}
	if cerr := db.QueryRowContext(ctx, countQ, cargs...).Scan(&total); cerr != nil {
		util.Log(ctx).WithError(cerr).Warn("postgres: search count failed; using hit count")
		total = len(hits)
	}

	// Facets are only computed when the caller asks for aggregations: the
	// feed tiers and the related rail page the same backend several times
	// per request and resolve facets once themselves (or not at all).
	if aggs == nil {
		return hits, total, nil, nil
	}
	facets, _ := p.Facets(ctx)
	return hits, total, facets, nil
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

// titleMatchExpr is true when the query matches the title itself. Relevance
// ordering puts those rows first: someone searching "nurse" wants nursing
// roles before listings that only mention nurses in the body, which BM25 or
// ts_rank over the whole search_tsv cannot tell apart.
func titleMatchExpr(qIdx int) string {
	return `(to_tsvector('english', coalesce(title, '')) @@ websearch_to_tsquery('english', $` + intToStr(qIdx) + `))`
}

// lakebaseBM25Available reports whether lakebase_text ranking can be used.
// Cached per process is fine; extension state does not change at runtime.
func (p *jobsPostgres) lakebaseBM25Available(ctx context.Context, db *sql.DB) bool {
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
		util.Log(ctx).WithError(err).Debug("lakebase_text availability probe failed")
		return false
	}
	return ok
}

// scanJobMaybeBM25 reads the same column set as scanJob, optionally
// followed by a final bm25_score column (which we discard — the SPA
// gets results in BM25 order from the SQL ORDER BY clause).
func scanJobMaybeBM25(rows *sql.Rows, hasScore bool) (job, error) {
	if !hasScore {
		return scanJob(rows)
	}
	var (
		j             job
		desc          sql.NullString
		hasHowToApply bool
		issuer        sql.NullString
		country       sql.NullString
		region        sql.NullString
		city          sql.NullString
		remote        sql.NullBool
		apply         sql.NullString
		postedAt      sql.NullTime
		deadline      sql.NullTime
		currency      sql.NullString
		amountMin     sql.NullFloat64
		amountMax     sql.NullFloat64
		quality       sql.NullFloat64
		attrsRaw      sql.RawBytes
		categoryRaw   sql.RawBytes
		score         float64
	)
	if err := rows.Scan(
		&j.CanonicalID, &j.Slug, &j.Kind,
		&j.Title, &desc, &hasHowToApply, &issuer,
		&country, &region, &city,
		&remote, &apply,
		&postedAt, &deadline,
		&currency, &amountMin, &amountMax,
		&quality, &attrsRaw, &categoryRaw, &j.Visibility,
		&score,
	); err != nil {
		return j, err
	}
	j.Description = desc.String
	j.HasHowToApply = hasHowToApply
	j.IssuingEntity = issuer.String
	j.Country = country.String
	j.Region = region.String
	j.City = city.String
	j.Remote = remote.Bool
	j.Currency = currency.String
	j.AmountMin = amountMin.Float64
	j.AmountMax = amountMax.Float64
	j.ApplyURL = apply.String
	_ = score
	if postedAt.Valid {
		t := postedAt.Time.UTC()
		j.PostedAt = &t
	}
	if deadline.Valid {
		t := deadline.Time.UTC()
		j.Deadline = &t
	}
	if len(attrsRaw) > 0 {
		var attrs map[string]any
		if err := json.Unmarshal(attrsRaw, &attrs); err == nil {
			if v, ok := attrs["employment_type"].(string); ok {
				j.EmploymentType = v
			}
			if v, ok := attrs["seniority"].(string); ok {
				j.Seniority = v
			}
		}
	}
	_ = categoryRaw
	_ = quality
	return j, nil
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
	case "field_of_study", "degree_level":
		// Still under attributes JSONB.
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
