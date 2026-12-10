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

// ErrListingChanged means the listing was held for review when read and
// another request (a second moderator, the employer) ended or changed that
// hold to a state other than the one asked for before this request could:
// the caller reloads instead of overwriting a review decision.
var ErrListingChanged = errors.New("jobqueue: listing changed since it was read")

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

// WasHeld: the listing was held for review when this request read it.
func (c VisibilityChange) WasHeld() bool { return c.PriorHidden && isHeldReason(c.PriorReason) }

// IsHeld: a listing with this visibility is held for review.
func IsHeld(hidden bool, reason *string) bool {
	return hidden && reason != nil && isHeldReason(*reason)
}

// SetListingVisibilityDB hides the listing with slug for reason (hide) or
// makes it visible, on db (the caller's transaction). ErrListingNotFound
// for an unknown slug.
//
// A listing held for review (hidden, reason "held: ...") is claimed with an
// update conditional on it still being held, so of concurrent requests
// exactly one ends the hold and is reported as Changed (it alone queues the
// poster's notice). A request that loses that race succeeds unchanged when
// the listing already has the state it asked for, and fails with
// ErrListingChanged otherwise (a release racing a rejection never tells the
// poster the opposite of what happened).
//
// Any other listing is updated conditionally on the state read; when
// another request changed it in between, it is applied anyway (the
// moderator's last word wins) but not reported as Changed, unless the
// listing has meanwhile been held (ErrListingChanged).
func SetListingVisibilityDB(ctx context.Context, db *gorm.DB, slug string, hide bool, reason string) (VisibilityChange, error) {
	db = db.WithContext(ctx)
	prior, err := readVisibility(db, slug)
	if err != nil {
		return VisibilityChange{}, err
	}
	ch := VisibilityChange{CanonicalID: prior.CanonicalID, Slug: slug, PriorHidden: prior.Hidden, PriorReason: prior.reason(), Hidden: hide}
	var newReason any
	if hide {
		ch.Reason = reason
		newReason = reason
	}
	heldLike := heldReasonPrefix + "%"

	if prior.held() {
		res := db.Exec(`UPDATE opportunities SET hidden = ?, hidden_reason = ?, updated_at = now()
			WHERE slug = ? AND hidden AND hidden_reason LIKE ?`, hide, newReason, slug, heldLike)
		if res.Error != nil {
			return VisibilityChange{}, fmt.Errorf("set listing %s visibility: %w", slug, res.Error)
		}
		if res.RowsAffected == 1 {
			ch.Changed = ch.PriorHidden != ch.Hidden || (hide && ch.PriorReason != ch.Reason)
			return ch, nil
		}
		// Another request ended the hold first.
		now, err := readVisibility(db, slug)
		if err != nil {
			return VisibilityChange{}, err
		}
		if now.Hidden == hide && (!hide || now.reason() == reason) {
			return ch, nil
		}
		return VisibilityChange{}, ErrListingChanged
	}

	res := db.Exec(`UPDATE opportunities SET hidden = ?, hidden_reason = ?, updated_at = now()
		WHERE slug = ? AND hidden = ? AND hidden_reason IS NOT DISTINCT FROM ?`,
		hide, newReason, slug, prior.Hidden, prior.HiddenReason)
	if res.Error != nil {
		return VisibilityChange{}, fmt.Errorf("set listing %s visibility: %w", slug, res.Error)
	}
	if res.RowsAffected == 1 {
		ch.Changed = ch.PriorHidden != ch.Hidden || (hide && ch.PriorReason != ch.Reason)
		return ch, nil
	}
	// Changed since read: the last word wins, but never over a new hold,
	// which is a review decision this request did not see.
	res = db.Exec(`UPDATE opportunities SET hidden = ?, hidden_reason = ?, updated_at = now()
		WHERE slug = ? AND NOT (hidden AND COALESCE(hidden_reason, '') LIKE ?)`, hide, newReason, slug, heldLike)
	if res.Error != nil {
		return VisibilityChange{}, fmt.Errorf("set listing %s visibility: %w", slug, res.Error)
	}
	if res.RowsAffected == 1 {
		return ch, nil
	}
	if _, err := readVisibility(db, slug); err != nil {
		return VisibilityChange{}, err
	}
	return VisibilityChange{}, ErrListingChanged
}

type listingVisibility struct {
	CanonicalID  string
	Hidden       bool
	HiddenReason *string
}

func (v listingVisibility) reason() string {
	if v.HiddenReason == nil {
		return ""
	}
	return *v.HiddenReason
}

func (v listingVisibility) held() bool { return v.Hidden && isHeldReason(v.reason()) }

func readVisibility(db *gorm.DB, slug string) (listingVisibility, error) {
	var rows []listingVisibility
	if err := db.Raw(`SELECT canonical_id, hidden, hidden_reason FROM opportunities WHERE slug = ?`, slug).Scan(&rows).Error; err != nil {
		return listingVisibility{}, fmt.Errorf("read listing %s: %w", slug, err)
	}
	if len(rows) != 1 {
		return listingVisibility{}, ErrListingNotFound
	}
	return rows[0], nil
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
