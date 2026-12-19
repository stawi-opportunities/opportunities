package jobqueue

import (
	"context"
	"errors"
	"fmt"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

// ErrEmployerListingUnlisted: the employer (or poster) has taken the
// listing down, so a moderator cannot release it.
var ErrEmployerListingUnlisted = errors.New("jobqueue: the employer has unlisted this listing")

// MarkEmployerListingApproved records a moderator's release (admin unhide)
// of an employer listing: approved_at is stamped once, and a listed
// listing is marked for embedding so the worker's sweep fans it out. A
// listing that is not an employer listing is left alone (nil);
// ErrEmployerListingUnlisted when the employer has unlisted it.
func (s *Store) MarkEmployerListingApproved(ctx context.Context, canonicalID string) error {
	return MarkEmployerListingApprovedDB(ctx, s.product()(ctx, false), canonicalID)
}

// MarkEmployerListingApprovedDB is MarkEmployerListingApproved on db (a
// caller's transaction: the api stamps the approval in the unhide's own
// transaction).
func MarkEmployerListingApprovedDB(ctx context.Context, db *gorm.DB, canonicalID string) error {
	var rows []struct{ Listed bool }
	if err := db.WithContext(ctx).Raw(`UPDATE employer_listings
		SET approved_at = COALESCE(approved_at, now()), embed_pending = listed, updated_at = now()
		WHERE job_id = ? RETURNING listed`, canonicalID).Scan(&rows).Error; err != nil {
		return fmt.Errorf("approve employer listing %s: %w", canonicalID, err)
	}
	if len(rows) == 1 && !rows[0].Listed {
		return ErrEmployerListingUnlisted
	}
	return nil
}

// PendingEmployerEmbed is a visible employer listing whose newest listed
// revision has not been queued for embedding yet.
type PendingEmployerEmbed struct {
	Revision int64
	Embed    eventsv1.OpportunityEmbedV1
}

// ClaimPendingEmployerEmbeds returns at most limit employer listings that
// are marked for embedding, listed and publicly visible (oldest first). It
// takes no lease: two worker replicas may both queue one listing, which
// only embeds it twice.
func (s *Store) ClaimPendingEmployerEmbeds(ctx context.Context, limit int) ([]PendingEmployerEmbed, error) {
	if limit <= 0 {
		limit = 50
	}
	var rows []struct {
		JobID         string
		Revision      int64
		Kind          string
		Title         string
		IssuingEntity string
		Description   string
		Country       string
		AmountMax     *float64
		PostedAt      *time.Time
	}
	if err := s.product()(ctx, true).WithContext(ctx).Raw(`SELECT el.job_id, el.revision, o.kind, o.title,
			COALESCE(o.issuing_entity, '') AS issuing_entity, COALESCE(o.description, '') AS description,
			COALESCE(o.country, '') AS country, o.amount_max, o.posted_at
		FROM employer_listings el JOIN opportunities o ON o.canonical_id = el.job_id
		WHERE el.embed_pending AND el.listed AND `+liveSQL("o")+`
		ORDER BY el.updated_at
		LIMIT ?`, limit).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("pending employer embeds: %w", err)
	}
	out := make([]PendingEmployerEmbed, 0, len(rows))
	for _, r := range rows {
		e := eventsv1.OpportunityEmbedV1{
			OpportunityID: r.JobID, Title: r.Title, IssuingEntity: r.IssuingEntity, Description: r.Description,
			Kind: r.Kind, Country: r.Country, AmountMax: r.AmountMax,
		}
		if r.PostedAt != nil {
			e.PostedAt = r.PostedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, PendingEmployerEmbed{Revision: r.Revision, Embed: e})
	}
	return out, nil
}

// ClearEmployerEmbedPending records that revision of jobID was queued for
// embedding. A newer revision applied meanwhile stays pending.
func (s *Store) ClearEmployerEmbedPending(ctx context.Context, jobID string, revision int64) error {
	if err := s.product()(ctx, false).WithContext(ctx).Exec(`UPDATE employer_listings SET embed_pending = false
		WHERE job_id = ? AND revision = ? AND embed_pending`, jobID, revision).Error; err != nil {
		return fmt.Errorf("clear employer embed %s: %w", jobID, err)
	}
	return nil
}

// liveSQL is "this listing is public" for the opportunities alias a.
func liveSQL(a string) string {
	return "(" + a + ".hidden = false AND " + a + ".status = 'active' AND " + domain.DeadlineOpenSQL(a+".deadline") + ")"
}

// States of a post as its poster sees it (PosterPostStatuses).
const (
	PostStatePending  = "pending"
	PostStateLive     = "live"
	PostStateInReview = "in_review"
	PostStateRemoved  = "removed"
	PostStateClosed   = "closed"
	PostStateExpired  = "expired"
)

// MaxPostStatusIDs caps the ids one PosterPostStatuses call reads.
const MaxPostStatusIDs = 50

// PostStatus is one of the poster's posts as the catalog holds it.
type PostStatus struct {
	JobID string `json:"id"`
	Slug  string `json:"slug,omitempty"`
	State string `json:"state"`
}

// PosterPostStatuses returns the catalog state of the poster's posts among
// jobIDs (at most MaxPostStatusIDs are read). An id the catalog has not
// applied yet is pending; an id of somebody else's post is left out.
func (s *Store) PosterPostStatuses(ctx context.Context, posterProfileID string, jobIDs []string) ([]PostStatus, error) {
	if posterProfileID == "" || len(jobIDs) == 0 {
		return []PostStatus{}, nil
	}
	ids := make([]string, 0, min(len(jobIDs), MaxPostStatusIDs))
	seen := map[string]bool{}
	for _, id := range jobIDs {
		if id == "" || seen[id] {
			continue
		}
		if len(ids) == MaxPostStatusIDs {
			break
		}
		seen[id] = true
		ids = append(ids, id)
	}
	var rows []struct {
		JobID           string
		PosterProfileID string
		Listed          bool
		Slug            *string
		Hidden          *bool
		HiddenReason    *string
		Live            *bool
	}
	if err := s.product()(ctx, true).WithContext(ctx).Raw(`SELECT el.job_id, el.poster_profile_id, el.listed,
			o.slug, o.hidden, o.hidden_reason, `+liveSQL("o")+` AS live
		FROM employer_listings el LEFT JOIN opportunities o ON o.canonical_id = el.job_id
		WHERE el.job_id IN ?`, ids).Scan(&rows).Error; err != nil {
		return nil, fmt.Errorf("post statuses: %w", err)
	}
	byID := make(map[string]PostStatus, len(rows))
	for _, r := range rows {
		if r.PosterProfileID != posterProfileID {
			byID[r.JobID] = PostStatus{} // somebody else's: omitted
			continue
		}
		st := PostStatus{JobID: r.JobID, State: PostStatePending}
		if r.Slug != nil {
			st.Slug = *r.Slug
			cur := &employerOpportunity{Hidden: r.Hidden != nil && *r.Hidden, HiddenReason: r.HiddenReason}
			st.State = postState(cur, r.Listed, r.Live != nil && *r.Live)
		}
		byID[r.JobID] = st
	}
	out := make([]PostStatus, 0, len(ids))
	for _, id := range ids {
		st, ok := byID[id]
		switch {
		case !ok:
			out = append(out, PostStatus{JobID: id, State: PostStatePending})
		case st.JobID != "":
			out = append(out, st)
		}
	}
	return out, nil
}

func postState(cur *employerOpportunity, listed, live bool) string {
	switch {
	case cur.moderated():
		return PostStateRemoved
	case !listed || (cur.Hidden && isEmployerHiddenReason(cur.reason())):
		if cur.reason() == HiddenEmployerExpired {
			return PostStateExpired
		}
		return PostStateClosed
	case cur.held():
		return PostStateInReview
	case live:
		return PostStateLive
	case !cur.Hidden:
		// Visible but past its deadline (or no longer active).
		return PostStateExpired
	default:
		return PostStateClosed
	}
}
