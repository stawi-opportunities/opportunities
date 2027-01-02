package jobqueue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lib/pq"
	"github.com/rs/xid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
	"github.com/stawi-opportunities/opportunities/pkg/publish"
)

// EmployerSourceID is the source of listings employers post through Stawi
// CV Hire (the ATS). A Hire listing carries attributes.employer_verified =
// true only while the workspace passes the ATS employer verification checks
// (EmployerListingV1.Company.Verified); revocation clears the badge. It is
// never crawled: no source row, recipe or reconcile touches it.
const EmployerSourceID = "stawi-hire"

// EmployerListingRecord is the catalog's view of one ATS job: which
// listing it is and the newest listing revision applied, so an older or
// repeated message (queue redelivery, reordering) never wins.
type EmployerListingRecord struct {
	// JobID is the ATS job id; it is also the listing's canonical_id.
	JobID       string    `gorm:"primaryKey;type:varchar(20)"`
	TenantID    string    `gorm:"type:varchar(50);not null;index"`
	PartitionID string    `gorm:"type:varchar(50);not null"`
	Revision    int64     `gorm:"not null"`
	Listed      bool      `gorm:"not null"`
	CreatedAt   time.Time `gorm:"not null;default:now()"`
	UpdatedAt   time.Time `gorm:"not null;default:now()"`
	// PosterProfileID is the poster of a free post ("" for a Hire job); the
	// review hold (trusted posters) and the poster's status view key on it.
	PosterProfileID string `gorm:"type:varchar(50);not null;default:'';index"`
	// The contact_phone and contact_method columns that once held a post's
	// private contact are no longer written (seekers apply on the site);
	// they keep their '' defaults and are dropped in a later migration.
	// ContentHash fingerprints the post's public text; a change re-checks
	// its content hold.
	ContentHash string `gorm:"type:varchar(64);not null;default:''"`
	// ApprovedAt is when a moderator first released the listing (admin
	// unhide); approved posts make their poster trusted.
	ApprovedAt *time.Time
	// EmbedPending: a listed revision is waiting to be embedded; the worker
	// clears it once the embed is queued (only while the listing is visible).
	EmbedPending bool `gorm:"not null;default:false;index:employer_listings_embed_pending_idx,where:embed_pending"`
}

func (EmployerListingRecord) TableName() string { return "employer_listings" }

// Hidden reasons an employer listing can carry.
const (
	HiddenEmployerUnlisted = domain.HiddenEmployerUnlisted
	HiddenEmployerClosed   = domain.HiddenEmployerClosed
	HiddenEmployerExpired  = domain.HiddenEmployerExpired
	// PostReviewHiddenReason holds a free post from a poster who is not
	// trusted yet until a moderator approves it (admin unhide).
	PostReviewHiddenReason = "held: new poster review"
)

// heldReasonPrefix starts every hold reason (HeldHiddenReason,
// PostReviewHiddenReason): a listing waiting for review, not removed.
const heldReasonPrefix = "held:"

// employerHiddenReasons are the reasons the employer (or poster) itself
// hides a listing with; any other hidden reason is a moderator's or a hold.
var employerHiddenReasons = []string{HiddenEmployerUnlisted, HiddenEmployerClosed, HiddenEmployerExpired}

func isEmployerHiddenReason(r string) bool { return slices.Contains(employerHiddenReasons, r) }

func isHeldReason(r string) bool { return strings.HasPrefix(r, heldReasonPrefix) }

// PostApplyChannel is attributes.apply_channel of a free post: seekers
// call or WhatsApp the poster (no in-site application).
const PostApplyChannel = "stawi_post"

// DefaultPostTrustedAfterApprovals is how many approved posts make a poster
// trusted when WithPostTrustedAfterApprovals is not set.
const DefaultPostTrustedAfterApprovals = 1

// WithPostTrustedAfterApprovals sets how many of a poster's other posts a
// moderator must have approved before the poster's new posts publish
// without review (POSTS_TRUSTED_AFTER_APPROVALS); 0 holds every new post.
func (s *Store) WithPostTrustedAfterApprovals(n int) *Store {
	if s != nil {
		n = max(n, 0)
		s.postTrustedAfterApprovals = &n
	}
	return s
}

func (s *Store) postTrustThreshold() int {
	if s == nil || s.postTrustedAfterApprovals == nil {
		return DefaultPostTrustedAfterApprovals
	}
	return *s.postTrustedAfterApprovals
}

// heldNoticeDue: the listing has just become held (it was new, visible, or
// hidden for another reason), so the moderators are told. A listing already
// waiting for review is not announced again.
func heldNoticeDue(cur *employerOpportunity, hidden bool, reason string) bool {
	return hidden && isHeldReason(reason) && !cur.held()
}

// ErrInvalidEmployerListing means a message cannot be applied (bad ids).
var ErrInvalidEmployerListing = errors.New("jobqueue: invalid employer listing")

// EmployerListingResult reports what ApplyEmployerListing did: Applied is
// false for an older or repeated revision; Visible is true when the
// listing is public after the change (listed and neither held nor
// moderator-hidden), the only state in which it may be embedded.
type EmployerListingResult struct {
	Applied bool
	Visible bool
}

// validatePost checks a post's private fields and returns its deadline.
func validatePost(p *eventsv1.PostListingV1) (time.Time, error) {
	if strings.TrimSpace(p.PosterProfileID) == "" {
		return time.Time{}, fmt.Errorf("%w: a post needs its poster", ErrInvalidEmployerListing)
	}
	expires, err := time.Parse(time.RFC3339, p.ExpiresAt)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: expires_at must be RFC3339", ErrInvalidEmployerListing)
	}
	// A post ends at its exact instant, never at the end of the day.
	return domain.ExactDeadline(expires.UTC()), nil
}

// employerOpportunity is the opportunities row of an employer listing as
// the visibility decision reads it.
type employerOpportunity struct {
	Slug         string
	SourceID     *string
	Hidden       bool
	HiddenReason *string
}

func (o *employerOpportunity) reason() string {
	if o == nil || !o.Hidden || o.HiddenReason == nil {
		return ""
	}
	return *o.HiddenReason
}

// moderated: a moderator hid the listing (not a hold, not the employer).
func (o *employerOpportunity) moderated() bool {
	r := o.reason()
	return o != nil && o.Hidden && !isHeldReason(r) && !isEmployerHiddenReason(r)
}

func (o *employerOpportunity) held() bool { return o != nil && o.Hidden && isHeldReason(o.reason()) }

// ApplyEmployerListing makes the public catalog match one ATS job state.
// A listed job is upserted as an active job listing whose canonical_id is
// the job id (so the public page and the candidate apply call share one
// id); an unlisted, closed or expired job is hidden. A message whose
// revision is not newer than the applied one is skipped (Applied false).
// A listing a moderator hid (any other hidden reason) stays hidden when
// the employer republishes it.
//
// A free post (l.Post set) is decided under the same lock: a moderator's
// hide stays; a content hold on a new or changed post holds it
// (HeldHiddenReason); a new post, or one still held, from a poster who is
// not trusted waits for review (PostReviewHiddenReason); otherwise it is
// visible.
func (s *Store) ApplyEmployerListing(ctx context.Context, l eventsv1.EmployerListingV1) (EmployerListingResult, error) {
	var out EmployerListingResult
	if _, perr := xid.FromString(l.JobID); perr != nil || l.TenantID == "" || l.PartitionID == "" || l.Revision <= 0 {
		return out, fmt.Errorf("%w: job_id must be an xid with tenant, partition and a positive revision", ErrInvalidEmployerListing)
	}
	if l.Listed && (strings.TrimSpace(l.Title) == "" || strings.TrimSpace(l.ApplyURLTemplate) == "") {
		return out, fmt.Errorf("%w: a listed job needs a title and an apply URL", ErrInvalidEmployerListing)
	}
	var deadline time.Time
	if l.Post != nil {
		d, err := validatePost(l.Post)
		if err != nil {
			return out, err
		}
		deadline = d
	}
	err := s.product()(ctx, false).WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Serialise every message of this job, including the first ones,
		// with an optimistic guard on the listing and its outlet row.
		if err := dataguard.Claim(tx, "employer_listing:"+l.JobID, "opportunity:"+l.JobID); err != nil {
			return fmt.Errorf("claim employer listing: %w", err)
		}
		var prior EmployerListingRecord
		res := tx.Where("job_id = ?", l.JobID).Limit(1).Find(&prior)
		if res.Error != nil {
			return fmt.Errorf("read employer listing: %w", res.Error)
		}
		known := res.RowsAffected == 1
		if known {
			if prior.TenantID != l.TenantID || prior.PartitionID != l.PartitionID {
				return fmt.Errorf("%w: job %s belongs to another workspace", ErrInvalidEmployerListing, l.JobID)
			}
			if l.Revision <= prior.Revision {
				return nil
			}
		}
		// Read the current opportunity visibility; the upsert below preserves
		// a moderator's hide made concurrently instead of overwriting it.
		var rows []employerOpportunity
		if err := tx.Raw(`SELECT slug, source_id, hidden, hidden_reason FROM opportunities WHERE canonical_id = ?`,
			l.JobID).Scan(&rows).Error; err != nil {
			return fmt.Errorf("read employer listing: %w", err)
		}
		var cur *employerOpportunity
		if len(rows) == 1 {
			cur = &rows[0]
			if cur.SourceID == nil || *cur.SourceID != EmployerSourceID {
				return fmt.Errorf("%w: id %s belongs to another source", ErrInvalidEmployerListing, l.JobID)
			}
		}
		if l.Listed {
			hidden, reason, err := s.employerVisibility(tx, l, prior, known, cur)
			if err != nil {
				return err
			}
			if err := upsertEmployerListing(tx, l, cur, hidden, reason, deadline); err != nil {
				return err
			}
			if heldNoticeDue(cur, hidden, reason) {
				if err := enqueueHeldNotice(tx, l, cur, reason); err != nil {
					return err
				}
			}
			out.Visible = !hidden
		} else if err := hideEmployerListing(tx, l); err != nil {
			return err
		}
		if err := recordEmployerListing(tx, l); err != nil {
			return err
		}
		out.Applied = true
		return nil
	})
	if err != nil {
		return EmployerListingResult{}, fmt.Errorf("apply employer listing %s rev %d: %w", l.JobID, l.Revision, err)
	}
	return out, nil
}

// employerVisibility decides whether a listed revision is hidden, and why.
func (s *Store) employerVisibility(tx *gorm.DB, l eventsv1.EmployerListingV1, prior EmployerListingRecord, known bool,
	cur *employerOpportunity,
) (hidden bool, reason string, err error) {
	if l.Post == nil {
		// A Hire job: a moderator's hide (or a hold) stays; the employer's
		// own hide is lifted.
		if cur != nil && cur.Hidden && !isEmployerHiddenReason(cur.reason()) {
			return true, cur.reason(), nil
		}
		return false, "", nil
	}
	if cur.moderated() {
		return true, cur.reason(), nil
	}
	isNew := cur == nil
	held := cur.held()
	changed := known && prior.ContentHash != l.Post.ContentHash
	if l.Post.HoldReason != "" && (isNew || changed || held) {
		return true, HeldHiddenReason(l.Post.HoldReason), nil
	}
	// A content hold (scam or discriminatory) is released by a moderator
	// only: editing the text that tripped it does not put the post up,
	// whoever the poster is.
	if held && cur.reason() != PostReviewHiddenReason {
		return true, cur.reason(), nil
	}
	if isNew || held {
		trusted, err := s.posterTrusted(tx, l.Post.PosterProfileID, l.JobID)
		if err != nil {
			return false, "", err
		}
		if !trusted {
			return true, PostReviewHiddenReason, nil
		}
	}
	return false, "", nil
}

// posterTrusted: at least the threshold of the poster's other posts were
// approved by a moderator, and none of the poster's posts is currently
// removed by one.
func (s *Store) posterTrusted(tx *gorm.DB, posterID, jobID string) (bool, error) {
	threshold := s.postTrustThreshold()
	if threshold <= 0 {
		return false, nil
	}
	var c struct {
		Approved int64
		Removed  int64
	}
	if err := tx.Raw(`SELECT
			count(*) FILTER (WHERE el.approved_at IS NOT NULL AND el.job_id <> ?) AS approved,
			count(*) FILTER (WHERE `+moderatedEmployerSQL("o")+`) AS removed
		FROM employer_listings el LEFT JOIN opportunities o ON o.canonical_id = el.job_id
		WHERE el.poster_profile_id = ?`, jobID, posterID).Scan(&c).Error; err != nil {
		return false, fmt.Errorf("read poster history: %w", err)
	}
	return c.Approved >= int64(threshold) && c.Removed == 0, nil
}

// moderatedEmployerSQL is "a moderator hid this employer listing" for the
// opportunities alias a (not a hold, not the employer's own hide).
func moderatedEmployerSQL(a string) string {
	quoted := make([]string, len(employerHiddenReasons))
	for i, r := range employerHiddenReasons {
		quoted[i] = "'" + r + "'"
	}
	return "(COALESCE(" + a + ".hidden, false) AND COALESCE(" + a + ".hidden_reason,'') NOT LIKE '" + heldReasonPrefix +
		"%' AND COALESCE(" + a + ".hidden_reason,'') NOT IN (" + strings.Join(quoted, ",") + "))"
}

// recordEmployerListing stores the applied revision and, for a post, its
// private fields. A listed revision is marked for embedding (its content
// may have changed); the worker embeds it once it is visible.
func recordEmployerListing(tx *gorm.DB, l eventsv1.EmployerListingV1) error {
	rec := EmployerListingRecord{
		JobID: l.JobID, TenantID: l.TenantID, PartitionID: l.PartitionID,
		Revision: l.Revision, Listed: l.Listed, EmbedPending: l.Listed,
	}
	updates := map[string]any{"revision": l.Revision, "listed": l.Listed, "embed_pending": l.Listed, "updated_at": time.Now().UTC()}
	if p := l.Post; p != nil {
		rec.PosterProfileID, rec.ContentHash = p.PosterProfileID, p.ContentHash
		updates["poster_profile_id"] = p.PosterProfileID
		updates["content_hash"] = p.ContentHash
	}
	if err := tx.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "job_id"}},
		DoUpdates: clause.Assignments(updates),
	}).Create(&rec).Error; err != nil {
		return fmt.Errorf("record employer listing: %w", err)
	}
	return nil
}

// postAttributeKeys are the attributes a post's revision owns: they are
// removed before the new revision's are merged, so a dropped value (pay
// period, start date) does not linger.
var postAttributeKeys = []string{
	"employer_verified", "apply_channel", "ats_job_id", "salary_period", "occupation",
	"start_date", "contact_method", "poster", "categories",
}

// companyAttributeKeys are the public brand attributes a Hire job's
// listing owns; they are removed before the revision's are merged, so a
// logo or description the employer cleared does not linger.
var companyAttributeKeys = []string{
	"company_profile_id", "logo_url", "company_profile", "company_website",
	"company_industry", "company_country", "company_city",
}

func employerAttributes(l eventsv1.EmployerListingV1) (attrs map[string]any, replaced []string) {
	p := l.Post
	if p == nil {
		verified := l.Company != nil && l.Company.Verified
		attrs = map[string]any{
			"employer_verified": verified,
			"apply_channel":     "stawi_hire",
			"ats_job_id":        l.JobID,
		}
		if c := l.Company; c != nil {
			if v := strings.TrimSpace(c.ProfileID); v != "" {
				attrs["company_profile_id"] = v
			}
			if v := strings.TrimSpace(c.LogoURL); v != "" {
				attrs["logo_url"] = v
			}
			if v := strings.TrimSpace(c.Description); v != "" {
				attrs["company_profile"] = v
			}
			if v := strings.TrimSpace(c.Website); v != "" {
				attrs["company_website"] = v
			}
			if v := strings.TrimSpace(c.Industry); v != "" {
				attrs["company_industry"] = v
			}
			if v := strings.TrimSpace(c.Country); v != "" {
				attrs["company_country"] = v
			}
			if v := strings.TrimSpace(c.City); v != "" {
				attrs["company_city"] = v
			}
		}
		return attrs, companyAttributeKeys
	}
	attrs = map[string]any{
		"employer_verified": false,
		"apply_channel":     PostApplyChannel,
		"ats_job_id":        l.JobID,
		"poster":            "business",
	}
	if strings.TrimSpace(l.EmployerName) == "" {
		attrs["poster"] = "household"
	}
	if p.PayPeriod != "" && (p.PayMin > 0 || p.PayMax > 0) {
		attrs["salary_period"] = p.PayPeriod
	}
	if v := strings.TrimSpace(p.Occupation); v != "" {
		attrs["occupation"] = v
	}
	if v := strings.TrimSpace(p.StartDate); v != "" {
		attrs["start_date"] = v
	}
	// The occupation the poster picked names the role best; the title
	// (and what CategoryTexts adds) is the fallback.
	texts := append([]string{strings.TrimSpace(p.Occupation)}, opportunity.CategoryTexts("job", strings.TrimSpace(l.Title), attrs)...)
	if c := opportunity.ClassifyCategory("job", texts...); c != "" {
		attrs["categories"] = []string{c}
	}
	return attrs, postAttributeKeys
}

// enqueueHeldNotice queues the notice that listing l (just upserted in tx)
// has been held for review, keyed on the hold itself (its held_at), so a
// redelivery of the hold, at any revision, queues nothing more.
func enqueueHeldNotice(tx *gorm.DB, l eventsv1.EmployerListingV1, cur *employerOpportunity, reason string) error {
	var row struct{ HeldAt *time.Time }
	if err := tx.Raw(`SELECT held_at FROM opportunities WHERE canonical_id = ?`, l.JobID).Scan(&row).Error; err != nil {
		return fmt.Errorf("read held_at: %w", err)
	}
	return postreview.EnqueueHeld(tx, postreview.Held{
		JobID: l.JobID, HeldAt: row.HeldAt, Revision: l.Revision, Slug: employerSlug(l, cur), Title: l.Title, Reason: reason,
	})
}

// employerSlug is the listing's slug: fixed when the listing is first
// created (so a title edit does not move the public page).
func employerSlug(l eventsv1.EmployerListingV1, cur *employerOpportunity) string {
	if cur != nil {
		return cur.Slug
	}
	return makeSlug("job", l.Title, l.EmployerName, l.JobID)
}

func upsertEmployerListing(tx *gorm.DB, l eventsv1.EmployerListingV1, cur *employerOpportunity, hidden bool, reason string,
	deadline time.Time,
) error {
	const kind = "job"
	id := l.JobID
	slug := employerSlug(l, cur)
	applyURL := strings.ReplaceAll(l.ApplyURLTemplate, "{slug}", slug)
	posted := time.Now().UTC()
	if t, err := time.Parse(time.RFC3339, l.PublishedAt); err == nil {
		posted = t.UTC()
	}
	attrMap, replaced := employerAttributes(l)
	attrs, err := json.Marshal(attrMap)
	if err != nil {
		return fmt.Errorf("marshal attributes: %w", err)
	}
	location := strings.TrimSpace(l.Location)
	remote := strings.Contains(strings.ToLower(location), "remote")
	if err := tx.Exec(`INSERT INTO opportunity_identities (hard_key, canonical_id) VALUES (?, ?)
		ON CONFLICT (hard_key) DO NOTHING`, "ats:"+id, id).Error; err != nil {
		return fmt.Errorf("employer listing identity: %w", err)
	}
	if err := tx.Exec(`INSERT INTO opportunities (
			canonical_id, slug, kind, source_id, title, description, issuing_entity, city, remote,
			apply_url, posted_at, status, first_seen_at, last_seen_at, attributes, hidden, hidden_reason)
		VALUES (?, ?, ?, ?, ?, NULLIF(?,''), NULLIF(?,''), NULLIF(?,''), ?, ?, ?, 'active', NOW(), NOW(), ?::jsonb, ?, NULLIF(?,''))
		ON CONFLICT (canonical_id) DO UPDATE SET
			title=EXCLUDED.title, description=EXCLUDED.description,
			issuing_entity=EXCLUDED.issuing_entity, city=EXCLUDED.city, remote=EXCLUDED.remote,
			apply_url=EXCLUDED.apply_url, posted_at=COALESCE(opportunities.posted_at, EXCLUDED.posted_at),
			status='active', last_seen_at=NOW(),
			attributes=(opportunities.attributes - ?::text[]) || EXCLUDED.attributes,
			hidden=CASE WHEN `+moderatedEmployerSQL("opportunities")+` THEN true ELSE EXCLUDED.hidden END,
			hidden_reason=CASE WHEN `+moderatedEmployerSQL("opportunities")+` THEN opportunities.hidden_reason ELSE EXCLUDED.hidden_reason END,
			updated_at=NOW()`,
		id, slug, kind, EmployerSourceID, strings.TrimSpace(l.Title), publish.DescriptionHTML(l.Description),
		strings.TrimSpace(l.EmployerName), location, remote, applyURL, posted, string(attrs), hidden, reason,
		pq.Array(replaced)).Error; err != nil {
		return fmt.Errorf("upsert employer listing: %w", err)
	}
	if p := l.Post; p != nil {
		if err := updatePostColumns(tx, id, p, deadline); err != nil {
			return err
		}
	}
	if err := tx.Exec(`INSERT INTO opportunity_sources
			(canonical_id, source_id, external_id, apply_url, first_seen_at, last_seen_at, active)
		VALUES (?, ?, ?, ?, NOW(), NOW(), true)
		ON CONFLICT (canonical_id, source_id, external_id) DO UPDATE SET
			apply_url=EXCLUDED.apply_url, last_seen_at=NOW(), active=true, inactive_after=NULL`,
		id, EmployerSourceID, id, applyURL).Error; err != nil {
		return fmt.Errorf("employer listing lineage: %w", err)
	}
	return nil
}

// updatePostColumns writes a post's structured public fields.
func updatePostColumns(tx *gorm.DB, id string, p *eventsv1.PostListingV1, deadline time.Time) error {
	var currency *string
	var amountMin, amountMax *float64
	if p.PayMin > 0 || p.PayMax > 0 {
		if c := strings.ToUpper(strings.TrimSpace(p.PayCurrency)); c != "" {
			currency = &c
		}
		if p.PayMin > 0 {
			v := float64(p.PayMin)
			amountMin = &v
		}
		if p.PayMax > 0 {
			v := float64(p.PayMax)
			amountMax = &v
		}
	}
	if err := tx.Exec(`UPDATE opportunities SET
			country=NULLIF(?,''), city=COALESCE(NULLIF(?,''), city), deadline=?,
			currency=?, amount_min=?, amount_max=?, employment_type=NULLIF(?,'')
		WHERE canonical_id = ?`,
		strings.ToUpper(strings.TrimSpace(p.Country)), strings.TrimSpace(p.City), deadline,
		currency, amountMin, amountMax, strings.TrimSpace(p.EmploymentType), id).Error; err != nil {
		return fmt.Errorf("post listing fields: %w", err)
	}
	return nil
}

func hideEmployerListing(tx *gorm.DB, l eventsv1.EmployerListingV1) error {
	reason := HiddenEmployerUnlisted
	switch l.Reason {
	case "closed":
		reason = HiddenEmployerClosed
	case "expired":
		reason = HiddenEmployerExpired
	}
	// A moderator's hide (or a hold) keeps its reason; otherwise the
	// employer's applies.
	if err := tx.Exec(`UPDATE opportunities SET hidden=true,
			hidden_reason=CASE WHEN hidden AND COALESCE(hidden_reason,'') NOT IN (?, ?, ?) THEN hidden_reason ELSE ? END,
			updated_at=NOW()
		WHERE canonical_id = ? AND source_id = ?`,
		HiddenEmployerUnlisted, HiddenEmployerClosed, HiddenEmployerExpired, reason, l.JobID, EmployerSourceID).Error; err != nil {
		return fmt.Errorf("hide employer listing: %w", err)
	}
	if err := tx.Exec(`UPDATE opportunity_sources SET active=false WHERE canonical_id = ? AND source_id = ?`,
		l.JobID, EmployerSourceID).Error; err != nil {
		return fmt.Errorf("deactivate employer listing lineage: %w", err)
	}
	return nil
}
