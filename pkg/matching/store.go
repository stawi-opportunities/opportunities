package matching

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/lib/pq"

	"github.com/stawi-opportunities/opportunities/pkg/geocode"
)

// Store owns reads and writes against candidate_matches.
type Store struct {
	db *sql.DB
}

// NewStore wraps the given handle. The Store does not own the lifecycle
// of the handle — closing belongs to the caller.
func NewStore(db *sql.DB) *Store {
	return &Store{db: db}
}

// ErrNotFound is returned by GetByPair when no row exists.
var ErrNotFound = errors.New("matching: not found")

// upsertOneSQL is intentionally a single statement: the UNIQUE constraint
// on (candidate_id, opportunity_id) collides, and ON CONFLICT branches
// into the update. Every hit stamps last_matched_at (the free shortlist
// uses it to tell current matches from ones only an older CV produced);
// the match fields change only on a status='new' row with a strictly
// higher score (score-monotonic; terminal states are protected).
//
// RETURNING (xmax = 0) AS inserted distinguishes a fresh INSERT (xmax=0)
// from an UPDATE (xmax holds the old row's transaction ID).
// Conflict-branch conditions of upsertOneSQL. A 'retired' row is revived to
// 'new' only by a caller that passes $10 = true (live fan-out and gap-fill,
// which write a match only when it passes the current fit rules and the show
// floor) with an incoming 'new' match. Replay/refresh (RefreshMatches) never
// revives, so a retire pass is not undone in the same sweep.
const (
	raises          = `(candidate_matches.status = 'new' AND EXCLUDED.score > candidate_matches.score)`
	revives         = `(candidate_matches.status = 'retired' AND $10::boolean AND EXCLUDED.status = 'new')`
	revivesOrRaises = `(` + raises + ` OR ` + revives + `)`
)

const upsertOneSQL = `
INSERT INTO candidate_matches (
    match_id, candidate_id, opportunity_id, status,
    score, rerank_score, reranker_used,
    last_event_id, metadata
) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::jsonb)
ON CONFLICT (candidate_id, opportunity_id) DO UPDATE
   SET last_matched_at = now(),
       status        = CASE WHEN ` + revives + ` THEN 'new' ELSE candidate_matches.status END,
       score         = CASE WHEN ` + revivesOrRaises + ` THEN EXCLUDED.score ELSE candidate_matches.score END,
       rerank_score  = CASE WHEN ` + revives + ` THEN EXCLUDED.rerank_score
                            WHEN ` + raises + `
                            THEN COALESCE(EXCLUDED.rerank_score, candidate_matches.rerank_score)
                            ELSE candidate_matches.rerank_score END,
       reranker_used = CASE WHEN ` + revives + ` THEN EXCLUDED.reranker_used
                            WHEN ` + raises + `
                            THEN candidate_matches.reranker_used OR EXCLUDED.reranker_used
                            ELSE candidate_matches.reranker_used END,
       last_event_id = CASE WHEN ` + revivesOrRaises + ` THEN EXCLUDED.last_event_id ELSE candidate_matches.last_event_id END,
       metadata      = CASE WHEN ` + revives + `
                            THEN (candidate_matches.metadata - 'retired_by') || EXCLUDED.metadata || jsonb_build_object('revived',
                                 jsonb_build_object('at', to_char(now() AT TIME ZONE 'utc', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
                                                    'was_score', candidate_matches.score))
                            WHEN ` + raises + `
                            THEN candidate_matches.metadata || EXCLUDED.metadata ELSE candidate_matches.metadata END,
       updated_at    = CASE WHEN ` + revivesOrRaises + ` THEN now() ELSE candidate_matches.updated_at END
RETURNING (xmax = 0) AS inserted
`

// UpsertMatch inserts a new row, or updates an existing pair-row when:
//   - the existing status is 'new' (terminal states are protected), and
//   - the incoming score is strictly greater (score-monotonic).
//
// Returns inserted=true when a brand-new row was created, false when an
// existing row was hit (its last_matched_at is stamped either way).
// This is a best-effort telemetry signal; correctness does not depend on it.
func (s *Store) UpsertMatch(ctx context.Context, m Match) (bool, error) {
	if m.Status == "" {
		m.Status = StatusNew
	}
	md := m.Metadata
	if md == nil {
		md = map[string]any{}
	}
	var inserted bool
	err := s.db.QueryRowContext(ctx, upsertOneSQL,
		m.MatchID, m.CandidateID, m.OpportunityID,
		string(m.Status), m.Score, nullableF64(m.RerankScore),
		m.RerankerUsed, m.LastEventID, mustEncodeJSON(md), false,
	).Scan(&inserted)
	if err != nil {
		return false, fmt.Errorf("matching: upsert: %w", err)
	}
	return inserted, nil
}

var getByPairSQL = `
SELECT match_id, candidate_id, opportunity_id,
       COALESCE((SELECT o.apply_url FROM opportunities o WHERE o.canonical_id=candidate_matches.opportunity_id), ''),
       ` + ListingClosedSQL("candidate_matches.opportunity_id") + `, status,
       score, rerank_score, reranker_used,
       viewed_at, applied_at, dismissed_at,
       COALESCE(last_event_id, ''), metadata, created_at, updated_at
FROM candidate_matches
WHERE candidate_id = $1 AND opportunity_id = $2
`

// GetByPair returns the current row for (candidate_id, opportunity_id),
// or ErrNotFound.
func (s *Store) GetByPair(ctx context.Context, candidateID, opportunityID string) (*Match, error) {
	row := s.db.QueryRowContext(ctx, getByPairSQL, candidateID, opportunityID)
	return scanMatch(row.Scan)
}

// MarkApplied sets a match row to applied when the candidate records an
// application. Idempotent for already-applied rows. No-op when no match
// exists (manual apply without a prior match is still valid).
func (s *Store) MarkApplied(ctx context.Context, candidateID, opportunityID string) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE candidate_matches
   SET status = 'applied',
       applied_at = COALESCE(applied_at, now()),
       updated_at = now()
 WHERE candidate_id = $1 AND opportunity_id = $2
   AND status NOT IN ('dismissed')`,
		candidateID, opportunityID)
	if err != nil {
		return fmt.Errorf("matching: mark applied: %w", err)
	}
	return nil
}

func nullableF64(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func scanMatch(scan func(...any) error) (*Match, error) {
	var (
		m         Match
		status    string
		rerank    sql.NullFloat64
		viewedAt  sql.NullTime
		appliedAt sql.NullTime
		dismAt    sql.NullTime
		metaRaw   []byte
	)
	err := scan(
		&m.MatchID, &m.CandidateID, &m.OpportunityID, &m.ApplyURL, &m.Ended, &status,
		&m.Score, &rerank, &m.RerankerUsed,
		&viewedAt, &appliedAt, &dismAt,
		&m.LastEventID, &metaRaw, &m.CreatedAt, &m.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("matching: scan: %w", err)
	}
	m.Status = MatchStatus(status)
	if rerank.Valid {
		v := rerank.Float64
		m.RerankScore = &v
	}
	if viewedAt.Valid {
		t := viewedAt.Time
		m.ViewedAt = &t
	}
	if appliedAt.Valid {
		t := appliedAt.Time
		m.AppliedAt = &t
	}
	if dismAt.Valid {
		t := dismAt.Time
		m.DismissedAt = &t
	}
	if len(metaRaw) > 0 {
		m.Metadata = decodeJSONMap(metaRaw)
	} else {
		m.Metadata = map[string]any{}
	}
	return &m, nil
}

// UpsertMatches writes a batch via a single transaction using per-row
// upserts. Empty input is a no-op.
//
// Note: The unnest-based bulk SQL was attempted first but the pgx/stdlib
// driver does not support passing []sql.NullFloat64 as a Postgres float8[]
// array parameter, so we fall back to the tx-loop implementation which
// reuses the well-tested upsertOneSQL and enforces the same invariants.
func (s *Store) UpsertMatches(ctx context.Context, ms []Match) error {
	return s.upsertMany(ctx, ms, false)
}

// UpsertMatchesReviving is UpsertMatches for callers whose matches have
// already passed the current fit rules and show floor (live fan-out,
// gap-fill): an incoming 'new' match also revives a 'retired' row to 'new'
// (metadata.retired is kept, metadata.revived records when and the old score),
// so a candidate whose CV or preferences changed sees the listing again.
func (s *Store) UpsertMatchesReviving(ctx context.Context, ms []Match) error {
	return s.upsertMany(ctx, ms, true)
}

func (s *Store) upsertMany(ctx context.Context, ms []Match, revive bool) error {
	if len(ms) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("matching: begin bulk: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, m := range ms {
		md := m.Metadata
		if md == nil {
			md = map[string]any{}
		}
		if m.Status == "" {
			m.Status = StatusNew
		}
		if _, err := tx.ExecContext(ctx, upsertOneSQL,
			m.MatchID, m.CandidateID, m.OpportunityID,
			string(m.Status), m.Score, nullableF64(m.RerankScore),
			m.RerankerUsed, m.LastEventID, mustEncodeJSON(md), revive,
		); err != nil {
			return fmt.Errorf("matching: bulk row %s: %w", m.MatchID, err)
		}
	}
	return tx.Commit()
}

const refreshOneSQL = `
UPDATE candidate_matches
   SET last_matched_at = now(),
       score         = $7::float8,
       rerank_score  = COALESCE($3, rerank_score),
       reranker_used = reranker_used OR $4,
       last_event_id = $5,
       metadata      = metadata || $6::jsonb,
       updated_at    = now()
 WHERE candidate_id = $1 AND opportunity_id = $2
   AND status = 'new' AND $7::float8 > score
`

// RefreshMatches raises the score of existing 'new' matches (score-monotonic,
// terminal states untouched). It never inserts. Used by replayed fan-out.
func (s *Store) RefreshMatches(ctx context.Context, ms []Match) error {
	if len(ms) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("matching: begin refresh: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	for _, m := range ms {
		md := m.Metadata
		if md == nil {
			md = map[string]any{}
		}
		if _, err := tx.ExecContext(ctx, refreshOneSQL, m.CandidateID, m.OpportunityID,
			nullableF64(m.RerankScore), m.RerankerUsed, m.LastEventID, mustEncodeJSON(md), m.Score,
		); err != nil {
			return fmt.Errorf("matching: refresh %s/%s: %w", m.CandidateID, m.OpportunityID, err)
		}
	}
	return tx.Commit()
}

// ListByCandidateParams configures a paginated read.
type ListByCandidateParams struct {
	CandidateID string
	Statuses    []MatchStatus // empty defaults to [new, viewed, applying]
	Cursor      string        // opaque; returned by the previous page as NextCursor
	Limit       int           // default 50, max 200
	// OnlyOpportunities, when non-nil, limits the page to matches on these
	// opportunities (an unpaid candidate's unlocked shortlist).
	OnlyOpportunities []string
}

// ListByCandidatePage is the result envelope.
type ListByCandidatePage struct {
	Items      []Match
	NextCursor string
	HasMore    bool
}

const defaultPageLimit = 50
const maxPageLimit = 200

// ListByCandidate returns one page of matches for a candidate, ordered
// by (score DESC, created_at DESC, match_id ASC) so the ordering is
// fully deterministic and cursor-resumable. A match still to act on (new,
// viewed, applying) is left out once its listing has closed.
func (s *Store) ListByCandidate(ctx context.Context, p ListByCandidateParams) (ListByCandidatePage, error) {
	limit := p.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}

	statuses := p.Statuses
	if len(statuses) == 0 {
		statuses = []MatchStatus{StatusNew, StatusViewed, StatusApplying}
	}
	// Retired matches are never candidate-visible, whatever was asked for.
	statusStrs := make([]string, 0, len(statuses))
	for _, st := range statuses {
		if st != StatusRetired {
			statusStrs = append(statusStrs, string(st))
		}
	}

	args := []any{p.CandidateID, statusStrs}
	// A listing the candidate marked "not for me" is never listed (the
	// filter needs the candidate bound: feedback RLS).
	where := "candidate_id = $1 AND status = ANY($2)" + notForMeFilter("$1", "candidate_matches.opportunity_id") +
		" AND NOT (status IN ('new', 'viewed', 'applying') AND " + ListingClosedSQL("candidate_matches.opportunity_id") + ")"
	if p.OnlyOpportunities != nil {
		args = append(args, pq.StringArray(p.OnlyOpportunities))
		where += fmt.Sprintf(" AND opportunity_id = ANY($%d)", len(args))
	}
	if p.Cursor != "" {
		cur, err := decodeCursor(p.Cursor)
		if err != nil {
			return ListByCandidatePage{}, fmt.Errorf("matching: cursor: %w", err)
		}
		n := len(args)
		args = append(args, cur.Score, cur.CreatedAt, cur.MatchID)
		where += " AND " + afterCursorSQL("score", "created_at", "match_id",
			fmt.Sprintf("$%d", n+1), fmt.Sprintf("$%d::timestamptz", n+2), fmt.Sprintf("$%d", n+3))
	}
	args = append(args, limit+1)
	q := `
SELECT match_id, candidate_id, opportunity_id,
       COALESCE((SELECT o.apply_url FROM opportunities o WHERE o.canonical_id=candidate_matches.opportunity_id), ''),
       ` + ListingClosedSQL("candidate_matches.opportunity_id") + `, status,
       score, rerank_score, reranker_used,
       viewed_at, applied_at, dismissed_at,
       COALESCE(last_event_id, ''), metadata, created_at, updated_at
FROM candidate_matches
WHERE ` + where + `
ORDER BY score DESC, created_at DESC, match_id ASC
LIMIT $` + fmt.Sprint(len(args))

	out := make([]Match, 0, limit)
	err := inCandidateTx(ctx, s.db, p.CandidateID, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return fmt.Errorf("matching: list: %w", err)
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			m, err := scanMatch(rows.Scan)
			if err != nil {
				return err
			}
			out = append(out, *m)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("matching: list rows: %w", err)
		}
		return nil
	})
	if err != nil {
		return ListByCandidatePage{}, err
	}

	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	var nextCur string
	if hasMore {
		last := out[len(out)-1]
		nextCur = encodeCursor(pageCursor{
			Score:     last.Score,
			CreatedAt: last.CreatedAt,
			MatchID:   last.MatchID,
		})
	}
	return ListByCandidatePage{Items: out, NextCursor: nextCur, HasMore: hasMore}, nil
}

// DigestMatch is a compact row for notification emails.
type DigestMatch struct {
	MatchID       string
	OpportunityID string
	ApplyURL      string
	Score         float64
	Title         string
	Company       string
	Slug          string
}

// ListTopMatchesForDigest returns the highest-scoring non-overflow matches
// on open listings, with card fields for MatchesReadyV1.matches[].
func (s *Store) ListTopMatchesForDigest(ctx context.Context, candidateID string, limit int) ([]DigestMatch, error) {
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	q := `
SELECT m.opportunity_id,
       COALESCE(o.apply_url, ''),
       m.score,
       COALESCE(o.title, ''),
       COALESCE(o.issuing_entity, ''),
       COALESCE(o.slug, '')
FROM candidate_matches m
JOIN opportunities o ON o.canonical_id = m.opportunity_id AND ` + OpenListingSQL("o") + `
WHERE m.candidate_id = $1
  AND m.status NOT IN ('overflow', 'dismissed', 'retired')
ORDER BY m.score DESC, m.created_at DESC
LIMIT $2`
	rows, err := s.db.QueryContext(ctx, q, candidateID, limit)
	if err != nil {
		return nil, fmt.Errorf("matching: list digest matches: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]DigestMatch, 0, limit)
	for rows.Next() {
		var d DigestMatch
		if err := rows.Scan(&d.OpportunityID, &d.ApplyURL, &d.Score, &d.Title, &d.Company, &d.Slug); err != nil {
			return nil, fmt.Errorf("matching: scan digest match: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// ApplyPlanCaps updates daily/weekly caps on the match index for a plan.
// No-ops when no index row exists yet (embed will create one later).
func (s *Store) ApplyPlanCaps(ctx context.Context, candidateID string, dailyCap, weeklyCap int) error {
	_, err := s.db.ExecContext(ctx, `
UPDATE candidate_match_indexes
SET daily_cap = $2, weekly_cap = $3, updated_at = now()
WHERE candidate_id = $1`, candidateID, dailyCap, weeklyCap)
	if err != nil {
		return fmt.Errorf("matching: apply plan caps: %w", err)
	}
	return nil
}

// ReadyFilter is which new matches count as ready: those the candidate's own
// match list shows.
type ReadyFilter struct {
	// MinScore is the list's score floor (0: the default floor).
	MinScore float64
	// CurrentProfile leaves out matches found before the candidate's CV or
	// preferences last changed, as the free shortlist does.
	CurrentProfile bool
}

// SubscriptionSummary returns the two match-volume counts the
// candidate dashboard surfaces alongside subscription state:
//
//   - queued: rows still in `new` (matched but the candidate hasn't
//     viewed yet) that the match list shows: at or above ready.MinScore,
//     the listing there and open, not marked "not for me" and, with
//     ready.CurrentProfile, found since the profile last changed.
//   - deliveredThisWeek: rows created in the last seven days that
//     reached the candidate, i.e. anything that isn't still `new`
//     (viewed/applying/applied/dismissed) and isn't suppressed by
//     daily-cap (`overflow`).
//
// One round-trip — the dashboard /me/subscription handler calls this
// per request and the two scalars are tiny.
func (s *Store) SubscriptionSummary(ctx context.Context, candidateID string, ready ReadyFilter) (queued, deliveredThisWeek int, err error) {
	q := `
SELECT
  COUNT(*) FILTER (WHERE status = 'new' AND COALESCE(rerank_score, score) >= $2
    AND (NOT $3 OR last_matched_at >= COALESCE((SELECT ci.embedded_at FROM candidate_match_indexes ci
          WHERE ci.candidate_id = $1), '-infinity'))
    AND ` + ListingOpenSQL("candidate_matches.opportunity_id") +
		notForMeFilter("$1", "candidate_matches.opportunity_id") + `) AS queued,
  COUNT(*) FILTER (
    WHERE status IN ('viewed','applying','applied','dismissed')
      AND created_at > NOW() - INTERVAL '7 days'
  )                                                                                       AS delivered_this_week
FROM candidate_matches
WHERE candidate_id = $1
`
	// The not-for-me filter reads candidate_match_feedback (candidate RLS).
	if err := inCandidateTx(ctx, s.db, candidateID, true, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, q, candidateID, ShortlistFloor(ready.MinScore), ready.CurrentProfile).Scan(&queued, &deliveredThisWeek)
	}); err != nil {
		return 0, 0, fmt.Errorf("matching: subscription summary: %w", err)
	}
	return queued, deliveredThisWeek, nil
}

// CountNonOverflowThisWeek counts plan-billable matches created in the
// last 7 days (excludes overflow). Used to enforce weekly caps honestly
// across free proof (3) and Starter (5).
func (s *Store) CountNonOverflowThisWeek(ctx context.Context, candidateID string) (int, error) {
	const q = `
SELECT COUNT(*)
FROM candidate_matches
WHERE candidate_id = $1
  AND status NOT IN ('overflow', 'retired')
  AND created_at > NOW() - INTERVAL '7 days'
`
	var n int
	if err := s.db.QueryRowContext(ctx, q, candidateID).Scan(&n); err != nil {
		return 0, fmt.Errorf("matching: count week matches: %w", err)
	}
	return n, nil
}

type pageCursor struct {
	Score     float64   `json:"s"`
	CreatedAt time.Time `json:"c"`
	MatchID   string    `json:"m"`
}

// afterCursorSQL is "this row comes after the cursor" in the order score
// DESC, created_at DESC, id ASC. Matches written together share created_at,
// and a list without scores shares 0, so ids break ties their own way round.
func afterCursorSQL(scoreCol, createdCol, idCol, score, created, id string) string {
	return "(" + scoreCol + " < " + score + " OR (" + scoreCol + " = " + score + " AND (" +
		createdCol + " < " + created + " OR (" + createdCol + " = " + created + " AND " + idCol + " > " + id + "))))"
}

func encodeCursor(c pageCursor) string {
	b := mustEncodeJSON(c)
	return base64.URLEncoding.EncodeToString(b)
}

func decodeCursor(s string) (pageCursor, error) {
	raw, err := base64.URLEncoding.DecodeString(s)
	if err != nil {
		return pageCursor{}, err
	}
	var c pageCursor
	if err := json.Unmarshal(raw, &c); err != nil {
		return pageCursor{}, err
	}
	if c.MatchID == "" || c.CreatedAt.IsZero() {
		return pageCursor{}, fmt.Errorf("matching: cursor: missing required fields")
	}
	return c, nil
}

// mustEncodeJSON marshals v to JSON bytes. Panics on failure — the metadata
// map is built from typed Go values so failure here is a programmer error,
// not a runtime concern.
func mustEncodeJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic("matching: metadata not JSON-encodable: " + err.Error())
	}
	return b
}

// FeedFilter is the dashboard's filter chip — drives which join the
// /me/opportunities query uses as its base set.
type FeedFilter string

const (
	FilterAll     FeedFilter = "all"
	FilterMatches FeedFilter = "matches"
	FilterStarred FeedFilter = "starred"
	FilterApplied FeedFilter = "applied"
)

// ApplicationSummary is the slice of `applications` the dashboard renders
// next to each opportunity. Status uses the pkg/applications state-machine
// values directly. Method is pulled from the
// applications.metadata JSONB at `metadata->>'method'`; "manual" is
// the default when absent (the field was added later than the table).
type ApplicationSummary struct {
	Status      string
	AppliedAt   time.Time // submitted_at if non-null, else created_at
	LastEventAt time.Time // applications.updated_at
	Method      string    // metadata->>'method', or "manual"
	// Stage is the seeker's own record of where it stands
	// (applications.seeker_stage; empty when never moved).
	Stage string
	// Channel is how the seeker applied (online, phone, in_person) or empty.
	Channel string
}

// OpportunityFeedItem is one row of the unified opportunities feed.
// Score is only meaningful when the opportunity has a match row;
// the handler omits it when Score is the zero value.
// Card fields (slug/title/…) come from the opportunities join so the SPA
// does not need a second public-API lookup by slug.
type OpportunityFeedItem struct {
	// MatchID is set when the row comes from (or joins) candidate_matches.
	// Empty for pure saved/applied rows with no match. Used for dismiss.
	MatchID       string
	OpportunityID string
	ApplyURL      string
	Score         float64
	Starred       bool
	Application   *ApplicationSummary
	CreatedAt     time.Time
	Slug          string
	Title         string
	Kind          string
	IssuingEntity string
	Country       string
	Region        string
	City          string
	Remote        bool
	PostedAt      *time.Time
	Deadline      *time.Time
	AmountMin     *float64
	AmountMax     *float64
	Currency      string
	HasHowToApply bool
	// Reason is the match's one-line "why this matches"
	// (candidate_matches.metadata.fit.why, else the explanation summary,
	// else the explicit generic fallback); empty only on a non-match row.
	Reason string
	// FitExplanation is the structured qualification explanation persisted
	// with the match (candidate_matches.metadata.fit.explanation) and
	// resolved with the feed's why-now reason.
	FitExplanation *FitExplanation
	// Ended: the listing has closed. Only a saved or applied row can be.
	Ended bool
	// activeRecommendation marks the candidate's pending recommendation.
	activeRecommendation bool
}

// ListOpportunitiesParams configures the unified opportunities feed query.
type ListOpportunitiesParams struct {
	CandidateID string
	Filter      FeedFilter
	Cursor      string
	Limit       int
	// MinScore floors FilterMatches rows (effective score). 0 → 0.70 for matches.
	// Ignored for starred/applied/all (those surfaces are not score-first shortlists).
	MinScore float64
	// Free, for an unpaid candidate, serves matches only on the Unlocked
	// opportunities: other matches are left out, a saved or applied row
	// loses its link to them, and scores are 0 outside FilterMatches so the
	// cursor carries no fit score.
	Free     bool
	Unlocked []string
}

// ListOpportunitiesPage is the result envelope for the unified feed.
type ListOpportunitiesPage struct {
	Items      []OpportunityFeedItem
	NextCursor string
	HasMore    bool
}

// ListOpportunitiesForCandidate is the dashboard's main feed query.
// One round-trip; joins candidate_matches, candidate_saved_jobs, and
// applications (all in the shared candidates database). The filter
// determines the base set:
//
//	FilterAll      — union of matches (excluding overflow) ∪ starred ∪ applied
//	FilterMatches  — active matches only (not overflow/dismissed), score≥MinScore,
//	                 ranked by COALESCE(rerank_score,score) DESC
//	FilterStarred  — starred only; annotated with score (if matched) + application
//	FilterApplied  — applied only; annotated with score + starred
//
// A match is listed only while its listing is open. A listing the candidate
// saved or applied to stays after it closes, marked Ended.
//
// Pagination via pageCursor (score-desc, created-at-desc, opportunity-id-asc)
// so ordering is fully deterministic and cursor-resumable. Prefer partial
// index candidate_matches_active_score_idx for FilterMatches.
func (s *Store) ListOpportunitiesForCandidate(ctx context.Context, p ListOpportunitiesParams) (ListOpportunitiesPage, error) {
	limit := p.Limit
	if limit <= 0 {
		limit = defaultPageLimit
	}
	if limit > maxPageLimit {
		limit = maxPageLimit
	}

	// Active matches exclude overflow (cap) and dismissed (user hide).
	const matchActive = `status NOT IN ('overflow','dismissed','retired')`
	// Effective fit score prefers cross-encoder rerank when present.
	const effScore = `COALESCE(rerank_score, score)`
	// An external application is only in the applied feed once the candidate
	// confirmed submission (or it is a legacy submitted row).
	const confirmedApplication = `(a.source <> 'external' OR a.submission_confirmed_at IS NOT NULL OR a.submitted_at IS NOT NULL OR a.status NOT IN ('new','applying'))`

	minScore := p.MinScore
	if p.Filter == FilterMatches && minScore <= 0 {
		minScore = DefaultFreeShortlistMinScore
	}

	var baseCTE string
	args := []any{p.CandidateID}
	bind := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	// Free tier: matches only on the unlocked opportunities, and no scores
	// outside the matches shortlist.
	onlyUnlocked, onlyUnlockedM, rowScore := "", "", effScore
	if p.Free {
		ph := bind(pq.StringArray(p.Unlocked))
		onlyUnlocked = " AND opportunity_id = ANY(" + ph + ")"
		onlyUnlockedM = " AND m.opportunity_id = ANY(" + ph + ")"
		if p.Filter != FilterMatches {
			rowScore = "0"
		}
	}
	mScore := "COALESCE(m.rerank_score, m.score, 0)"
	if rowScore == "0" {
		mScore = "0"
	}
	switch p.Filter {
	case FilterMatches:
		baseCTE = `
WITH base AS (
  SELECT match_id, opportunity_id, ` + rowScore + ` AS score, created_at
  FROM candidate_matches
  WHERE candidate_id = $1
    AND ` + matchActive + onlyUnlocked + notForMeFilter("$1", "candidate_matches.opportunity_id") + `
    AND ` + effScore + ` >= ` + bind(minScore) + `
)`
	case FilterStarred:
		baseCTE = `
WITH base AS (
  SELECT m.match_id, s.opportunity_id, ` + mScore + ` AS score, s.created_at
  FROM candidate_saved_jobs s
  LEFT JOIN candidate_matches m
    ON m.candidate_id = s.candidate_id AND m.opportunity_id = s.opportunity_id AND m.` + matchActive + onlyUnlockedM + `
  WHERE s.candidate_id = $1
)`
	case FilterApplied:
		baseCTE = `
WITH base AS (
  SELECT m.match_id, a.opportunity_id, ` + mScore + ` AS score, COALESCE(a.submitted_at, a.created_at) AS created_at
  FROM applications a
  LEFT JOIN candidate_matches m
    ON m.candidate_id = a.candidate_id AND m.opportunity_id = a.opportunity_id AND m.` + matchActive + onlyUnlockedM + `
  WHERE a.candidate_id = $1 AND ` + confirmedApplication + `
)`
	default: // FilterAll
		baseCTE = `
WITH base AS (
  SELECT DISTINCT ON (opportunity_id) match_id, opportunity_id, score, created_at
  FROM (
    SELECT match_id, opportunity_id, ` + rowScore + ` AS score, created_at FROM candidate_matches
      WHERE candidate_id = $1 AND ` + matchActive + onlyUnlocked + notForMeFilter("$1", "candidate_matches.opportunity_id") + `
    UNION ALL
    SELECT m.match_id, s.opportunity_id, 0 AS score, s.created_at
      FROM candidate_saved_jobs s
      LEFT JOIN candidate_matches m
        ON m.candidate_id = s.candidate_id AND m.opportunity_id = s.opportunity_id AND m.` + matchActive + onlyUnlockedM + `
      WHERE s.candidate_id = $1
    UNION ALL
    SELECT m.match_id, a.opportunity_id, 0 AS score, COALESCE(a.submitted_at, a.created_at) AS created_at
      FROM applications a
      LEFT JOIN candidate_matches m
        ON m.candidate_id = a.candidate_id AND m.opportunity_id = a.opportunity_id AND m.` + matchActive + onlyUnlockedM + `
      WHERE a.candidate_id = $1 AND ` + confirmedApplication + `
  ) combined
  ORDER BY opportunity_id, score DESC, match_id ASC NULLS LAST
)`
	}

	// What each list keeps, decided in SQL so pages are full and the cursor
	// agrees with what is shown.
	listed := OpenListingSQL("o")
	switch p.Filter {
	case FilterMatches:
	case FilterStarred, FilterApplied:
		listed = KeepableSQL("o")
	default: // FilterAll
		listed = "(" + listed + " OR ((s.opportunity_id IS NOT NULL OR a.opportunity_id IS NOT NULL) AND " + KeepableSQL("o") + "))"
	}

	cursorWhere := ""
	if p.Cursor != "" {
		cur, err := decodeCursor(p.Cursor)
		if err != nil {
			return ListOpportunitiesPage{}, fmt.Errorf("matching: cursor: %w", err)
		}
		cursorWhere = " AND " + afterCursorSQL("b.score", "b.created_at", "b.opportunity_id",
			bind(cur.Score), bind(cur.CreatedAt)+"::timestamptz", bind(cur.MatchID))
	}
	args = append(args, limit+1)

	q := baseCTE + `
SELECT b.match_id, b.opportunity_id, b.score, b.created_at,
       COALESCE(o.apply_url, ''),
       (s.opportunity_id IS NOT NULL) AS starred,
       a.status, COALESCE(a.submitted_at, a.created_at) AS applied_at, a.updated_at,
       a.metadata->>'method' AS method,
       COALESCE(a.seeker_stage, ''), COALESCE(a.channel, ''),
       COALESCE(o.slug, ''), COALESCE(o.title, ''), COALESCE(o.kind, 'job'),
       COALESCE(o.issuing_entity, ''),
       COALESCE(o.country, ''), COALESCE(o.region, ''), COALESCE(o.city, ''),
       COALESCE(o.remote, false),
       o.posted_at, o.deadline, o.amount_min, o.amount_max, COALESCE(o.currency, ''),
       (COALESCE(o.how_to_apply, '') <> '') AS has_how_to_apply,
       COALESCE(cm.metadata->'fit'->>'why', '') AS reason,
       NOT ` + OpenListingSQL("o") + ` AS ended,
       EXISTS (
         SELECT 1 FROM candidate_recommendations r
          WHERE r.candidate_id = $1 AND r.status = 'pending'
            AND (r.match_id = b.match_id OR r.opportunity_id = b.opportunity_id)
       ) AS active_recommendation,
       COALESCE(cm.metadata->'fit'->'explanation', '{}'::jsonb) AS fit_explanation
FROM base b
JOIN opportunities o ON o.canonical_id = b.opportunity_id
LEFT JOIN candidate_saved_jobs s
  ON s.candidate_id = $1 AND s.opportunity_id = b.opportunity_id
LEFT JOIN applications a
  ON a.candidate_id = $1 AND a.opportunity_id = b.opportunity_id AND ` + confirmedApplication + `
LEFT JOIN candidate_matches cm ON cm.match_id = b.match_id
WHERE ` + listed + cursorWhere + `
ORDER BY b.score DESC, b.created_at DESC, b.opportunity_id ASC
LIMIT $` + fmt.Sprint(len(args))

	// The not-for-me filter reads candidate_match_feedback, whose policy
	// needs the candidate bound to the transaction.
	out := make([]OpportunityFeedItem, 0, limit)
	err := inCandidateTx(ctx, s.db, p.CandidateID, true, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, q, args...)
		if err != nil {
			return fmt.Errorf("matching: list opportunities: %w", err)
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			var (
				item        OpportunityFeedItem
				matchID     sql.NullString
				appStatus   sql.NullString
				appAt       sql.NullTime
				appUpdated  sql.NullTime
				appMethod   sql.NullString
				appStage    string
				appChannel  string
				postedAt    sql.NullTime
				deadline    sql.NullTime
				amtMin      sql.NullFloat64
				amtMax      sql.NullFloat64
				activeRec   bool
				explanation []byte
			)
			if err := rows.Scan(
				&matchID, &item.OpportunityID, &item.Score, &item.CreatedAt, &item.ApplyURL,
				&item.Starred, &appStatus, &appAt, &appUpdated, &appMethod, &appStage, &appChannel,
				&item.Slug, &item.Title, &item.Kind, &item.IssuingEntity,
				&item.Country, &item.Region, &item.City, &item.Remote,
				&postedAt, &deadline, &amtMin, &amtMax, &item.Currency, &item.HasHowToApply, &item.Reason, &item.Ended,
				&activeRec, &explanation,
			); err != nil {
				return fmt.Errorf("matching: scan opportunity feed: %w", err)
			}
			item.activeRecommendation = activeRec
			if exp := DecodeFitExplanation(explanation); exp != nil {
				exp.WhyNow = FitWhyNowFor(p.Filter, activeRec)
				item.FitExplanation = exp
			}
			// Display form: a subdivision name, never a bucket or a bare code.
			item.Region = geocode.RegionName(item.Country, item.City, item.Region)
			if matchID.Valid {
				item.MatchID = matchID.String
				// Every visible match carries a grounded reason, even an
				// older row persisted without fit metadata.
				item.Reason = MatchReason(item.Reason, item.FitExplanation)
			}
			if postedAt.Valid {
				t := postedAt.Time
				item.PostedAt = &t
			}
			if deadline.Valid {
				t := deadline.Time
				item.Deadline = &t
			}
			if amtMin.Valid {
				v := amtMin.Float64
				item.AmountMin = &v
			}
			if amtMax.Valid {
				v := amtMax.Float64
				item.AmountMax = &v
			}
			if appStatus.Valid {
				method := "manual"
				if appMethod.Valid && appMethod.String != "" {
					method = appMethod.String
				}
				item.Application = &ApplicationSummary{
					Status:      appStatus.String,
					AppliedAt:   appAt.Time,
					LastEventAt: appUpdated.Time,
					Method:      method,
					Stage:       appStage,
					Channel:     appChannel,
				}
			}
			out = append(out, item)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("matching: list opportunities rows: %w", err)
		}
		return nil
	})
	if err != nil {
		return ListOpportunitiesPage{}, err
	}

	hasMore := len(out) > limit
	if hasMore {
		out = out[:limit]
	}
	var nextCur string
	if hasMore {
		last := out[len(out)-1]
		nextCur = encodeCursor(pageCursor{
			Score:     last.Score,
			CreatedAt: last.CreatedAt,
			MatchID:   last.OpportunityID,
		})
	}
	return ListOpportunitiesPage{Items: out, NextCursor: nextCur, HasMore: hasMore}, nil
}

func decodeJSONMap(raw []byte) map[string]any {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return map[string]any{}
	}
	return m
}
