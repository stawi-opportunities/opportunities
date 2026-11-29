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
	StaleEmbeddings(ctx context.Context, limit int) ([]jobqueue.StaleEmbedding, error)
	SetEmbeddingVersioned(ctx context.Context, canonicalID string, vec []float32) error
	FailEmbedding(ctx context.Context, canonicalID string) error
	WithReembedLock(ctx context.Context, fn func() error) (bool, error)
}

// BatchEmbedder embeds several texts in one request.
type BatchEmbedder interface {
	EmbedBatch(ctx context.Context, texts []string) ([][]float32, error)
}

// Reembedder brings stored listing vectors up to
// extraction.DocumentEmbedVersion: every interval it re-embeds at most batch
// live listings in one embedding request, so the backfill never takes more
// than one request's worth of the shared embedder at a time. Idle once
// nothing is stale (one cheap indexed query per interval).
type Reembedder struct {
	store    ReembedStore
	embedder BatchEmbedder
	batch    int
	interval time.Duration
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
		var n int
		ran, err := r.store.WithReembedLock(ctx, func() error {
			var stepErr error
			n, stepErr = r.Step(ctx)
			return stepErr
		})
		switch {
		case err != nil:
			util.Log(ctx).WithError(err).Warn("reembed: batch failed; retrying next tick")
		case ran && n > 0:
			util.Log(ctx).WithField("listings", n).WithField("version", extraction.DocumentEmbedVersion).
				Info("reembed: listings re-embedded")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

// Step re-embeds one batch and returns how many listings it updated. A batch
// the embedder rejects is retried one listing at a time; a listing that still
// fails is counted against it (jobqueue.ReembedMaxAttempts), so one bad row
// never blocks the backfill.
func (r *Reembedder) Step(ctx context.Context) (int, error) {
	rows, err := r.store.StaleEmbeddings(ctx, r.batch)
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	texts := make([]string, len(rows))
	for i, row := range rows {
		texts[i] = extraction.EmbedInput(row.Title, row.IssuingEntity, row.Description)
	}
	vecs, err := r.embedder.EmbedBatch(ctx, texts)
	if err == nil && len(vecs) != len(rows) {
		err = fmt.Errorf("reembed: %d vectors for %d listings", len(vecs), len(rows))
	}
	if err != nil {
		if len(rows) == 1 {
			return 0, r.fail(ctx, rows[0].CanonicalID, err)
		}
		util.Log(ctx).WithError(err).WithField("listings", len(rows)).Warn("reembed: batch rejected; retrying one by one")
		vecs = make([][]float32, len(rows))
		for i := range rows {
			one, oneErr := r.embedder.EmbedBatch(ctx, texts[i:i+1])
			if oneErr == nil && len(one) == 1 && len(one[0]) > 0 {
				vecs[i] = one[0]
				continue
			}
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			if fErr := r.fail(ctx, rows[i].CanonicalID, oneErr); fErr != nil {
				return 0, fErr
			}
		}
	}
	done := 0
	for i, row := range rows {
		if len(vecs[i]) == 0 {
			continue
		}
		if err := r.store.SetEmbeddingVersioned(ctx, row.CanonicalID, vecs[i]); err != nil {
			if fErr := r.fail(ctx, row.CanonicalID, err); fErr != nil {
				return done, fErr
			}
			continue
		}
		done++
	}
	return done, nil
}

func (r *Reembedder) fail(ctx context.Context, canonicalID string, cause error) error {
	util.Log(ctx).WithError(cause).WithField("canonical_id", canonicalID).Warn("reembed: listing failed")
	if err := r.store.FailEmbedding(ctx, canonicalID); err != nil {
		return fmt.Errorf("reembed: record failure %s: %w", canonicalID, err)
	}
	return nil
}
