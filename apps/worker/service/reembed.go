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
		if n, err := r.Step(ctx); err != nil {
			util.Log(ctx).WithError(err).Warn("reembed: batch failed; retrying next tick")
		} else if n > 0 {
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

// Step re-embeds one batch and returns how many listings it updated.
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
	if err != nil {
		return 0, fmt.Errorf("reembed: embed %d listings: %w", len(rows), err)
	}
	if len(vecs) != len(rows) {
		return 0, fmt.Errorf("reembed: %d vectors for %d listings", len(vecs), len(rows))
	}
	done := 0
	for i, row := range rows {
		if err := r.store.SetEmbeddingVersioned(ctx, row.CanonicalID, vecs[i]); err != nil {
			return done, fmt.Errorf("reembed: store %s: %w", row.CanonicalID, err)
		}
		done++
	}
	return done, nil
}
