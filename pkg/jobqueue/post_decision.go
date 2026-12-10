package jobqueue

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/postreview"
)

// ErrListingNotFound means no listing has the slug.
var ErrListingNotFound = errors.New("jobqueue: listing not found")

// VisibilityChange is what SetListingVisibilityDB did to one listing.
type VisibilityChange struct {
	CanonicalID string
	Slug        string
	PriorHidden bool
	PriorReason string
	Hidden      bool
	Reason      string
	// Changed: this request moved the listing out of the state it read
	// (the update was conditional on that state, so of two concurrent
	// requests only one changes it).
	Changed bool
}

// SetListingVisibilityDB hides the listing with slug for reason (hide) or
// makes it visible, on db (the caller's transaction). The update is
// conditional on the state read first; when another request changed the
// listing in between, it is applied anyway (the moderator's last word
// wins) but not reported as Changed. ErrListingNotFound for an unknown slug.
func SetListingVisibilityDB(ctx context.Context, db *gorm.DB, slug string, hide bool, reason string) (VisibilityChange, error) {
	db = db.WithContext(ctx)
	var prior []struct {
		CanonicalID  string
		Hidden       bool
		HiddenReason *string
	}
	if err := db.Raw(`SELECT canonical_id, hidden, hidden_reason FROM opportunities WHERE slug = ?`, slug).Scan(&prior).Error; err != nil {
		return VisibilityChange{}, fmt.Errorf("read listing %s: %w", slug, err)
	}
	if len(prior) != 1 {
		return VisibilityChange{}, ErrListingNotFound
	}
	ch := VisibilityChange{CanonicalID: prior[0].CanonicalID, Slug: slug, PriorHidden: prior[0].Hidden, Hidden: hide}
	if prior[0].HiddenReason != nil {
		ch.PriorReason = *prior[0].HiddenReason
	}
	var newReason any
	if hide {
		ch.Reason = reason
		newReason = reason
	}
	res := db.Exec(`UPDATE opportunities SET hidden = ?, hidden_reason = ?, updated_at = now()
		WHERE slug = ? AND hidden = ? AND hidden_reason IS NOT DISTINCT FROM ?`,
		hide, newReason, slug, prior[0].Hidden, prior[0].HiddenReason)
	if res.Error != nil {
		return VisibilityChange{}, fmt.Errorf("set listing %s visibility: %w", slug, res.Error)
	}
	if res.RowsAffected == 1 {
		ch.Changed = ch.PriorHidden != ch.Hidden || (hide && ch.PriorReason != ch.Reason)
		return ch, nil
	}
	res = db.Exec(`UPDATE opportunities SET hidden = ?, hidden_reason = ?, updated_at = now() WHERE slug = ?`, hide, newReason, slug)
	if res.Error != nil {
		return VisibilityChange{}, fmt.Errorf("set listing %s visibility: %w", slug, res.Error)
	}
	if res.RowsAffected != 1 {
		return VisibilityChange{}, ErrListingNotFound
	}
	return ch, nil
}

// posterDecision is the notice ch owes a post's poster: released or
// rejected when this request moved a held post out of its hold, "" for
// anything else (a takedown of a live listing, a repeated request).
func posterDecision(ch VisibilityChange) string {
	if !ch.Changed || !ch.PriorHidden || !isHeldReason(ch.PriorReason) {
		return ""
	}
	switch {
	case !ch.Hidden:
		return postreview.KindReleased
	case !isHeldReason(ch.Reason) && !isEmployerHiddenReason(ch.Reason):
		return postreview.KindRejected
	default:
		return ""
	}
}

// NotifyPosterDB queues the poster's notice of ch (on db, the transaction
// that made the change), when ch released or rejected a held free post.
// Hire jobs and crawled listings have no poster and queue nothing.
func NotifyPosterDB(ctx context.Context, db *gorm.DB, ch VisibilityChange) error {
	kind := posterDecision(ch)
	if kind == "" {
		return nil
	}
	var rows []struct {
		PosterProfileID string
		Title           string
	}
	if err := db.WithContext(ctx).Raw(`SELECT el.poster_profile_id, o.title FROM employer_listings el
		JOIN opportunities o ON o.canonical_id = el.job_id WHERE el.job_id = ?`, ch.CanonicalID).Scan(&rows).Error; err != nil {
		return fmt.Errorf("read poster of %s: %w", ch.CanonicalID, err)
	}
	if len(rows) != 1 || rows[0].PosterProfileID == "" {
		return nil
	}
	return postreview.EnqueueDecision(db.WithContext(ctx), postreview.Decision{
		Kind: kind, JobID: ch.CanonicalID, ProfileID: rows[0].PosterProfileID,
		Slug: ch.Slug, Title: rows[0].Title, Reason: ch.Reason,
	})
}
