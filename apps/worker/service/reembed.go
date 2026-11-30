package service

import (
	"context"
	"fmt"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// ReembedStore is the slice of jobqueue.Store the re-embed loop uses.
type ReembedStore interface {
	ClaimStaleEmbeddings(ctx context.Context, limit int, lease time.Duration) ([]jobqueue.StaleEmbedding, error)
	CountStaleEmbeddings(ctx context.Context) (int64, error)
	SetEmbeddingVersioned(ctx context.Context, canonicalID string, vec []float32) error
	FailEmbedding(ctx context.Context, canonicalID string) error
}

// BatchEmbedder embeds several texts in one request.
type BatchEmbedder interface {
	EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
}

// reembedLease is how long a claimed batch is reserved for this replica.
const reembedLease = 2 * time.Minute

// Reembedder brings stored listing vectors up to
// extraction.DocumentEmbedVersion: every interval it leases at most batch
// live listings (one statement, disjoint across replicas) and re-embeds them
// in one embedding request, so the backfill never takes more than one
// request's worth of the shared embedder per replica at a time. When nothing
// is stale it logs once that the backfill has drained (docs/ops/
// matching-pipeline.md: then run the bulk re-fan-out).
type Reembedder struct {
	store    ReembedStore
	embedder BatchEmbedder
	batch    int
	interval time.Duration
	drained  bool
}

// NewReembedder builds the loop; batch is capped at the embedder's 128-input
// request limit.
func NewReembedder(store ReembedStore, embedder BatchEmbedder, batch int, interval time.Duration) *Reembedder {
	if batch <= 0 {
		batch = 64
	}
	batch = min(batch, 128)
	if interval <= 0 {
		interval = 15 * time.Second
	}
	return &Reembedder{store: store, embedder: embedder, batch: batch, interval: interval}
}

// Run re-embeds until ctx ends.
func (r *Reembedder) Run(ctx context.Context) error {
	ticker := time.NewTicker(r.interval)
	defer ticker.Stop()
	for {
		n, err := r.Step(ctx)
		switch {
		case err != nil:
			util.Log(ctx).WithError(err).Warn("reembed: tick aborted; retrying next tick")
		case n > 0:
			r.drained = false
			util.Log(ctx).WithField("listings", n).WithField("version", extraction.DocumentEmbedVersion).
				Info("reembed: listings re-embedded")
		case !r.drained:
			if left, cErr := r.store.CountStaleEmbeddings(ctx); cErr == nil && left == 0 {
				r.drained = true
				util.Log(ctx).WithField("version", extraction.DocumentEmbedVersion).
					Info("reembed: backfill drained; run the bulk re-fan-out (POST /_admin/matches/refanout?retire=true)")
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Step re-embeds one leased batch and returns how many listings it updated.
// An embedder outage (transport error, 429, 5xx) aborts the tick without
// counting anything against the listings, and their leases lapse. A batch
// the embedder rejects (4xx) is retried one listing at a time, and only a
// listing whose own input is rejected is counted against it
// (jobqueue.ReembedMaxAttempts).
func (r *Reembedder) Step(ctx context.Context) (int, error) {
	rows, err := r.store.ClaimStaleEmbeddings(ctx, r.batch, reembedLease)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	texts := make([]string, len(rows))
	for i, row := range rows {
		texts[i] = extraction.EmbedInput(row.Title, row.IssuingEntity, row.Description)
	}
	vecs, err := r.embedder.EmbedBatch(ctx, texts)
	if err == nil && len(vecs) != len(rows) {
		return 0, fmt.Errorf("reembed: %d vectors for %d listings", len(vecs), len(rows))
	}
	if err != nil {
		if !extraction.IsEmbedRejection(err) {
			return 0, fmt.Errorf("reembed: embedder unavailable: %w", err)
		}
		vecs = make([][]float32, len(rows))
		for i := range rows {
			one, oneErr := r.embedder.EmbedBatch(ctx, texts[i:i+1])
			switch {
			case oneErr == nil && len(one) == 1 && len(one[0]) > 0:
				vecs[i] = one[0]
			case oneErr != nil && extraction.IsEmbedRejection(oneErr):
				if fErr := r.fail(ctx, rows[i].CanonicalID, oneErr); fErr != nil {
					return 0, fErr
				}
			case oneErr != nil:
				return 0, fmt.Errorf("reembed: embedder unavailable: %w", oneErr)
			}
		}
	}
	done := 0
	for i, row := range rows {
		if len(vecs[i]) == 0 {
			continue
		}
		if err := r.store.SetEmbeddingVersioned(ctx, row.CanonicalID, vecs[i]); err != nil {
			return done, fmt.Errorf("reembed: store %s: %w", row.CanonicalID, err)
		}
		done++
	}
	return done, nil
}

func (r *Reembedder) fail(ctx context.Context, canonicalID string, cause error) error {
	util.Log(ctx).WithError(cause).WithField("canonical_id", canonicalID).Warn("reembed: listing input rejected")
	if err := r.store.FailEmbedding(ctx, canonicalID); err != nil {
		return fmt.Errorf("reembed: record failure %s: %w", canonicalID, err)
	}
	return nil
}
