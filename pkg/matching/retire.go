package matching

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/lib/pq"
)

// RetireRuleVersion names the seeker fit rule set a retirement was judged
// under. Bump it when fit.go's rules or calibration change, so
// metadata.retired.rule says which rules retired a match.
const RetireRuleVersion = "fit-2026-11"

// RetireFacts reads the listing facts the fit rules need (*KNN).
type RetireFacts interface {
	OpportunityFacts(ctx context.Context, opportunityID string) (JobFacts, bool, error)
}

// Retirer hides existing 'new' matches whose candidate no longer fits the
// listing under the current fit rules (the same Fit path live fan-out uses).
// It never inserts a match, never touches a row a candidate acted on, never
// retires a candidate whose seeker profile is unknown, and writes no events.
type Retirer struct {
	DB      *sql.DB
	Facts   RetireFacts
	Seekers SeekerLookup
	Titles  TitleSimilarity
	// Fit optional calibration; nil uses DefaultFitCalibration.
	Fit *FitCalibration
	Now func() time.Time
}

// RetireOptions bounds one listing's pass.
type RetireOptions struct {
	// DryRun counts what would be retired and writes nothing.
	DryRun bool
	// Max is the retirement budget left for this call; the pass stops (and
	// reports CapHit) once it would be exceeded.
	Max int
}

// RetireResult summarises one listing.
type RetireResult struct {
	// Evaluated is the number of 'new', untouched matches considered.
	Evaluated int
	// Retired (or WouldRetire for a dry run) counts matches hidden.
	Retired     int
	WouldRetire int
	// CapHit is true when more matches were eligible than Max allowed; the
	// listing is then not fully processed and must be re-run.
	CapHit bool
	// Skipped names why the listing was not evaluated ("" when it was):
	// "no_facts" (listing facts unavailable, so fit rules cannot run) or
	// "no_seekers" (profiles unavailable).
	Skipped string
}

const retireCandidatesSQL = `
SELECT m.match_id, m.candidate_id, m.score, ci.embedding <=> o.embedding, ci.min_score
FROM candidate_matches m
JOIN opportunities o ON o.canonical_id = m.opportunity_id AND o.embedding IS NOT NULL
JOIN candidate_match_indexes ci ON ci.candidate_id = m.candidate_id AND ci.embedding IS NOT NULL
WHERE m.opportunity_id = $1
  AND m.status = 'new'
  AND m.viewed_at IS NULL AND m.applied_at IS NULL AND m.dismissed_at IS NULL
ORDER BY m.candidate_id`

// retireOneSQL re-checks that nothing happened to the row since it was read.
const retireOneSQL = `
UPDATE candidate_matches
   SET status = 'retired',
       metadata = metadata || jsonb_build_object('retired', $2::jsonb),
       updated_at = now()
 WHERE match_id = $1
   AND status = 'new'
   AND viewed_at IS NULL AND applied_at IS NULL AND dismissed_at IS NULL`

type retireTarget struct {
	matchID string
	hit     CandidateHit
	score   float64
}

// staticSeekers serves profiles that are already loaded.
type staticSeekers map[string]*SeekerProfile

func (s staticSeekers) SeekerProfiles(_ context.Context, ids []string) (map[string]*SeekerProfile, error) {
	out := make(map[string]*SeekerProfile, len(ids))
	for _, id := range ids {
		if p, ok := s[id]; ok {
			out[id] = p
		}
	}
	return out, nil
}

// RetireListing evaluates one listing's existing matches (see Retirer).
func (r *Retirer) RetireListing(ctx context.Context, opportunityID string, opts RetireOptions) (RetireResult, error) {
	var res RetireResult
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	job, ok, err := r.Facts.OpportunityFacts(ctx, opportunityID)
	if err != nil {
		return res, fmt.Errorf("matching: retire facts: %w", err)
	}
	if !ok {
		res.Skipped = "no_facts"
		return res, nil
	}

	targets, err := r.loadTargets(ctx, opportunityID)
	if err != nil {
		return res, err
	}
	res.Evaluated = len(targets)
	if len(targets) == 0 {
		return res, nil
	}
	ids := make([]string, len(targets))
	for i, t := range targets {
		ids[i] = t.hit.CandidateID
	}
	profiles, err := r.Seekers.SeekerProfiles(ctx, ids)
	if err != nil {
		return res, fmt.Errorf("matching: retire seeker profiles: %w", err)
	}
	// Candidates without a usable profile cannot be judged: never retired.
	known := make([]retireTarget, 0, len(targets))
	hits := make([]CandidateHit, 0, len(targets))
	for _, t := range targets {
		if profiles[t.hit.CandidateID].Known() {
			known = append(known, t)
			hits = append(hits, t.hit)
		}
	}
	if len(known) == 0 {
		return res, nil
	}

	cal := DefaultFitCalibration()
	if r.Fit != nil {
		cal = *r.Fit
	}
	deps := FanOutDeps{Seekers: staticSeekers(profiles), Titles: r.Titles, Fit: &cal}
	fits := seekerFitsForFanOut(ctx, FanOutInput{OpportunityID: opportunityID, Job: &job}, hits, deps)
	if fits == nil {
		res.Skipped = "no_seekers"
		return res, nil
	}

	type verdict struct {
		t      retireTarget
		reason string
		fit    FitResult
		floor  float64
	}
	var retire []verdict
	for _, t := range known {
		f, ok := fits[t.hit.CandidateID]
		if !ok {
			continue
		}
		floor := max(t.hit.MinScore, cal.ShowFloor)
		reason := ""
		switch {
		case f.Blocked:
			reason = f.Reason
		case f.Score < floor && fitJudgedFully(f, profiles[t.hit.CandidateID], job, r.Titles):
			reason = "below_floor"
		}
		if reason != "" {
			retire = append(retire, verdict{t: t, reason: reason, fit: f, floor: floor})
		}
	}

	budget := opts.Max
	tx, err := r.beginIf(ctx, !opts.DryRun)
	if err != nil {
		return res, err
	}
	if tx != nil {
		defer func() { _ = tx.Rollback() }()
	}
	at := now().UTC()
	for _, v := range retire {
		if res.Retired+res.WouldRetire >= budget {
			res.CapHit = true
			break
		}
		if opts.DryRun {
			res.WouldRetire++
			continue
		}
		md, mErr := json.Marshal(map[string]any{
			"at":           at.Format(time.RFC3339),
			"rule":         RetireRuleVersion,
			"reason":       v.reason,
			"fit_score":    v.fit.Score,
			"score_before": v.t.score,
			"floor":        v.floor,
			"semantic":     1 - v.t.hit.Distance,
			"title_sim":    v.fit.Title,
			"has_title":    v.fit.HasTitle,
			"calibration": map[string]float64{
				"semantic_lo": cal.SemanticLo, "semantic_hi": cal.SemanticHi,
				"title_lo": cal.TitleLo, "title_hi": cal.TitleHi,
				"title_floor": cal.TitleFloor, "show_floor": cal.ShowFloor,
			},
		})
		if mErr != nil {
			return res, fmt.Errorf("matching: retire metadata: %w", mErr)
		}
		out, err := tx.ExecContext(ctx, retireOneSQL, v.t.matchID, string(md))
		if err != nil {
			return res, fmt.Errorf("matching: retire %s: %w", v.t.matchID, err)
		}
		// 0 rows: the candidate acted since we read it; leave it alone.
		if n, _ := out.RowsAffected(); n > 0 {
			res.Retired++
		}
	}
	if tx != nil {
		if err := tx.Commit(); err != nil {
			res.Retired = 0
			return res, fmt.Errorf("matching: retire commit: %w", err)
		}
	}
	return res, nil
}

func (r *Retirer) beginIf(ctx context.Context, yes bool) (*sql.Tx, error) {
	if !yes {
		return nil, nil
	}
	tx, err := r.DB.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("matching: begin retire: %w", err)
	}
	return tx, nil
}

func (r *Retirer) loadTargets(ctx context.Context, opportunityID string) ([]retireTarget, error) {
	rows, err := r.DB.QueryContext(ctx, retireCandidatesSQL, opportunityID)
	if err != nil {
		return nil, fmt.Errorf("matching: retire candidates: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []retireTarget
	for rows.Next() {
		var t retireTarget
		if err := rows.Scan(&t.matchID, &t.hit.CandidateID, &t.score, &t.hit.Distance, &t.hit.MinScore); err != nil {
			return nil, fmt.Errorf("matching: scan retire candidate: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// fitJudgedFully is true when a below-floor score may be trusted: the title
// signal was computed, or there was nothing to compute it from. Without it
// (embedder down) the score is only the semantic part and could undershoot,
// so only the hard rule blocks may retire.
func fitJudgedFully(f FitResult, p *SeekerProfile, job JobFacts, titles TitleSimilarity) bool {
	return f.HasTitle || titles == nil || len(p.Titles) == 0 || strings.TrimSpace(job.Title) == ""
}

const unretireSQL = `
UPDATE candidate_matches
   SET status = 'new',
       metadata = (metadata - 'retired') || jsonb_build_object('unretired',
                   jsonb_build_object('at', to_char(now() AT TIME ZONE 'utc', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
                                      'was', metadata->'retired')),
       updated_at = now()
 WHERE opportunity_id = ANY($1) AND status = 'retired'`

const countRetiredSQL = `SELECT count(*) FROM candidate_matches WHERE opportunity_id = ANY($1) AND status = 'retired'`

// UnretireListings restores the retired matches of the given listings to
// 'new' (no alert; the retirement record moves to metadata.unretired). With
// dryRun it only counts them.
func (r *Retirer) UnretireListings(ctx context.Context, opportunityIDs []string, dryRun bool) (int, error) {
	if len(opportunityIDs) == 0 {
		return 0, nil
	}
	if dryRun {
		var n int
		if err := r.DB.QueryRowContext(ctx, countRetiredSQL, pq.StringArray(opportunityIDs)).Scan(&n); err != nil {
			return 0, fmt.Errorf("matching: count retired: %w", err)
		}
		return n, nil
	}
	out, err := r.DB.ExecContext(ctx, unretireSQL, pq.StringArray(opportunityIDs))
	if err != nil {
		return 0, fmt.Errorf("matching: unretire: %w", err)
	}
	n, _ := out.RowsAffected()
	return int(n), nil
}
