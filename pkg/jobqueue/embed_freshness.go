package jobqueue

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"time"

	"gorm.io/gorm"
)

// FreshnessKey identifies the exact input an embedding (and the matching
// fan-out that follows it) was built from: the observation's content hash
// plus the fan-out fields that content hash does not cover (kind, country,
// amount_max, posted_at to the day). It is "<content_hash>.<fields digest>",
// or "" when the observation carries no content hash (change cannot be ruled
// out). The embed job carries it and SetEmbedding stores it as
// opportunities.embedded_content_hash, so it only matches once an embed has
// actually been written for that input.
func FreshnessKey(c Canonical) string {
	hash, _ := c.Attributes["content_hash"].(string)
	if hash == "" {
		return ""
	}
	posted := ""
	if c.PostedAt != nil {
		posted = c.PostedAt.UTC().Format("2006-01-02")
	}
	sum := sha256.Sum256([]byte(c.Kind + "\x00" + c.Country + "\x00" +
		strconv.FormatFloat(c.AmountMax, 'f', -1, 64) + "\x00" + posted))
	return hash + "." + hex.EncodeToString(sum[:8])
}

// CompleteResult is the outcome of a catalog merge.
type CompleteResult struct {
	CanonicalID string
	// EmbeddingCurrent is true when this observation changed nothing the
	// embedding or the matching fan-out depend on: an embed was last written
	// for the same FreshnessKey (opportunities.embedded_content_hash), the
	// stored embedding exists, and the listing was already live (active,
	// visible, lineage active). The worker then skips the embed job and with
	// it the fan-out.
	EmbeddingCurrent bool
	// Hidden is the listing's visibility after this merge: a smoke-test
	// listing, a moderator's takedown, no active lineage, or expired by the
	// age retention rule (RetentionPolicy). A hidden
	// listing is neither embedded nor fanned out to candidates; it is
	// embedded on the first observation after it becomes visible again.
	Hidden bool
	// Committed is true when the catalog write committed, even if the queue
	// ack then failed (dual-DB mode). The caller queues the embed for a
	// committed change now. Nothing is lost if that publish then fails: the
	// freshness key is only stored by a successful embed, so the next
	// observation still sees the listing as stale.
	Committed bool
	// PostedAt is the listing's posting date after the merge as the embed
	// job must carry it: the stored one when the observation's date was
	// clamped (Canonical.PostedAtClamped) and later, else the observation's.
	PostedAt *time.Time
}

// embedPrior is the state, before the merge, that decides EmbeddingCurrent.
type embedPrior struct {
	Exists       bool
	HasEmbedding bool
	Hidden       bool
	Status       string
	EmbeddedKey  *string
	SourceActive *bool
	PostedAt     *time.Time
}

// current reports whether an observation with the given FreshnessKey leaves
// the stored embedding and the published fan-out valid.
func (p embedPrior) current(key string) bool {
	return p.Exists && p.HasEmbedding && !p.Hidden && p.Status == "active" &&
		key != "" && p.EmbeddedKey != nil && *p.EmbeddedKey == key &&
		p.SourceActive != nil && *p.SourceActive
}

// loadEmbedPrior reads the embedding-relevant state of the row and of this
// source's lineage. Callers hold the row lock (loadPeelPrior locks it).
func loadEmbedPrior(tx *gorm.DB, canonicalID, sourceID, externalID string) (embedPrior, error) {
	var rows []struct {
		HasEmbedding bool
		Hidden       bool
		Status       string
		EmbeddedKey  *string
		SourceActive *bool
		PostedAt     *time.Time
	}
	if err := tx.Raw(`SELECT o.embedding IS NOT NULL AS has_embedding, o.hidden, o.status, o.posted_at,
			o.embedded_content_hash AS embedded_key, os.active AS source_active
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
		EmbeddedKey: r.EmbeddedKey, SourceActive: r.SourceActive, PostedAt: r.PostedAt}, nil
}

// mergedPostedAt is the posting date the merge stores: a clamped date
// never moves a stored one forward (the upsert's LEAST), any other date
// replaces it.
func mergedPostedAt(c Canonical, stored *time.Time) *time.Time {
	if c.PostedAtClamped && stored != nil && (c.PostedAt == nil || stored.Before(*c.PostedAt)) {
		t := stored.UTC()
		return &t
	}
	return c.PostedAt
}
