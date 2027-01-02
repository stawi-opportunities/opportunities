package matching

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// CandidateIndex is the denormalized row stored in candidate_match_indexes.
// The fan-out worker reads this to decide which opportunities to send to a
// given candidate.
type CandidateIndex struct {
	CandidateID    string
	Embedding      []float32
	MinScore       float64
	DailyCap       int
	WeeklyCap      int
	Kinds          []string
	Countries      []string
	SalaryFloorUSD *int
	RemoteOnly     bool
	// RerankText is short persona text for Path A cross-encoder stage-2.
	// Non-empty also marks the row as persona-owned for dual-writer protection.
	RerankText string
	Enabled    bool
	UpdatedAt  time.Time
	// EmbeddingVersion is how Embedding was built (CandidateEmbedVersion now).
	EmbeddingVersion int
}

// IndexStore persists and retrieves CandidateIndex rows.
type IndexStore struct {
	db *sql.DB
}

// NewIndexStore constructs an IndexStore backed by db.
func NewIndexStore(db *sql.DB) *IndexStore { return &IndexStore{db: db} }

// CandidatePlanID returns the plan_id on candidate_profiles for entitlement
// mapping. Empty string when the row is missing (caller uses defaults).
func (s *IndexStore) CandidatePlanID(ctx context.Context, candidateID string) (string, error) {
	plan, _, err := s.CandidatePlanAndSubscription(ctx, candidateID)
	return plan, err
}

// CandidatePlanAndSubscription returns plan_id and subscription for cap honesty.
// Free/cancelled/empty subscription → free-proof entitlements regardless of plan_id.
func (s *IndexStore) CandidatePlanAndSubscription(ctx context.Context, candidateID string) (planID, subscription string, err error) {
	if s == nil || s.db == nil {
		return "", "", nil
	}
	err = s.db.QueryRowContext(ctx,
		`SELECT COALESCE(plan_id, ''), COALESCE(subscription, '') FROM candidate_profiles WHERE `+domain.CandidateKeyWhere+` `+domain.CandidateKeyPick,
		candidateID,
	).Scan(&planID, &subscription)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	return planID, subscription, nil
}

const upsertIndexSQL = `
INSERT INTO candidate_match_indexes
    (candidate_id, embedding, min_score, daily_cap, weekly_cap,
     kinds, countries, salary_floor_usd, remote_only, rerank_text, enabled, embedding_version, updated_at)
VALUES ($1, $2::vector, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, now())
ON CONFLICT (candidate_id) DO UPDATE
   SET embedded_at      = CASE
                            WHEN candidate_match_indexes.embedding IS DISTINCT FROM EXCLUDED.embedding
                              OR candidate_match_indexes.kinds IS DISTINCT FROM EXCLUDED.kinds
                              OR candidate_match_indexes.countries IS DISTINCT FROM EXCLUDED.countries
                              OR candidate_match_indexes.salary_floor_usd IS DISTINCT FROM EXCLUDED.salary_floor_usd
                              OR candidate_match_indexes.remote_only IS DISTINCT FROM EXCLUDED.remote_only
                            THEN now()
                            ELSE candidate_match_indexes.embedded_at
                          END,
       embedding        = EXCLUDED.embedding,
       min_score        = EXCLUDED.min_score,
       daily_cap        = EXCLUDED.daily_cap,
       weekly_cap       = EXCLUDED.weekly_cap,
       kinds            = EXCLUDED.kinds,
       countries        = EXCLUDED.countries,
       salary_floor_usd = EXCLUDED.salary_floor_usd,
       remote_only      = EXCLUDED.remote_only,
       rerank_text      = CASE
                            WHEN EXCLUDED.rerank_text <> '' THEN EXCLUDED.rerank_text
                            ELSE candidate_match_indexes.rerank_text
                          END,
       enabled          = EXCLUDED.enabled,
       embedding_version = EXCLUDED.embedding_version,
       updated_at       = now()
`

// Upsert inserts or fully replaces the CandidateIndex for ci.CandidateID.
// Replacing the embedding or the filters (a new CV or new preferences)
// stamps embedded_at; the first insert leaves it NULL, so a first-time
// candidate's earlier matches all count.
func (s *IndexStore) Upsert(ctx context.Context, ci CandidateIndex) error {
	var floor any
	if ci.SalaryFloorUSD != nil {
		floor = *ci.SalaryFloorUSD
	}
	_, err := s.db.ExecContext(ctx, upsertIndexSQL,
		ci.CandidateID, vectorLiteral(ci.Embedding),
		ci.MinScore, ci.DailyCap, ci.WeeklyCap,
		pq.Array(kindsOrDefault(ci.Kinds)), pq.Array(textArray(ci.Countries)),
		floor, ci.RemoteOnly, ci.RerankText, ci.Enabled, ci.EmbeddingVersion,
	)
	if err != nil {
		return fmt.Errorf("matching: index upsert: %w", err)
	}
	return nil
}

// CandidateEmbedVersion is how seeker vectors are built now: the Qwen3
// query instruction over the seeker's match query (SeekerQueryInstruction).
// 0 is the E5 "query:" era.
const CandidateEmbedVersion = 2

// EmbedVersionPersonaQueued marks a persona-owned stale vector handed to
// the placement re-embed outbox: the persona rebuild writes the current
// version; until then the candidate re-embed loop leaves it alone.
const EmbedVersionPersonaQueued = -2

// StaleCandidateVector is one claimed vector that predates
// CandidateEmbedVersion.
type StaleCandidateVector struct {
	CandidateID string
	// PersonaOwned: the vector was built from the placement persona
	// (rerank_text set), so it must be rebuilt from the persona, not the
	// seeker's CV fields.
	PersonaOwned bool
}

// ClaimStaleCandidateVectors leases up to limit enabled candidates whose
// vector predates CandidateEmbedVersion (rows marked unbuildable or queued
// excluded) for lease. Each row is claimed with a conditional update on its
// current lease and version, so concurrent replicas claim disjoint rows and
// no row is claimed again until its lease lapses (a crashed replica, an
// aborted tick frees the row).
func (s *IndexStore) ClaimStaleCandidateVectors(ctx context.Context, limit int, lease time.Duration) ([]StaleCandidateVector, error) {
	if limit <= 0 {
		return nil, nil
	}
	out := make([]StaleCandidateVector, 0, limit)
	after := ""
	for len(out) < limit {
		rows, err := s.db.QueryContext(ctx, `SELECT candidate_id
			FROM candidate_match_indexes
			WHERE enabled AND embedding_version >= 0 AND embedding_version < $1
			  AND (reembed_leased_until IS NULL OR reembed_leased_until < now())
			  AND ($2 = '' OR candidate_id > $2)
			ORDER BY candidate_id
			LIMIT $3`, CandidateEmbedVersion, after, limit-len(out))
		if err != nil {
			return nil, fmt.Errorf("matching: claim stale candidate vectors: %w", err)
		}
		type candidateRow struct {
			id string
		}
		var batch []candidateRow
		for rows.Next() {
			var c candidateRow
			if err := rows.Scan(&c.id); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("matching: stale candidate vectors scan: %w", err)
			}
			batch = append(batch, c)
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("matching: claim stale candidate vectors: %w", err)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("matching: claim stale candidate vectors: %w", err)
		}
		if len(batch) == 0 {
			break
		}
		remaining := limit - len(out)
		for _, c := range batch {
			after = c.id
			if len(out) >= limit {
				break
			}
			var claimed bool
			err := s.db.QueryRowContext(ctx, `UPDATE candidate_match_indexes c
				SET reembed_leased_until = now() + make_interval(secs => $2)
				WHERE c.candidate_id = $1
				  AND c.enabled AND c.embedding_version >= 0 AND c.embedding_version < $3
				  AND (c.reembed_leased_until IS NULL OR c.reembed_leased_until < now())
				RETURNING c.rerank_text <> ''`, c.id, lease.Seconds(), CandidateEmbedVersion).Scan(&claimed)
			if errors.Is(err, sql.ErrNoRows) {
				continue // another replica claimed it or it changed
			}
			if err != nil {
				return nil, fmt.Errorf("matching: claim stale candidate vector %s: %w", c.id, err)
			}
			out = append(out, StaleCandidateVector{CandidateID: c.id, PersonaOwned: claimed})
		}
		if len(batch) < remaining {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CandidateID < out[j].CandidateID })
	return out, nil
}

// MarkCandidateVectorPersonaQueued records that a stale persona-owned vector
// was queued for a persona rebuild (EmbedVersionPersonaQueued).
func (s *IndexStore) MarkCandidateVectorPersonaQueued(ctx context.Context, candidateID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE candidate_match_indexes SET embedding_version = $2, reembed_leased_until = NULL
		WHERE candidate_id = $1 AND embedding_version >= 0 AND embedding_version < $3`,
		candidateID, EmbedVersionPersonaQueued, CandidateEmbedVersion)
	if err != nil {
		return fmt.Errorf("matching: mark candidate vector queued %s: %w", candidateID, err)
	}
	return nil
}

// SetCandidateVector replaces a stale candidate vector in the current format.
// embedded_at is left alone: the profile did not change, only how it is
// embedded, so the candidate's current matches stay current.
func (s *IndexStore) SetCandidateVector(ctx context.Context, candidateID string, vec []float32) error {
	_, err := s.db.ExecContext(ctx, `UPDATE candidate_match_indexes
		SET embedding = $2::vector, embedding_version = $3, reembed_leased_until = NULL, updated_at = now()
		WHERE candidate_id = $1 AND embedding_version >= 0 AND embedding_version < $3`, candidateID, vectorLiteral(vec), CandidateEmbedVersion)
	if err != nil {
		return fmt.Errorf("matching: set candidate vector %s: %w", candidateID, err)
	}
	return nil
}

// MarkCandidateVectorUnbuildable records that a stale vector has no seeker
// profile to rebuild it from (the next refresh or CV upload rebuilds it).
func (s *IndexStore) MarkCandidateVectorUnbuildable(ctx context.Context, candidateID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE candidate_match_indexes SET embedding_version = -1, reembed_leased_until = NULL
		WHERE candidate_id = $1 AND embedding_version >= 0 AND embedding_version < $2`, candidateID, CandidateEmbedVersion)
	if err != nil {
		return fmt.Errorf("matching: mark candidate vector %s: %w", candidateID, err)
	}
	return nil
}

const getIndexSQL = `
SELECT candidate_id, embedding::text, min_score, daily_cap, weekly_cap,
       kinds, countries, salary_floor_usd, remote_only,
       COALESCE(rerank_text, ''), enabled, updated_at, embedding_version
FROM candidate_match_indexes
WHERE candidate_id = $1
`

// IndexFilters are preference filters applied without replacing the embedding.
type IndexFilters struct {
	Countries      []string
	Kinds          []string
	SalaryFloorUSD *int
	RemoteOnly     bool
}

// UpsertFilters updates countries/kinds/salary filters when an index row
// already exists (embedding is NOT NULL so we cannot create a filter-only row).
func (s *IndexStore) UpsertFilters(ctx context.Context, candidateID string, f IndexFilters) error {
	if s == nil || s.db == nil || candidateID == "" {
		return nil
	}
	var floor any
	if f.SalaryFloorUSD != nil {
		floor = *f.SalaryFloorUSD
	}
	kinds := kindsOrDefault(f.Kinds)
	res, err := s.db.ExecContext(ctx, `
UPDATE candidate_match_indexes SET
    embedded_at = CASE
                    WHEN kinds IS DISTINCT FROM $2::text[]
                      OR countries IS DISTINCT FROM $3::text[]
                      OR salary_floor_usd IS DISTINCT FROM COALESCE($4::bigint, salary_floor_usd)
                      OR remote_only IS DISTINCT FROM $5
                    THEN now() ELSE embedded_at
                  END,
    kinds = $2,
    countries = $3,
    salary_floor_usd = COALESCE($4, salary_floor_usd),
    remote_only = $5,
    updated_at = now()
WHERE candidate_id = $1
`, candidateID, pq.Array(kinds), pq.Array(textArray(f.Countries)), floor, f.RemoteOnly)
	if err != nil {
		return fmt.Errorf("matching: index filter upsert: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Get returns the CandidateIndex for candidateID, or ErrNotFound if absent.
func (s *IndexStore) Get(ctx context.Context, candidateID string) (*CandidateIndex, error) {
	row := s.db.QueryRowContext(ctx, getIndexSQL, candidateID)
	var (
		ci        CandidateIndex
		embText   string
		kinds     pq.StringArray
		countries pq.StringArray
		floor     sql.NullInt64
	)
	err := row.Scan(
		&ci.CandidateID, &embText, &ci.MinScore, &ci.DailyCap, &ci.WeeklyCap,
		&kinds, &countries, &floor, &ci.RemoteOnly, &ci.RerankText, &ci.Enabled, &ci.UpdatedAt, &ci.EmbeddingVersion,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("matching: index get: %w", err)
	}
	ci.Embedding = parseVectorLiteral(embText)
	ci.Kinds = []string(kinds)
	ci.Countries = []string(countries)
	if floor.Valid {
		v := int(floor.Int64)
		ci.SalaryFloorUSD = &v
	}
	return &ci, nil
}

// vectorLiteral renders []float32 as pgvector's textual form "[a,b,c]".
func vectorLiteral(v []float32) string {
	if len(v) == 0 {
		return "[]"
	}
	var b strings.Builder
	b.WriteByte('[')
	for i, f := range v {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatFloat(float64(f), 'g', -1, 32))
	}
	b.WriteByte(']')
	return b.String()
}

// parseVectorLiteral converts pgvector textual form "[a,b,c]" to []float32.
// Parsing errors are silent — bad input yields nil, matching the package's
// soft-fail pattern.
func parseVectorLiteral(s string) []float32 {
	s = strings.TrimPrefix(s, "[")
	s = strings.TrimSuffix(s, "]")
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]float32, len(parts))
	for i, p := range parts {
		f, _ := strconv.ParseFloat(strings.TrimSpace(p), 32)
		out[i] = float32(f)
	}
	return out
}

// ParseVectorLiteral exports the textual-vector parser for callers that read
// pgvector columns directly. Errors are silent — bad input yields a nil slice.
func ParseVectorLiteral(s string) []float32 { return parseVectorLiteral(s) }

// textArray returns xs with blank entries dropped, never nil. pq.Array(nil)
// binds SQL NULL, which the NOT NULL text[] columns reject and which makes
// cardinality() NULL instead of 0 in filters; an empty array is the stored
// form of "no preference" (any country / any value).
func textArray(xs []string) []string {
	out := make([]string, 0, len(xs))
	for _, x := range xs {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// kindsOrDefault returns the candidate's kinds, or the column default
// {job} when none are set.
func kindsOrDefault(kinds []string) []string {
	if k := textArray(kinds); len(k) > 0 {
		return k
	}
	return []string{"job"}
}
