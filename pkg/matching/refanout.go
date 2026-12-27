package matching

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// RefanOutFilter selects the live listings to re-fan-out, in canonical_id order.
type RefanOutFilter struct {
	// Kind limits to one opportunity kind ("" = all).
	Kind string
	// PostedSince / SeenSince, when non-nil, keep listings posted / last
	// observed at or after the instant.
	PostedSince *time.Time
	SeenSince   *time.Time
	// AfterID is the keyset cursor: only canonical_id > AfterID.
	AfterID string
	// SkipEmbedding leaves Embedding empty (the page is only used for ids).
	SkipEmbedding bool
	// Limit bounds the page (callers clamp it; <=0 means 100).
	Limit int
}

// RefanOutRow is one live, embedded listing with what the fan-out event needs.
type RefanOutRow struct {
	OpportunityID string
	Title         string
	IssuingEntity string
	Description   string
	Kind          string
	Country       string
	AmountMax     *float64
	PostedAt      *time.Time
	Embedding     []float32
}

// Live means active, visible, embedded and not past its deadline
// (domain.DeadlineOpenSQL): the listings reverse KNN can recommend, which are
// those on the public board that have an embedding.
var refanOutSQL = `
SELECT canonical_id, COALESCE(title,''), COALESCE(issuing_entity,''), COALESCE(description,''),
       kind, COALESCE(country,''), amount_max, posted_at,
       CASE WHEN $6::boolean THEN '[]' ELSE embedding::text END
FROM opportunities
WHERE status = 'active'
  AND hidden = false
  AND embedding IS NOT NULL
  AND ` + domain.DeadlineOpenSQL("deadline") + `
  AND canonical_id > $1
  AND ($2 = '' OR kind = $2)
  AND ($3::timestamptz IS NULL OR posted_at >= $3)
  AND ($4::timestamptz IS NULL OR last_seen_at >= $4)
ORDER BY canonical_id
LIMIT $5
`

// ListLiveForRefanOut returns one keyset page of live embedded listings.
func (k *KNN) ListLiveForRefanOut(ctx context.Context, f RefanOutFilter) ([]RefanOutRow, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}
	rows, err := k.db.QueryContext(ctx, refanOutSQL, f.AfterID, f.Kind, f.PostedSince, f.SeenSince, limit, f.SkipEmbedding)
	if err != nil {
		return nil, fmt.Errorf("matching: list live for refanout: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []RefanOutRow
	for rows.Next() {
		var r RefanOutRow
		var vec string
		if err := rows.Scan(&r.OpportunityID, &r.Title, &r.IssuingEntity, &r.Description,
			&r.Kind, &r.Country, &r.AmountMax, &r.PostedAt, &vec); err != nil {
			return nil, fmt.Errorf("matching: scan refanout row: %w", err)
		}
		if r.Embedding, err = parseVector(vec); err != nil {
			return nil, fmt.Errorf("matching: refanout embedding of %s: %w", r.OpportunityID, err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// parseVector decodes pgvector's text form "[0.1,0.2,...]".
func parseVector(s string) ([]float32, error) {
	s = strings.TrimSpace(s)
	if len(s) < 2 || s[0] != '[' || s[len(s)-1] != ']' {
		return nil, fmt.Errorf("malformed vector %q", truncate(s, 20))
	}
	body := s[1 : len(s)-1]
	if body == "" {
		return nil, nil
	}
	parts := strings.Split(body, ",")
	out := make([]float32, len(parts))
	for i, p := range parts {
		f, err := strconv.ParseFloat(strings.TrimSpace(p), 32)
		if err != nil {
			return nil, fmt.Errorf("vector element %d: %w", i, err)
		}
		out[i] = float32(f)
	}
	return out, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
