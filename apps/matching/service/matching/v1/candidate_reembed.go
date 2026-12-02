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
	ClaimStaleCandidateVectors(ctx context.Context, limit int, lease time.Duration) ([]matching.StaleCandidateVector, error)
	SetCandidateVector(ctx context.Context, candidateID string, vec []float32) error
	MarkCandidateVectorUnbuildable(ctx context.Context, candidateID string) error
	MarkCandidateVectorPersonaQueued(ctx context.Context, candidateID string) error
}

// candidateReembedLease is how long a claimed batch is reserved for one
// replica: longer than one embedding request plus the per-row retry.
const candidateReembedLease = 5 * time.Minute

// CandidateReembedder rebuilds seeker vectors that predate
// matching.CandidateEmbedVersion (the E5 "query:" era). Every interval it
// leases at most batch candidates (disjoint across replicas) and embeds
// their seeker query in one request. A vector the placement persona owns
// (rerank_text set) is handed to the placement re-embed outbox instead, so
// it is rebuilt from the persona the same way a rebuild would, never from
// the CV fields. An embedder outage aborts the tick (the leases lapse); a
// batch the embedder rejects is retried one candidate at a time, so only a
// candidate whose own input is rejected is marked; a candidate without a
// seeker profile is marked and left for their next refresh or CV upload.
type CandidateReembedder struct {
	DB       *sql.DB
	Index    CandidateVectorStore
	Embedder interface {
		EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
	}
	// QueuePersona queues a persona rebuild for a persona-owned vector
	// (placement.EnqueueReembed); nil marks them -1 (next refresh rebuilds).
	QueuePersona func(ctx context.Context, candidateID string) error
	Batch        int
	Interval     time.Duration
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

// Step rebuilds one leased batch and returns how many vectors it replaced
// (persona rebuilds queued are not counted).
func (r *CandidateReembedder) Step(ctx context.Context) (int, error) {
	batch := r.Batch
	if batch <= 0 {
		batch = 32
	}
	claimed, err := r.Index.ClaimStaleCandidateVectors(ctx, min(batch, 128), candidateReembedLease)
	if err != nil || len(claimed) == 0 {
		return 0, err
	}
	var (
		keep  []string
		texts []string
	)
	for _, c := range claimed {
		if c.PersonaOwned {
			if r.QueuePersona == nil {
				// No persona rebuild here: leave it for the next refresh
				// rather than re-claiming it every lease.
				if err := r.Index.MarkCandidateVectorUnbuildable(ctx, c.CandidateID); err != nil {
					return 0, err
				}
				continue
			}
			if err := r.QueuePersona(ctx, c.CandidateID); err != nil {
				return 0, fmt.Errorf("candidate reembed: queue persona %s: %w", c.CandidateID, err)
			}
			if err := r.Index.MarkCandidateVectorPersonaQueued(ctx, c.CandidateID); err != nil {
				return 0, err
			}
			continue
		}
		seeker, err := candidatestore.LoadSeekerProfile(ctx, r.DB, c.CandidateID)
		if err != nil {
			return 0, fmt.Errorf("candidate reembed: profile %s: %w", c.CandidateID, err)
		}
		q := seeker.QueryText()
		if q == "" {
			if err := r.Index.MarkCandidateVectorUnbuildable(ctx, c.CandidateID); err != nil {
				return 0, err
			}
			continue
		}
		keep, texts = append(keep, c.CandidateID), append(texts, q)
	}
	if len(texts) == 0 {
		return 0, nil
	}
	vecs, err := r.Embedder.EmbedBatch(ctx, texts)
	if err == nil && len(vecs) != len(keep) {
		return 0, fmt.Errorf("candidate reembed: %d vectors for %d candidates", len(vecs), len(keep))
	}
	if err != nil {
		if !extraction.IsEmbedRejection(err) {
			return 0, fmt.Errorf("candidate reembed: embedder unavailable: %w", err)
		}
		// One input spoiled the batch: embed each alone so only the
		// candidate whose own input is rejected is marked.
		vecs = make([][]float32, len(keep))
		for i, id := range keep {
			one, oneErr := r.Embedder.EmbedBatch(ctx, texts[i:i+1])
			switch {
			case oneErr == nil && len(one) == 1 && len(one[0]) > 0:
				vecs[i] = one[0]
			case oneErr != nil && extraction.IsEmbedRejection(oneErr):
				util.Log(ctx).WithError(oneErr).WithField("candidate_id", id).
					Warn("candidate reembed: input rejected; left for the next refresh")
				if mErr := r.Index.MarkCandidateVectorUnbuildable(ctx, id); mErr != nil {
					return 0, mErr
				}
			case oneErr != nil:
				return 0, fmt.Errorf("candidate reembed: embedder unavailable: %w", oneErr)
			}
		}
	}
	done := 0
	for i, id := range keep {
		if len(vecs[i]) == 0 {
			continue
		}
		if err := r.Index.SetCandidateVector(ctx, id, vecs[i]); err != nil {
			return done, err
		}
		done++
	}
	return done, nil
}

var _ CandidateVectorStore = (*matching.IndexStore)(nil)
