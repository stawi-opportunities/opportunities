package matching

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/lib/pq"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

type KNN struct {
	db *sql.DB

	// iterState caches the pgvector iterative-scan probe: 0 unknown,
	// 1 unsupported, 2 supported.
	iterState atomic.Int32
}

func NewKNN(db *sql.DB) *KNN { return &KNN{db: db} }

type FanOutKNNParams struct {
	OppEmbedding []float32
	OppKind      string
	OppCountry   string
	OppSalaryMax *int
	Limit        int
}

type CandidateHit struct {
	CandidateID    string
	Distance       float64
	MinScore       float64
	DailyCap       int
	WeeklyCap      int
	Kinds          []string
	Countries      []string
	SalaryFloorUSD *int
	// Text is short conversation-grounded persona (rerank_text) for stage-2.
	Text string
}

const fanOutKNNSQL = `
SELECT candidate_id,
       embedding <=> $1::vector AS distance,
       min_score, daily_cap, weekly_cap, kinds, countries, salary_floor_usd,
       COALESCE(rerank_text, '') AS text
FROM candidate_match_indexes
WHERE enabled = TRUE
  AND $2 = ANY(kinds)
  AND ( $3 = '' OR cardinality(countries) = 0 OR $3 = ANY(countries) OR 'remote' = ANY(countries) )
  AND ( $4::int IS NULL OR salary_floor_usd IS NULL OR salary_floor_usd <= $4::int )
ORDER BY embedding <=> $1::vector
LIMIT $5
`

// maxEFSearch is pgvector's hnsw.ef_search ceiling.
const maxEFSearch = 1000

// knnTx opens a read-only transaction whose HNSW scans can return limit
// neighbours: hnsw.ef_search (default 40) caps how many rows an index scan
// yields, so a LIMIT of 250 or 1000 would otherwise get ~40, fewer still
// after the WHERE filters. Iterative scans (pgvector >= 0.8) keep searching
// until the filtered LIMIT is met. set_config with is_local=true scopes both
// to this transaction (safe behind a transaction-mode pooler).
func (k *KNN) knnTx(ctx context.Context, limit int) (*sql.Tx, error) {
	// Probe before taking the transaction's connection: the probe needs a
	// connection of its own.
	iterative := k.iterativeScan(ctx)
	tx, err := k.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	ef := min(max(limit, 40), maxEFSearch)
	q := `SELECT set_config('hnsw.ef_search', $1, true)`
	if iterative {
		q += `, set_config('hnsw.iterative_scan', 'relaxed_order', true)`
	}
	if _, err := tx.ExecContext(ctx, q, strconv.Itoa(ef)); err != nil {
		_ = tx.Rollback()
		return nil, fmt.Errorf("hnsw settings: %w", err)
	}
	return tx, nil
}

// iterativeScan reports whether pgvector supports hnsw.iterative_scan
// (>= 0.8; older versions reject the setting once the extension is loaded).
// The answer is cached once known; a failed probe is retried next call.
// No lock is held across the probe: concurrent first callers may each
// probe once, and agree.
func (k *KNN) iterativeScan(ctx context.Context) bool {
	switch k.iterState.Load() {
	case 1:
		return false
	case 2:
		return true
	}
	var v string
	if err := k.db.QueryRowContext(ctx, `SELECT extversion FROM pg_extension WHERE extname = 'vector'`).Scan(&v); err != nil {
		return false
	}
	var major, minor int
	if _, err := fmt.Sscanf(v, "%d.%d", &major, &minor); err != nil {
		return false
	}
	ok := major > 0 || minor >= 8
	state := int32(1)
	if ok {
		state = 2
	}
	k.iterState.Store(state)
	return ok
}

// fanOutKNNCostSQL tells the planner what comparing two embeddings costs. It
// prices an operator at 0.0025 and leaves out the out-of-line pages each 4 KB
// vector is read from, so every new job was compared with every seeker. At
// this price a job open to many seekers uses the HNSW index, and one only a
// few seekers want stays an exact comparison of those few. It holds for this
// transaction only.
const fanOutKNNCostSQL = `SET LOCAL cpu_operator_cost = 0.2`

func (k *KNN) FanOutKNN(ctx context.Context, p FanOutKNNParams) ([]CandidateHit, error) {
	limit := p.Limit
	if limit <= 0 {
		limit = 500
	}
	var salaryMax any
	if p.OppSalaryMax != nil {
		salaryMax = *p.OppSalaryMax
	}
	tx, err := k.knnTx(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("matching: fan-out knn: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, fanOutKNNCostSQL); err != nil {
		return nil, fmt.Errorf("matching: fan-out knn cost: %w", err)
	}
	rows, err := tx.QueryContext(ctx, fanOutKNNSQL,
		vectorLiteral(p.OppEmbedding), p.OppKind, p.OppCountry, salaryMax, limit)
	if err != nil {
		return nil, fmt.Errorf("matching: fan-out knn: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]CandidateHit, 0, limit)
	for rows.Next() {
		var (
			h         CandidateHit
			kinds     pq.StringArray
			countries pq.StringArray
			floor     sql.NullInt64
		)
		if err := rows.Scan(&h.CandidateID, &h.Distance, &h.MinScore,
			&h.DailyCap, &h.WeeklyCap, &kinds, &countries, &floor, &h.Text); err != nil {
			return nil, fmt.Errorf("matching: fan-out knn scan: %w", err)
		}
		h.Kinds = []string(kinds)
		h.Countries = []string(countries)
		if floor.Valid {
			v := int(floor.Int64)
			h.SalaryFloorUSD = &v
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("matching: knn rows: %w", err)
	}
	// Iterative scans in relaxed_order return near neighbours slightly out
	// of distance order.
	sort.SliceStable(out, func(a, b int) bool { return out[a].Distance < out[b].Distance })
	return out, nil
}

// ReverseKNNParams configures semantic (pgvector) opportunity retrieval for a
// candidate embedding. Retrieval is semantic-first: ORDER BY embedding distance
// uses the opportunities HNSW index. Hard country filters only when
// HardCountries is true; kinds hard-filter by default when Kinds is non-empty
// (product scopes job vs scholarship) unless SoftKinds is set.
type ReverseKNNParams struct {
	CandidateEmbedding []float32
	Kinds              []string
	Countries          []string
	// SoftKinds when true skips the kind SQL filter even if Kinds is set.
	// Default false: kind is hard-scoped when Kinds is non-empty.
	SoftKinds bool
	// HardCountries when true applies countries as a SQL filter (legacy).
	// Default false: countries still influence Score.GeoMatch after retrieval.
	HardCountries bool
	Since         time.Time
	// Limit is the semantic recall size (nearest neighbours). Default 250.
	Limit int
	// MaxDistance is pgvector cosine distance ceiling (0–2). ≤0 = no cap.
	// Typical semantic cutoff ~0.85–1.0 (similarity ≳ 0.5–0.575).
	MaxDistance float64
}

type OppHit struct {
	OpportunityID string
	Distance      float64
	Kind          string
	Country       string
	FirstSeenAt   time.Time
	// Text is the opportunity's title + truncated description, used as the
	// document passed to the cross-encoder reranker.
	Text string
	// Listing facts the seeker fit rules read (fit.go).
	Title         string
	IssuingEntity string
	Remote        bool
	RemoteType    string
	LocationText  string
	Language      string
}

// Facts returns the listing fields fit rules read.
func (h OppHit) Facts() JobFacts {
	return JobFacts{Title: h.Title, Country: h.Country, LocationText: h.LocationText,
		Remote: h.Remote, RemoteType: h.RemoteType, Language: h.Language, Description: h.Text, Employer: h.IssuingEntity}
}

// reverseKNNSQL is semantic-first: ORDER BY embedding distance uses the
// opportunities HNSW index (vector_cosine_ops). Hard filters only drop
// closed (inactive, hidden or past the deadline) and non-embedded rows and
// apply optional kind/country/distance caps.
var reverseKNNSQL = `
SELECT canonical_id,
       embedding <=> $1::vector AS distance,
       COALESCE(kind, '')    AS kind,
       COALESCE(country, '') AS country,
       first_seen_at,
       COALESCE(title,'') || ' ' || left(COALESCE(attributes->>'description',''), 1500) AS text,
       COALESCE(title,'') AS title,
       COALESCE(issuing_entity,'') AS issuing_entity,
       remote,
       COALESCE(attributes->>'remote_type','') AS remote_type,
       concat_ws(', ', NULLIF(attributes->>'location_text',''), NULLIF(city,''), NULLIF(region,'')) AS location_text,
       COALESCE(attributes->>'language','') AS language
FROM opportunities
WHERE status = 'active'
  AND hidden = false
  AND embedding IS NOT NULL
  AND ` + domain.DeadlineOpenSQL("deadline") + `
  AND first_seen_at > $2
  AND ( NOT $3::bool OR cardinality($4::text[]) = 0 OR kind = ANY($4) )
  AND ( NOT $5::bool OR cardinality($6::text[]) = 0 OR 'remote' = ANY($6) OR COALESCE(country, '') = '' OR country = ANY($6) )
  AND ( $7::float8 <= 0 OR (embedding <=> $1::vector) <= $7::float8 )
ORDER BY embedding <=> $1::vector
LIMIT $8
`

// reverseKNNCostSQL tells the planner what comparing two embeddings costs.
// It prices an operator at 0.0025 and does not count the out-of-line pages
// each 4 KB vector is read from, so it compared every open listing (over a
// second at 85,000) rather than use the HNSW index. At this price a wide
// search uses the index, and one that a rare kind, a country or a recent date
// has already narrowed stays an exact comparison of those few rows; forcing
// the index there would lose many of them (hnsw.max_scan_tuples). It holds
// for this transaction only.
const reverseKNNCostSQL = `SET LOCAL cpu_operator_cost = 0.2`

// DefaultReverseKNNLimit is the default semantic recall size for MatchInvoke /
// GapFill (larger than the old 100 so HNSW surfaces more true neighbours).
const DefaultReverseKNNLimit = 250

// DefaultSemanticMaxDistance is the default cosine-distance ceiling applied
// during reverse-KNN. Cosine similarity ≳ 1 − 0.90/2 = 0.55. ≤0 in
// ReverseKNNParams means "no SQL distance cap".
const DefaultSemanticMaxDistance = 0.90

func (k *KNN) ReverseKNN(ctx context.Context, p ReverseKNNParams) ([]OppHit, error) {
	limit := p.Limit
	if limit <= 0 {
		limit = DefaultReverseKNNLimit
	}
	// Semantic-first defaults: kind scopes product surface; country is soft
	// (score-time GeoMatch) unless HardCountries is set.
	hardKinds := len(p.Kinds) > 0 && !p.SoftKinds
	hardCountries := p.HardCountries

	tx, err := k.knnTx(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("matching: reverse knn: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, reverseKNNCostSQL); err != nil {
		return nil, fmt.Errorf("matching: reverse knn cost: %w", err)
	}
	rows, err := tx.QueryContext(ctx, reverseKNNSQL,
		vectorLiteral(p.CandidateEmbedding), p.Since,
		hardKinds, pq.Array(textArray(p.Kinds)),
		hardCountries, pq.Array(textArray(p.Countries)),
		p.MaxDistance, limit)
	if err != nil {
		return nil, fmt.Errorf("matching: reverse knn: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]OppHit, 0, limit)
	for rows.Next() {
		var h OppHit
		if err := rows.Scan(&h.OpportunityID, &h.Distance, &h.Kind,
			&h.Country, &h.FirstSeenAt, &h.Text, &h.Title, &h.IssuingEntity, &h.Remote,
			&h.RemoteType, &h.LocationText, &h.Language); err != nil {
			return nil, fmt.Errorf("matching: reverse knn scan: %w", err)
		}
		out = append(out, h)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("matching: knn rows: %w", err)
	}
	// Iterative scans in relaxed_order return near neighbours slightly out
	// of distance order.
	sort.SliceStable(out, func(a, b int) bool { return out[a].Distance < out[b].Distance })
	return out, nil
}

const opportunityFactsSQL = `
SELECT COALESCE(title,''), COALESCE(country,''), remote,
       COALESCE(attributes->>'remote_type',''),
       concat_ws(', ', NULLIF(attributes->>'location_text',''), NULLIF(city,''), NULLIF(region,'')),
       COALESCE(attributes->>'language',''),
       left(COALESCE(attributes->>'description',''), 1500),
       COALESCE(issuing_entity,'')
FROM opportunities
WHERE canonical_id = $1
`

// OpportunityFacts reads the listing fields seeker fit rules need
// (ok=false when the listing is not in the product database).
func (k *KNN) OpportunityFacts(ctx context.Context, opportunityID string) (JobFacts, bool, error) {
	var f JobFacts
	err := k.db.QueryRowContext(ctx, opportunityFactsSQL, opportunityID).
		Scan(&f.Title, &f.Country, &f.Remote, &f.RemoteType, &f.LocationText, &f.Language, &f.Description, &f.Employer)
	if errors.Is(err, sql.ErrNoRows) {
		return JobFacts{}, false, nil
	}
	if err != nil {
		return JobFacts{}, false, fmt.Errorf("matching: opportunity facts %s: %w", opportunityID, err)
	}
	return f, true, nil
}
