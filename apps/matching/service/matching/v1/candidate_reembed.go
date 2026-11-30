package v1

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

// CandidateVectorStore is the slice of *matching.IndexStore the loop uses.
type CandidateVectorStore interface {
	StaleCandidateVectors(ctx context.Context, limit int) ([]string, error)
	SetCandidateVector(ctx context.Context, candidateID string, vec []float32) error
	MarkCandidateVectorUnbuildable(ctx context.Context, candidateID string) error
}

// CandidateReembedder rebuilds seeker vectors that predate
// matching.CandidateEmbedVersion (the E5 "query:" era) from the seeker's
// current profile: at most batch candidates, one embedding request, every
// interval. An embedder outage aborts the tick; a candidate without a seeker
// profile is marked and left for their next refresh or CV upload.
type CandidateReembedder struct {
	DB       *sql.DB
	Index    CandidateVectorStore
	Embedder interface {
		EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
	}
	Batch    int
	Interval time.Duration
}

// Loop registers the re-embed loop (background.Option).
func (r *CandidateReembedder) Loop() background.Loop {
	return background.Loop{Name: "candidate-reembed", Run: r.Run}
}

// Run re-embeds until ctx ends.
func (r *CandidateReembedder) Run(ctx context.Context) error {
	interval := r.Interval
	if interval <= 0 {
		interval = 30 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if n, err := r.Step(ctx); err != nil {
			util.Log(ctx).WithError(err).Warn("candidate reembed: tick aborted")
		} else if n > 0 {
			util.Log(ctx).WithField("candidates", n).Info("candidate reembed: seeker vectors rebuilt")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

// Step rebuilds one batch and returns how many vectors it replaced.
func (r *CandidateReembedder) Step(ctx context.Context) (int, error) {
	batch := r.Batch
	if batch <= 0 {
		batch = 32
	}
	ids, err := r.Index.StaleCandidateVectors(ctx, min(batch, 128))
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	var (
		keep  []string
		texts []string
	)
	for _, id := range ids {
		seeker, err := candidatestore.LoadSeekerProfile(ctx, r.DB, id)
		if err != nil {
			return 0, fmt.Errorf("candidate reembed: profile %s: %w", id, err)
		}
		q := seeker.QueryText()
		if q == "" {
			if err := r.Index.MarkCandidateVectorUnbuildable(ctx, id); err != nil {
				return 0, err
			}
			continue
		}
		keep, texts = append(keep, id), append(texts, q)
	}
	if len(texts) == 0 {
		return 0, nil
	}
	vecs, err := r.Embedder.EmbedBatch(ctx, texts)
	if err != nil {
		if extraction.IsEmbedRejection(err) {
			util.Log(ctx).WithError(err).Warn("candidate reembed: batch rejected; candidates left for their next refresh")
			for _, id := range keep {
				if mErr := r.Index.MarkCandidateVectorUnbuildable(ctx, id); mErr != nil {
					return 0, mErr
				}
			}
			return 0, nil
		}
		return 0, fmt.Errorf("candidate reembed: embedder unavailable: %w", err)
	}
	if len(vecs) != len(keep) {
		return 0, fmt.Errorf("candidate reembed: %d vectors for %d candidates", len(vecs), len(keep))
	}
	for i, id := range keep {
		if err := r.Index.SetCandidateVector(ctx, id, vecs[i]); err != nil {
			return i, err
		}
	}
	return len(keep), nil
}

var _ CandidateVectorStore = (*matching.IndexStore)(nil)
