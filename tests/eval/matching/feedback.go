//go:build eval

package matchingeval

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// RunFeedbackCase ranks one feedback case's seeker against the catalogue
// and returns the shortlist's listing ids (at most limit). The seeker's own
// votes are not applied (no feedback rows exist in the eval database), so
// the numbers measure the matcher, not the hiding.
func (e *Env) RunFeedbackCase(ctx context.Context, c matching.FeedbackEvalCase, limit int) (FeedbackCaseResult, error) {
	res := FeedbackCaseResult{Case: c}
	seeker := c.Features.Seeker()
	q := seeker.QueryText()
	if !seeker.Known() || q == "" {
		res.Skipped = "no usable profile"
		return res, nil
	}
	sum := sha256.Sum256([]byte(c.CaseID))
	candidateID := "fb" + hex.EncodeToString(sum[:9])
	vec, err := e.Extractor.Embed(ctx, q)
	if err != nil {
		return res, fmt.Errorf("embed %s: %w", c.CaseID, err)
	}
	now := func() time.Time { return e.Now }
	out, err := matching.MatchInvoke(ctx, matching.InvokeInput{
		CandidateID:    candidateID,
		Embedding:      vec,
		Seeker:         seeker,
		Kinds:          []string{"job"},
		Since:          e.Now.Add(-90 * 24 * time.Hour),
		MinScore:       e.MinScore,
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
			Now:      now,
		},
		Now: now,
	})
	if err != nil {
		return res, fmt.Errorf("match %s: %w", c.CaseID, err)
	}
	res.Widened = out.Widened
	res.WidenedMatches = out.WidenedMatches
	ranked, err := e.shortlist(ctx, candidateID, limit)
	if err != nil {
		return res, err
	}
	for _, r := range ranked {
		res.Shown = append(res.Shown, r.OpportunityID)
	}
	return res, nil
}
