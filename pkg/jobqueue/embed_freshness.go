package jobqueue

import (
	"fmt"

	"gorm.io/gorm"
)

// CompleteResult is the outcome of a catalog merge.
type CompleteResult struct {
	CanonicalID string
	// EmbeddingCurrent is true when this observation changed nothing the
	// embedding or the matching fan-out depend on: the same source lineage
	// last delivered the same content hash, the stored embedding exists, and
	// the listing was already live (active, visible, lineage active). The
	// worker then skips the embed job and with it the fan-out.
	EmbeddingCurrent bool
	// Committed is true when the catalog write committed, even if the queue
	// ack then failed (dual-DB mode). A redelivery then sees the new content
	// hash as unchanged, so the caller must queue the embed for a committed
	// change now rather than on the retry.
	Committed bool
}

// embedPrior is the state, before the merge, that decides EmbeddingCurrent.
type embedPrior struct {
	Exists       bool
	HasEmbedding bool
	Hidden       bool
	Status       string
	SourceHash   *string
	SourceActive *bool
}

// current reports whether an observation with contentHash leaves the stored
// embedding and the published fan-out valid.
func (p embedPrior) current(contentHash string) bool {
	return p.Exists && p.HasEmbedding && !p.Hidden && p.Status == "active" &&
		contentHash != "" && p.SourceHash != nil && *p.SourceHash == contentHash &&
		p.SourceActive != nil && *p.SourceActive
}

// loadEmbedPrior reads the embedding-relevant state of the row and of this
// source's lineage. Callers hold the row lock (loadPeelPrior locks it).
func loadEmbedPrior(tx *gorm.DB, canonicalID, sourceID, externalID string) (embedPrior, error) {
	var rows []struct {
		HasEmbedding bool
		Hidden       bool
		Status       string
		SourceHash   *string
		SourceActive *bool
	}
	if err := tx.Raw(`SELECT o.embedding IS NOT NULL AS has_embedding, o.hidden, o.status,
			os.content_hash AS source_hash, os.active AS source_active
		FROM opportunities o
		LEFT JOIN opportunity_sources os
		  ON os.canonical_id = o.canonical_id AND os.source_id = ? AND os.external_id = ?
		WHERE o.canonical_id = ?`, sourceID, externalID, canonicalID).Scan(&rows).Error; err != nil {
		return embedPrior{}, fmt.Errorf("load embed state: %w", err)
	}
	if len(rows) == 0 {
		return embedPrior{}, nil
	}
	r := rows[0]
	return embedPrior{Exists: true, HasEmbedding: r.HasEmbedding, Hidden: r.Hidden, Status: r.Status,
		SourceHash: r.SourceHash, SourceActive: r.SourceActive}, nil
}
