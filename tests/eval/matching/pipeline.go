//go:build eval

package matchingeval

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/cv"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/placement"
)

// Env is what the candidate pipeline runs against.
type Env struct {
	DB        *sql.DB
	Extractor *extraction.Extractor
	// ExtractDir holds the committed CV sectioning results (one JSON per case)
	// so the ranking part of the eval does not depend on a fresh LLM run.
	ExtractDir     string
	RefreshExtract bool
	Now            time.Time
	// MinScore is MATCHING_MIN_SCORE as deployed.
	MinScore float64
	// ShortlistFloor is the free shortlist's floor (matching.ShortlistFloor
	// of MATCHING_MIN_SCORE).
	ShortlistFloor float64
	// Calibrate lowers the match floor to MinScore (EVAL_FLOOR).
	Calibrate bool

	mu sync.Mutex
	// Seekers records the profile each case was ranked with (for the report).
	Seekers map[string]*matching.SeekerProfile
	// Explains holds EVAL_DEBUG retrieval breakdowns.
	Explains map[string]string
}

func (e *Env) recordSeeker(id string, p *matching.SeekerProfile) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Seekers == nil {
		e.Seekers = map[string]*matching.SeekerProfile{}
	}
	e.Seekers[id] = p
}

func (e *Env) recordExplain(id, s string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.Explains == nil {
		e.Explains = map[string]string{}
	}
	e.Explains[id] = s
}

// Ranked is one match as the matches feed orders it.
type Ranked struct {
	OpportunityID string
	Score         float64
	// Fit is the match's recorded fit signals (candidate_matches metadata).
	Fit map[string]any
}

// CandidateRun is what one CV's first-visit match run produced: the
// shortlist it would show and any widenings coverage recovery applied.
type CandidateRun struct {
	Ranked         []Ranked
	Widened        []matching.Widening
	WidenedMatches int
}

// shortlist is what the free shortlist shows (Store.FreeShortlist at the
// deployed MATCHING_MIN_SCORE), widened to limit rows.
func (e *Env) shortlist(ctx context.Context, candidateID string, limit int) ([]Ranked, error) {
	sl, err := matching.NewStore(e.DB).FreeShortlist(ctx, candidateID, limit, 0, e.ShortlistFloor)
	if err != nil {
		return nil, fmt.Errorf("shortlist: %w", err)
	}
	out := make([]Ranked, 0, len(sl.Rows))
	for _, r := range sl.Rows {
		rk := Ranked{OpportunityID: r.OpportunityID, Score: r.Score}
		var raw []byte
		if err := e.DB.QueryRowContext(ctx, `SELECT COALESCE(metadata->'fit','{}'::jsonb)::text FROM candidate_matches
			WHERE candidate_id = $1 AND opportunity_id = $2`, candidateID, r.OpportunityID).Scan(&raw); err != nil {
			return nil, fmt.Errorf("shortlist metadata: %w", err)
		}
		_ = json.Unmarshal(raw, &rk.Fit)
		out = append(out, rk)
	}
	return out, nil
}

// Sectioned returns the CV sectioning for a case: from the committed file, or
// from the model (and then written) when absent or a refresh is asked.
func (e *Env) Sectioned(ctx context.Context, c Case) (*extraction.CVFields, error) {
	path := filepath.Join(e.ExtractDir, c.ID+".json")
	if !e.RefreshExtract {
		if raw, err := os.ReadFile(path); err == nil { //nolint:gosec // test fixture
			var f extraction.CVFields
			if err := json.Unmarshal(raw, &f); err != nil {
				return nil, fmt.Errorf("decode %s: %w", path, err)
			}
			return &f, nil
		}
	}
	var (
		f   *extraction.CVFields
		err error
	)
	for attempt := 0; attempt < 3; attempt++ { // the model sometimes cuts its JSON short
		if f, err = e.Extractor.ExtractCV(ctx, c.Text); err == nil {
			break
		}
	}
	if err != nil {
		return nil, fmt.Errorf("section %s: %w", c.ID, err)
	}
	raw, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode %s: %w", c.ID, err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o600); err != nil {
		return nil, fmt.Errorf("write %s: %w", path, err)
	}
	return f, nil
}

type embedderFunc func(ctx context.Context, text string) ([]float32, error)

func (f embedderFunc) Embed(ctx context.Context, text string) ([]float32, error) { return f(ctx, text) }

// RunCandidate takes one CV through what a new user's first visit does in
// production — upload (sectioning, profile merge, placement rebuild and
// embedding) then the free shortlist refresh — and returns the listings the
// matches feed would show, best first (at most limit).
//
// Mirrors apps/matching/service/http/v1/upload.go processCVUpload (steps 3
// and 5) and apps/matching/service/http/me/v1/handlers.go matches/refresh.
func (e *Env) RunCandidate(ctx context.Context, c Case, fields *extraction.CVFields, limit int) (CandidateRun, error) {
	sum := sha256.Sum256([]byte(c.ID))
	candidateID := "ev" + hex.EncodeToString(sum[:9]) // candidate_profiles.id is varchar(20)
	hub, _ := cv.MergeExtractedIntoProfileWithText(nil, fields, cv.ParseContactFromText(c.Text), c.Text)
	hub.CandidateID = candidateID
	if _, err := e.DB.ExecContext(ctx, `INSERT INTO candidate_profiles (id) VALUES ($1) ON CONFLICT DO NOTHING`, candidateID); err != nil {
		return CandidateRun{}, fmt.Errorf("profile row %s: %w", c.ID, err)
	}
	if err := candidatestore.PutProfileFields(ctx, e.DB, candidateID, hub); err != nil {
		return CandidateRun{}, fmt.Errorf("profile fields %s: %w", c.ID, err)
	}

	index := matching.NewIndexStore(e.DB)
	embedder := embedderFunc(e.Extractor.Embed)
	svc := &placement.Service{Index: index, Embedder: embedder}
	pf := placement.Fields{ExtraInfo: c.Text, TargetJobTitle: hub.TargetJobTitle, ExperienceLevel: hub.ExperienceLevel,
		MatchQuery: candidatestore.SeekerProfileFromFields(hub).QueryText()}
	if _, err := svc.Rebuild(ctx, placement.RebuildInput{CandidateID: candidateID, Fields: pf, StrictEmbed: true}); err != nil {
		return CandidateRun{}, fmt.Errorf("placement rebuild %s: %w", c.ID, err)
	}
	idx, err := index.Get(ctx, candidateID)
	if err != nil {
		return CandidateRun{}, fmt.Errorf("index %s: %w", c.ID, err)
	}

	minScore := idx.MinScore
	if minScore <= 0 || minScore > 1 {
		minScore = e.MinScore
	}
	if minScore < 0.70 && e.MinScore >= 0.70 {
		minScore = e.MinScore
	}
	if e.Calibrate {
		minScore = e.MinScore
	}
	seeker, embedding := candidatestore.SeekerForMatch(ctx, e.DB, embedder, idx.Embedding, candidateID)
	e.recordSeeker(c.ID, seeker)
	if os.Getenv("EVAL_DEBUG") != "" {
		e.recordExplain(c.ID, e.Explain(ctx, seeker, embedding))
	}
	now := func() time.Time { return e.Now }
	var fit *matching.FitCalibration
	if e.Calibrate {
		cal := matching.DefaultFitCalibration()
		cal.ShowFloor = e.MinScore
		fit = &cal
	}
	out, err := matching.MatchInvoke(ctx, matching.InvokeInput{
		CandidateID:    candidateID,
		Embedding:      embedding,
		Seeker:         seeker,
		Countries:      idx.Countries,
		Kinds:          idx.Kinds,
		SalaryFloorUSD: idx.SalaryFloorUSD,
		Since:          e.Now.Add(-90 * 24 * time.Hour),
		MinScore:       minScore,
		Reason:         matching.InvokeUserRefresh,
		SemanticRecall: matching.DefaultReverseKNNLimit,
		MaxDistance:    matching.DefaultSemanticMaxDistance,
	}, matching.InvokeDeps{
		GapFill: matching.GapFillDeps{
			KNN:      matching.NewKNN(e.DB),
			Store:    matching.NewStore(e.DB),
			EventLog: matching.NewEventLog(e.DB),
			Reranker: matching.NoopReranker{},
			Weights:  matching.DefaultWeights(),
			Titles:   matching.EmbeddingTitleSimilarity{Embedder: e.Extractor},
			Fit:      fit,
			Now:      now,
		},
		Now: now,
	})
	if err != nil {
		return CandidateRun{}, fmt.Errorf("match %s: %w", c.ID, err)
	}
	ranked, err := e.shortlist(ctx, candidateID, limit)
	if err != nil {
		return CandidateRun{}, err
	}
	return CandidateRun{Ranked: ranked, Widened: out.Widened, WidenedMatches: out.WidenedMatches}, nil
}
