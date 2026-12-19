package main

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// relatedQuery is what the related endpoint asks the database for.
type relatedQuery struct {
	// NeighbourFetch is how many nearest neighbours to read (an over-fetch:
	// the handler drops duplicates and applies the similarity floor).
	NeighbourFetch int
	// CompanyLimit caps the same-employer list.
	CompanyLimit int
	// CategoryFetch caps each branch of the category probe (same kind and
	// category: in the source's country, and elsewhere).
	CategoryFetch int
}

// relatedNeighbour is one nearest neighbour with its cosine distance
// (0 identical .. 2 opposite) to the source listing.
type relatedNeighbour struct {
	Job      job
	Distance float64
	// NoDistance: the row has no vector to measure (category probe only).
	NoDistance bool
	// ByCategory: the category probe found it (same kind and category as
	// the source), so its category vouches for it under a lower similarity
	// floor (relatedSameCategoryMargin).
	ByCategory bool
}

// relatedRows is the database's whole answer for one listing.
type relatedRows struct {
	// Source is nil when no listing matches the slug.
	Source *job
	// HasEmbedding is false when the source has no vector yet (or its kind
	// is not embedded): there are no neighbours to read.
	HasEmbedding bool
	// CompanyKey is the source's normalised employer (opportunities.company_key).
	CompanyKey string
	// Neighbours are live same-kind listings nearest first, without the source.
	Neighbours []relatedNeighbour
	// SameCompany are the employer's other live listings, newest first.
	SameCompany []job
}

// Row roles in the combined related result set.
const (
	relatedPartSource    = "src"
	relatedPartNeighbour = "sim"
	relatedPartCompany   = "co"
	relatedPartCategory  = "cat"
)

// relatedCategoryWindow is how many of the newest live listings each branch
// of the category probe reads (of the source's kind and country; of any kind
// elsewhere) before filtering by category, so a rare category cannot turn a
// request into a walk of a whole country or the whole catalogue. A rare kind
// may find nothing elsewhere in the window; its neighbours still come from
// the embedding.
const relatedCategoryWindow = 2000

// relatedGenericSQL lists genericCategories for a SQL NOT IN.
func relatedGenericSQL() string {
	gs := make([]string, 0, len(genericCategories))
	for g := range genericCategories {
		gs = append(gs, "'"+g+"'")
	}
	sort.Strings(gs)
	return strings.Join(gs, ", ")
}

// relatedColumns are the selectColumns output names, in scan order.
const relatedColumns = `canonical_id, slug, kind, title, description, has_how_to_apply,
	issuing_entity, country, region, city, remote, apply_url, posted_or_first_seen_at, deadline,
	currency, amount_min, amount_max, quality_score, attributes, categories_placeholder, visibility`

// relatedPlaceholderPred keeps a source whose employer names nobody out of
// the same-company branch (the handler checks again on what it gets back).
var relatedPlaceholderPred = func() string {
	keys := make([]string, 0, len(domain.PlaceholderEmployerKeys))
	for _, k := range domain.PlaceholderEmployerKeys {
		keys = append(keys, "'"+strings.ReplaceAll(k, "'", "''")+"'")
	}
	subs := make([]string, 0, len(domain.PlaceholderEmployerSubstrings))
	for _, s := range domain.PlaceholderEmployerSubstrings {
		subs = append(subs, strings.ReplaceAll(s, "'", "''"))
	}
	return fmt.Sprintf("s.company_key <> ALL (ARRAY[%s]) AND s.company_key !~ '%s'",
		strings.Join(keys, ", "), strings.Join(subs, "|"))
}()

// relatedSQL answers the whole endpoint in one statement: the source row, its
// nearest neighbours and its employer's other listings.
//
//   - cfg turns on pgvector's iterative HNSW scan for this statement only
//     (set_config is_local lasts until the implicit transaction ends). The
//     kind, liveness and not-self filters run after the index returns
//     candidates, so without it a filter that drops most of the first
//     ef_search candidates would return fewer than LIMIT rows.
//   - knn orders by o.embedding <=> s.embedding with the partial index's own
//     predicate (embedding IS NOT NULL AND hidden=false AND status='active'),
//     so opportunities_embedding_hnsw serves it. The similarity floor is
//     applied by the caller, outside the LIMIT: inside it, a source with no
//     close neighbour would make the iterative scan walk the whole graph.
//   - co is an equality probe of opportunities_company_idx (company_key,
//     newest first), live listings only.
//   - cat_here and cat_away are the category probe: live listings of the
//     source's kind with the source's first category, newest first, in the
//     source's country (filtered from its relatedCategoryWindow newest live
//     listings of the kind, an equality probe of
//     opportunities_kind_country_idx in last-seen order) and elsewhere
//     (filtered from the relatedCategoryWindow newest live listings, read
//     by a last_seen_at index). cat adds each one's distance to the source
//     (a primary-key probe per row; NULL without a vector). Only for a
//     source with a vector (without one the handler uses the text fallback) and a
//     specific category: a generic one ("management") or none vouches for
//     nothing. The embedding of an informal listing can be dominated by a
//     board's or employer's boilerplate, so its neighbours alone may hold no
//     listing of the same work at all.
//
// $1 slug or canonical id, $2 neighbour fetch, $3 company limit, $4 category
// fetch per branch.
var relatedSQL = `WITH cfg AS MATERIALIZED (
  SELECT set_config('hnsw.iterative_scan', 'strict_order', true) AS iter,
         set_config('hnsw.ef_search', '100', true) AS ef
), src AS MATERIALIZED (
  SELECT ` + selectColumns + `, embedding, company_key,
         CASE WHEN lower(btrim(attributes->'categories'->>0)) NOT IN (` + relatedGenericSQL() + `)
              THEN lower(btrim(attributes->'categories'->>0)) END AS cat_first
  FROM opportunities
  WHERE slug = $1 OR canonical_id = $1
  LIMIT 1
), knn AS (
  SELECT k.*
  FROM src s
  CROSS JOIN cfg c
  CROSS JOIN LATERAL (
    SELECT ` + selectColumns + `, o.embedding <=> s.embedding AS dist
    FROM opportunities o
    WHERE c.iter IS NOT NULL
      AND s.embedding IS NOT NULL
      AND s.visibility = 'live'
      AND o.embedding IS NOT NULL AND o.hidden = false AND o.status = 'active'
      AND o.kind = s.kind
      AND o.canonical_id <> s.canonical_id
      AND ` + domain.DeadlineOpenSQL("o.deadline") + `
    ORDER BY o.embedding <=> s.embedding
    LIMIT $2::int
  ) k
), co AS (
  SELECT k.*
  FROM src s
  CROSS JOIN LATERAL (
    SELECT ` + selectColumns + `
    FROM opportunities o
    WHERE s.visibility = 'live'
      AND s.company_key IS NOT NULL AND ` + relatedPlaceholderPred + `
      AND o.company_key = s.company_key
      AND o.hidden = false AND o.status = 'active'
      AND ` + domain.DeadlineOpenSQL("o.deadline") + `
      AND o.canonical_id <> s.canonical_id
    ORDER BY o.posted_at DESC NULLS LAST, o.canonical_id
    LIMIT $3::int
  ) k
), cat_here AS (
  SELECT k.*
  FROM src s
  CROSS JOIN LATERAL (
    SELECT ` + selectColumns + `
    FROM (
      SELECT * FROM opportunities r
      WHERE s.visibility = 'live' AND s.cat_first IS NOT NULL AND s.embedding IS NOT NULL
        AND s.country IS NOT NULL
        AND r.hidden = false AND r.status = 'active'
        AND r.kind = s.kind AND r.country = s.country
      ORDER BY r.last_seen_at DESC
      LIMIT ` + strconv.Itoa(relatedCategoryWindow) + `
    ) o
    WHERE o.canonical_id <> s.canonical_id
      AND ` + domain.DeadlineOpenSQL("o.deadline") + `
      AND lower(btrim(o.attributes->'categories'->>0)) = s.cat_first
    ORDER BY o.last_seen_at DESC
    LIMIT $4::int
  ) k
), cat_away AS (
  SELECT k.*
  FROM src s
  CROSS JOIN LATERAL (
    SELECT ` + selectColumns + `
    FROM (
      SELECT * FROM opportunities r
      WHERE s.visibility = 'live' AND s.cat_first IS NOT NULL AND s.embedding IS NOT NULL
        AND r.hidden = false AND r.status = 'active'
      ORDER BY r.last_seen_at DESC
      LIMIT ` + strconv.Itoa(relatedCategoryWindow) + `
    ) o
    WHERE o.kind = s.kind
      AND o.country IS DISTINCT FROM s.country
      AND o.canonical_id <> s.canonical_id
      AND ` + domain.DeadlineOpenSQL("o.deadline") + `
      AND lower(btrim(o.attributes->'categories'->>0)) = s.cat_first
    ORDER BY o.last_seen_at DESC
    LIMIT $4::int
  ) k
), cat AS (
  SELECT c.*, (SELECT e.embedding <=> s.embedding FROM opportunities e WHERE e.canonical_id = c.canonical_id) AS dist
  FROM (SELECT * FROM cat_here UNION ALL SELECT * FROM cat_away) c
  CROSS JOIN src s
)
SELECT ` + relatedColumns + `, 'src'::text AS part, NULL::float8 AS dist,
       company_key, (embedding IS NOT NULL) AS has_embedding
FROM src
UNION ALL
SELECT ` + relatedColumns + `, 'sim', dist, NULL, true FROM knn
UNION ALL
SELECT ` + relatedColumns + `, 'co', NULL, NULL, true FROM co
UNION ALL
SELECT ` + relatedColumns + `, 'cat', dist, NULL, true FROM cat`

// Related reads a listing, its nearest neighbours by embedding and its
// employer's other listings in one round trip.
func (p *jobsPostgres) Related(ctx context.Context, slug string, q relatedQuery) (relatedRows, error) {
	var out relatedRows
	if slug == "" {
		return out, nil
	}
	db, err := p.sqlDB(ctx, true)
	if err != nil {
		return out, fmt.Errorf("postgres: pool: %w", err)
	}
	rows, err := db.QueryContext(ctx, relatedSQL, slug, q.NeighbourFetch, q.CompanyLimit, q.CategoryFetch)
	if err != nil {
		return out, fmt.Errorf("postgres: related: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			part     string
			dist     *float64
			key      *string
			hasEmbed bool
		)
		j, err := scanJob(rows, &part, &dist, &key, &hasEmbed)
		if err != nil {
			return relatedRows{}, fmt.Errorf("postgres: related scan: %w", err)
		}
		switch part {
		case relatedPartSource:
			src := j
			out.Source = &src
			out.HasEmbedding = hasEmbed
			if key != nil {
				out.CompanyKey = *key
			}
		case relatedPartNeighbour:
			d := 0.0
			if dist != nil {
				d = *dist
			}
			out.Neighbours = append(out.Neighbours, relatedNeighbour{Job: j, Distance: d})
		case relatedPartCompany:
			out.SameCompany = append(out.SameCompany, j)
		case relatedPartCategory:
			n := relatedNeighbour{Job: j, ByCategory: true, NoDistance: dist == nil}
			if dist != nil {
				n.Distance = *dist
			}
			out.Neighbours = append(out.Neighbours, n)
		}
	}
	if err := rows.Err(); err != nil {
		return relatedRows{}, fmt.Errorf("postgres: related rows: %w", err)
	}
	return out, nil
}
