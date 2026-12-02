package jobqueue

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"github.com/rs/xid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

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
	return "(" + a + ".hidden = false AND " + a + ".status = 'active' AND (" + a + ".deadline IS NULL OR " + a + ".deadline > now()))"
}

// ListingContactReveal records that a signed-in seeker was shown a post's
// contact number: one row per seeker and listing (RevealedAt is the
// latest reveal). It bounds how many listings one seeker can reveal a day
// and counts the seekers who revealed a post.
type ListingContactReveal struct {
	ID          string    `gorm:"primaryKey;type:varchar(20)"`
	ProfileID   string    `gorm:"type:varchar(50);not null;uniqueIndex:listing_contact_reveals_profile_listing_idx,priority:1;index:listing_contact_reveals_profile_recent_idx,priority:1"`
	CanonicalID string    `gorm:"type:varchar(20);not null;uniqueIndex:listing_contact_reveals_profile_listing_idx,priority:2;index"`
	RevealedAt  time.Time `gorm:"not null;default:now();index:listing_contact_reveals_profile_recent_idx,priority:2;index:listing_contact_reveals_network_recent_idx,priority:2"`
	// NetworkKey is a one-way hash of the network the reveal came from (an
	// IPv4 address, an IPv6 /64), for the per-network daily cap.
	NetworkKey string    `gorm:"type:varchar(64);not null;default:'';index:listing_contact_reveals_network_recent_idx,priority:1"`
	CreatedAt  time.Time `gorm:"not null;default:now()"`
}

func (ListingContactReveal) TableName() string { return "listing_contact_reveals" }

var (
	// ErrContactNotAvailable: no visible, active post with a contact
	// number has that slug.
	ErrContactNotAvailable = errors.New("jobqueue: no contact number for this listing")
	// ErrContactRevealLimit: the seeker revealed the most listings allowed
	// in the last 24 hours.
	ErrContactRevealLimit = errors.New("jobqueue: contact reveal limit reached")
	// ErrContactRevealNetworkLimit: the caller's network revealed the most
	// numbers allowed in the last 24 hours (many accounts, one scraper).
	ErrContactRevealNetworkLimit = errors.New("jobqueue: contact reveal limit reached for this network")
)

// contactRevealWindow is the window RevealPostContact's limit counts in.
const contactRevealWindow = 24 * time.Hour

// RevealPostContact returns the contact number and method of the post at
// slug for the signed-in seeker profileID, while the post is listed,
// visible and active (ErrContactNotAvailable otherwise). A seeker can
// reveal at most perDayLimit distinct listings in 24 hours
// (ErrContactRevealLimit); revealing one again, or the poster's own post,
// does not count.
// RevealRequest is one seeker's request for a post's number.
type RevealRequest struct {
	ProfileID, Slug string
	// NetworkKey is the caller's network, hashed (NetworkKeyOf).
	NetworkKey string
	// PerProfileDay and PerNetworkDay are the 24-hour caps (0: none for
	// the network).
	PerProfileDay, PerNetworkDay int
}

// NetworkKeyOf is the network of an IP address, keyed with secret
// (HMAC-SHA256): the address for IPv4, its /64 for IPv6 (one subscriber's
// block). It is "" when ip is invalid or secret is empty (no network cap):
// an unkeyed hash of the small IPv4 space could be reversed.
func NetworkKeyOf(secret []byte, ip string) string {
	if len(secret) == 0 {
		return ""
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return ""
	}
	addr = addr.Unmap()
	key := addr.String()
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			key = p.String()
		}
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write([]byte("contact-reveal:" + key))
	return hex.EncodeToString(mac.Sum(nil))
}

// ContactRevealRetention is how long a reveal is kept: it bounds the daily
// caps (24 h) and the "people who viewed your number" count of a post,
// which runs at most 30 days plus renewals.
const ContactRevealRetention = 90 * 24 * time.Hour

// PurgeContactReveals deletes reveals older than ContactRevealRetention
// (who looked at which number, and from which network).
func (s *Store) PurgeContactReveals(ctx context.Context, now time.Time) (int64, error) {
	res := s.product()(ctx, false).WithContext(ctx).
		Where("revealed_at < ?", now.Add(-ContactRevealRetention)).Delete(&ListingContactReveal{})
	if res.Error != nil {
		return 0, fmt.Errorf("purge contact reveals: %w", res.Error)
	}
	return res.RowsAffected, nil
}

func (s *Store) RevealPostContact(ctx context.Context, req RevealRequest) (phone, method string, err error) {
	profileID, slug, perDayLimit := req.ProfileID, req.Slug, req.PerProfileDay
	if profileID == "" || slug == "" {
		return "", "", ErrContactNotAvailable
	}
	err = s.product()(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var rows []struct {
			CanonicalID     string
			ContactPhone    string
			ContactMethod   string
			PosterProfileID string
		}
		if err := tx.Raw(`SELECT o.canonical_id, el.contact_phone, el.contact_method, el.poster_profile_id
			FROM opportunities o JOIN employer_listings el ON el.job_id = o.canonical_id
			WHERE o.slug = ? AND o.source_id = ? AND el.listed AND el.contact_phone <> '' AND `+liveSQL("o"),
			slug, EmployerSourceID).Scan(&rows).Error; err != nil {
			return fmt.Errorf("read post contact: %w", err)
		}
		if len(rows) != 1 {
			return ErrContactNotAvailable
		}
		r := rows[0]
		phone, method = r.ContactPhone, r.ContactMethod
		if r.PosterProfileID == profileID {
			return nil
		}
		// One seeker's reveals are counted one at a time.
		if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, "contact_reveal:"+profileID).Error; err != nil {
			return fmt.Errorf("lock contact reveals: %w", err)
		}
		since := time.Now().UTC().Add(-contactRevealWindow)
		var c struct {
			Recent int64
			Again  int64
		}
		if err := tx.Raw(`SELECT
				count(*) FILTER (WHERE canonical_id <> ?) AS recent,
				count(*) FILTER (WHERE canonical_id = ?) AS again
			FROM listing_contact_reveals WHERE profile_id = ? AND revealed_at > ?`,
			r.CanonicalID, r.CanonicalID, profileID, since).Scan(&c).Error; err != nil {
			return fmt.Errorf("count contact reveals: %w", err)
		}
		if c.Again > 0 {
			return nil
		}
		if c.Recent >= int64(perDayLimit) {
			return ErrContactRevealLimit
		}
		if req.NetworkKey != "" && req.PerNetworkDay > 0 {
			// Many accounts on one network (a scraper rotating sign-ins):
			// capped together. Mobile carriers share addresses (CGNAT), so
			// the cap is set well above one person's use.
			if err := tx.Exec(`SELECT pg_advisory_xact_lock(hashtextextended(?, 0))`, "contact_reveal_net:"+req.NetworkKey).Error; err != nil {
				return fmt.Errorf("lock network reveals: %w", err)
			}
			var n int64
			if err := tx.Raw(`SELECT count(*) FROM listing_contact_reveals WHERE network_key = ? AND revealed_at > ?`,
				req.NetworkKey, since).Scan(&n).Error; err != nil {
				return fmt.Errorf("count network reveals: %w", err)
			}
			if n >= int64(req.PerNetworkDay) {
				return ErrContactRevealNetworkLimit
			}
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "profile_id"}, {Name: "canonical_id"}},
			DoUpdates: clause.Assignments(map[string]any{"revealed_at": time.Now().UTC(), "network_key": req.NetworkKey}),
		}).Create(&ListingContactReveal{
			ID: xid.New().String(), ProfileID: profileID, CanonicalID: r.CanonicalID, RevealedAt: time.Now().UTC(),
			NetworkKey: req.NetworkKey,
		}).Error; err != nil {
			return fmt.Errorf("record contact reveal: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return phone, method, nil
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
	JobID   string `json:"id"`
	Slug    string `json:"slug,omitempty"`
	State   string `json:"state"`
	Reveals int    `json:"reveals"`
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
		Reveals         int
	}
	if err := s.product()(ctx, true).WithContext(ctx).Raw(`SELECT el.job_id, el.poster_profile_id, el.listed,
			o.slug, o.hidden, o.hidden_reason, `+liveSQL("o")+` AS live,
			(SELECT count(*) FROM listing_contact_reveals r WHERE r.canonical_id = el.job_id) AS reveals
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
		st := PostStatus{JobID: r.JobID, Reveals: r.Reveals, State: PostStatePending}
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
