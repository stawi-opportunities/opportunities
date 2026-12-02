package business

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/pagetoken"
	"github.com/stawi-opportunities/opportunities/pkg/roles"
)

// Default post limits.
const (
	DefaultPostsPerDay      = 3
	DefaultOpenPostsMax     = 10
	DefaultPostsGlobalDaily = 500
	// PostEditsPerDay caps edits per post in 24 hours (each one republishes
	// the listing and may re-run review).
	PostEditsPerDay = 10
)

// PostingConfig is what a caller can do with posts.
type PostingConfig struct {
	Enabled bool
	// Blocker is why the caller cannot post yet ("phone_required"), or "".
	Blocker        string
	VerifiedPhones []string
	Limits         repository.PostLimits
}

// postLimits are the configured limits with defaults filled in.
func (s *Service) postLimits() repository.PostLimits {
	l := s.PostLimits
	l.PerPosterPerDay = orDefault(l.PerPosterPerDay, DefaultPostsPerDay)
	l.OpenPerPoster = orDefault(l.OpenPerPoster, DefaultOpenPostsMax)
	l.GlobalPerDay = orDefault(l.GlobalPerDay, DefaultPostsGlobalDaily)
	return l
}

// posting returns the caller's profile id when posting is available to
// them: posts are configured and the caller's token is a Stawi CV token
// (its partition is the one posts live in).
func (s *Service) posting(ctx context.Context) (string, error) {
	if s.Posts == nil {
		return "", fmt.Errorf("%w: posting is not available", models.ErrPrecondition)
	}
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return "", err
	}
	reg := s.Posts.Registry()
	if reg.TenantID == "" || reg.PartitionID == "" || sc.TenantID != reg.TenantID || sc.PartitionID != reg.PartitionID {
		return "", fmt.Errorf("%w: posting is available to Stawi CV accounts only", models.ErrPrecondition)
	}
	return sc.ProfileID, nil
}

// verifiedPhones is the caller's verified phone numbers, E.164.
func (s *Service) verifiedPhones(ctx context.Context, profileID, country string) ([]string, error) {
	if s.Emails == nil {
		return nil, fmt.Errorf("%w: phone check not configured", models.ErrUnavailable)
	}
	v, err := s.Emails.VerifiedContacts(ctx, profileID)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(v.Phones))
	for _, p := range v.Phones {
		if n, ok := NormalizePhone(p, country); ok && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// GetPostingConfig says whether the caller can post and the limits.
func (s *Service) GetPostingConfig(ctx context.Context) (PostingConfig, error) {
	profileID, err := s.posting(ctx)
	if err != nil {
		if errors.Is(err, models.ErrPrecondition) {
			return PostingConfig{}, nil
		}
		return PostingConfig{}, err
	}
	// Verified numbers are international (E.164); a number stored the local
	// way cannot be read without its country and is not offered here.
	phones, err := s.verifiedPhones(ctx, profileID, "")
	if err != nil {
		return PostingConfig{}, err
	}
	cfg := PostingConfig{Enabled: true, VerifiedPhones: phones, Limits: s.postLimits()}
	if len(phones) == 0 {
		cfg.Blocker = "phone_required"
	}
	return cfg, nil
}

// requireOwnPhone checks the contact number is one of the caller's
// verified phones: a poster can publish only their own number.
func (s *Service) requireOwnPhone(ctx context.Context, profileID string, c PostContent) error {
	phones, err := s.verifiedPhones(ctx, profileID, c.Country)
	if err != nil {
		return err
	}
	if len(phones) == 0 {
		return fmt.Errorf("%w: sign in with your phone number to post a job", models.ErrForbidden)
	}
	if !slices.Contains(phones, c.ContactPhone) {
		return fmt.Errorf("%w: the contact number must be the phone number you signed in with", models.ErrForbidden)
	}
	return nil
}

// CreatePost posts a job for the caller: it is published at once, and the
// catalog decides whether it waits for review.
func (s *Service) CreatePost(ctx context.Context, in PostInput, durationDays int32) (*repository.PostedJob, error) {
	profileID, err := s.posting(ctx)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	c, err := ValidatePost(in, now)
	if err != nil {
		return nil, err
	}
	days, err := validDuration(durationDays)
	if err != nil {
		return nil, err
	}
	if err := s.requireOwnPhone(ctx, profileID, c); err != nil {
		return nil, err
	}
	j := &models.Job{
		Status: models.JobStatusOpen, Visibility: models.VisibilityPublished,
		Origin: models.OriginPost, PublishedAt: &now, ListingRevision: 1,
	}
	j.ID = util.IDString()
	j.OpportunityID = j.ID
	p := &models.Post{PosterProfileID: profileID, ExpiresAt: now.AddDate(0, 0, days)}
	applyContent(j, p, c)
	pj := repository.PostedJob{Job: j, Post: p}
	msg, err := s.postListingMessage(pj, c, true, "")
	if err != nil {
		return nil, err
	}
	if err := s.Posts.Create(ctx, pj, msg, s.postLimits(), now); err != nil {
		return nil, err
	}
	return &pj, nil
}

// applyContent copies validated content onto the job and post.
func applyContent(j *models.Job, p *models.Post, c PostContent) {
	j.Title, j.Description, j.Location, j.EmployerName = c.Title, c.Description, c.Town, c.BusinessName
	p.Occupation, p.Country = c.Occupation, c.Country
	p.PayMin, p.PayMax, p.PayCurrency, p.PayPeriod = c.PayMin, c.PayMax, c.PayCurrency, c.PayPeriod
	p.EmploymentType, p.StartDate = c.EmploymentType, c.StartDate
	p.ContactPhone, p.ContactMethod = c.ContactPhone, c.ContactMethod
	// The scam check reads every public field (a fee demand in the town or
	// business name is as public as in the description).
	p.HoldReason = crawlaccept.HoldReason(c.Title,
		strings.Join([]string{c.Description, c.Occupation, c.Town, c.BusinessName}, "\n\n"))
}

// contentOf is the stored content of a post.
func contentOf(pj repository.PostedJob) PostContent {
	j, p := pj.Job, pj.Post
	return PostContent{
		Occupation: p.Occupation, Title: j.Title, Description: j.Description, Town: j.Location, Country: p.Country,
		PayMin: p.PayMin, PayMax: p.PayMax, PayCurrency: p.PayCurrency, PayPeriod: p.PayPeriod,
		EmploymentType: p.EmploymentType, StartDate: p.StartDate,
		ContactPhone: p.ContactPhone, ContactMethod: p.ContactMethod, BusinessName: j.EmployerName,
	}
}

// ListMyPosts is a page of the caller's posts, newest first.
func (s *Service) ListMyPosts(ctx context.Context, pageSize int32, pageToken string) ([]repository.PostedJob, string, error) {
	profileID, err := s.posting(ctx)
	if err != nil {
		return nil, "", err
	}
	page, size, err := pageOf(pageSize, pageToken)
	if err != nil {
		return nil, "", err
	}
	rows, err := s.Posts.ListForPoster(ctx, profileID, page)
	if err != nil {
		return nil, "", err
	}
	idList := make([]string, len(rows))
	for i, r := range rows {
		idList[i] = r.Job.ID
	}
	keep, next := pagetoken.Next(idList, size)
	return rows[:keep], next, nil
}

// GetMyPost is the caller's post id.
func (s *Service) GetMyPost(ctx context.Context, id string) (*repository.PostedJob, error) {
	profileID, err := s.posting(ctx)
	if err != nil {
		return nil, err
	}
	pj, err := s.Posts.Get(ctx, profileID, strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	if pj == nil {
		return nil, fmt.Errorf("%w: post", models.ErrNotFound)
	}
	return pj, nil
}

// UpdateMyPost replaces a running post's content.
func (s *Service) UpdateMyPost(ctx context.Context, id string, in PostInput) (*repository.PostedJob, error) {
	pj, err := s.GetMyPost(ctx, id)
	if err != nil {
		return nil, err
	}
	if pj.Post.ClosedReason != "" {
		return nil, fmt.Errorf("%w: only a running post can be edited", models.ErrPrecondition)
	}
	now := time.Now().UTC()
	if w := pj.Post.EditWindowStart; w == nil || now.Sub(*w) >= 24*time.Hour {
		pj.Post.EditWindowStart, pj.Post.EditsInWindow = &now, 0
	}
	if pj.Post.EditsInWindow >= PostEditsPerDay {
		return nil, fmt.Errorf("%w: at most %d edits a day per post; try again tomorrow", models.ErrRateLimited, PostEditsPerDay)
	}
	pj.Post.EditsInWindow++
	c, err := ValidatePost(in, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	// Checked on every edit: a number the poster no longer holds (removed
	// from their profile) cannot stay published through an edit.
	if err := s.requireOwnPhone(ctx, pj.Post.PosterProfileID, c); err != nil {
		return nil, err
	}
	applyContent(pj.Job, pj.Post, c)
	return s.savePost(ctx, *pj, c,
		[]string{"title", "description", "location", "employer_name"},
		[]string{"occupation", "country", "pay_min", "pay_max", "pay_currency", "pay_period", "employment_type",
			"start_date", "contact_phone", "contact_method", "hold_reason", "edit_window_start", "edits_in_window"}, "", 0)
}

// CloseMyPost takes the caller's post off the board for good.
func (s *Service) CloseMyPost(ctx context.Context, id string) (*repository.PostedJob, error) {
	pj, err := s.GetMyPost(ctx, id)
	if err != nil {
		return nil, err
	}
	if pj.Post.ClosedReason == models.PostClosedByPoster {
		return pj, nil
	}
	return s.closePost(ctx, *pj, models.PostClosedByPoster, time.Now().UTC())
}

func (s *Service) closePost(ctx context.Context, pj repository.PostedJob, reason string, now time.Time) (*repository.PostedJob, error) {
	wasListed := pj.Post.ClosedReason == ""
	pj.Post.ClosedReason, pj.Post.ClosedAt = reason, &now
	pj.Job.Status, pj.Job.Visibility = models.JobStatusClosed, models.VisibilityPrivate
	listingReason := models.ListingReasonClosed
	if reason == models.PostExpired {
		listingReason = models.ListingReasonExpired
	}
	if !wasListed {
		// Expired, now closed for good: nothing changes on the board.
		listingReason = ""
	}
	return s.savePost(ctx, pj, contentOf(pj), []string{"status", "visibility"},
		[]string{"closed_reason", "closed_at"}, listingReason, 0)
}

// Renewable reports whether a post can be renewed at now: running in its
// last 7 days, or expired up to 60 days ago.
func Renewable(p *models.Post, now time.Time) bool {
	switch p.ClosedReason {
	case "":
		return p.ExpiresAt.Sub(now) <= postRenewWindow
	case models.PostExpired:
		return now.Sub(p.ExpiresAt) <= postRenewAfterExpired
	}
	return false
}

// RenewMyPost runs the caller's post for days more from now.
func (s *Service) RenewMyPost(ctx context.Context, id string, durationDays int32) (*repository.PostedJob, error) {
	pj, err := s.GetMyPost(ctx, id)
	if err != nil {
		return nil, err
	}
	days, err := validDuration(durationDays)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	if !Renewable(pj.Post, now) {
		return nil, fmt.Errorf("%w: a post can be renewed in its last 7 days or up to 60 days after it expired", models.ErrPrecondition)
	}
	// The number goes back up: it must still be one of the poster's.
	if err := s.requireOwnPhone(ctx, pj.Post.PosterProfileID, contentOf(*pj)); err != nil {
		return nil, err
	}
	// Putting an expired post back up counts against the running limit.
	var reopenLimit int64
	if pj.Post.ClosedReason != "" {
		reopenLimit = s.postLimits().OpenPerPoster
	}
	pj.Post.ExpiresAt = now.AddDate(0, 0, days)
	pj.Post.ClosedReason, pj.Post.ClosedAt = "", nil
	pj.Post.Renewals++
	pj.Job.Status, pj.Job.Visibility = models.JobStatusOpen, models.VisibilityPublished
	return s.savePost(ctx, *pj, contentOf(*pj), []string{"status", "visibility"},
		[]string{"expires_at", "closed_reason", "closed_at", "renewals"}, "", reopenLimit)
}

// savePost writes the changed fields with the listing's new state: listed
// while the post runs, else unlisted with unlistReason ("" and not running:
// no listing change).
func (s *Service) savePost(ctx context.Context, pj repository.PostedJob, c PostContent, jobFields, postFields []string, unlistReason string, reopenLimit int64) (*repository.PostedJob, error) {
	listed := pj.Post.ClosedReason == ""
	var msg *models.OutboxMessage
	if listed || unlistReason != "" {
		pj.Job.ListingRevision++
		jobFields = append(jobFields, "listing_revision")
		var err error
		if msg, err = s.postListingMessage(pj, c, listed, unlistReason); err != nil {
			return nil, err
		}
	}
	if err := s.Posts.Save(ctx, pj, jobFields, postFields, msg, reopenLimit); err != nil {
		return nil, err
	}
	return &pj, nil
}

// postListingMessage is the post's listing state at its revision.
func (s *Service) postListingMessage(pj repository.PostedJob, c PostContent, listed bool, reason string) (*models.OutboxMessage, error) {
	j, p := pj.Job, pj.Post
	ev := eventsv1.EmployerListingV1{
		JobID: j.ID, TenantID: s.Posts.Registry().TenantID, PartitionID: s.Posts.Registry().PartitionID,
		Revision: j.ListingRevision, Listed: listed, Reason: reason,
		Title: j.Title, Description: listingDescription(j.Description, p.Occupation),
		Location: j.Location, EmployerName: j.EmployerName,
		ApplyURLTemplate: strings.TrimRight(s.SiteBaseURL, "/") + "/jobs/{slug}/#contact",
		Post: &eventsv1.PostListingV1{
			PosterProfileID: p.PosterProfileID, Occupation: p.Occupation, Country: p.Country, City: j.Location,
			PayMin: p.PayMin, PayMax: p.PayMax, PayCurrency: p.PayCurrency, PayPeriod: p.PayPeriod,
			EmploymentType: p.EmploymentType, ExpiresAt: p.ExpiresAt.UTC().Format(time.RFC3339),
			ContactPhone: p.ContactPhone, ContactMethod: p.ContactMethod,
			HoldReason: p.HoldReason, ContentHash: contentHash(c),
		},
	}
	if p.StartDate != nil {
		ev.Post.StartDate = p.StartDate.Format(time.DateOnly)
	}
	if j.PublishedAt != nil {
		ev.PublishedAt = j.PublishedAt.UTC().Format(time.RFC3339)
	}
	raw, err := json.Marshal(ev)
	if err != nil {
		return nil, fmt.Errorf("ats: encode post listing: %w", err)
	}
	return &models.OutboxMessage{
		Kind:           models.OutboxKindListing,
		PayloadJSON:    string(raw),
		Status:         models.OutboxPending,
		IdempotencyKey: "listing:" + j.ID + ":" + strconv.FormatInt(j.ListingRevision, 10),
	}, nil
}

// listingDescription is the post's text with the occupation's names in
// English and Swahili, so search and matching find it by either.
func listingDescription(description, occupation string) string {
	names := append([]string{occupation}, roles.Equivalents(occupation)...)
	return strings.TrimSpace(description) + "\n\n" + strings.Join(names, " · ")
}

// ExpirePosts closes every running post whose expiry passed (up to batch),
// taking them off the board. It returns how many it closed.
func (s *Service) ExpirePosts(ctx context.Context, batch int) (int, error) {
	if s.Posts == nil {
		return 0, nil
	}
	now := time.Now().UTC()
	due, err := s.Posts.DueForExpiry(ctx, now, batch)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, pj := range due {
		if _, err := s.closePost(ctx, pj, models.PostExpired, now); err != nil {
			// A poster's concurrent edit wins; the next sweep retries.
			util.Log(ctx).WithError(err).WithField("job_id", pj.Job.ID).Warn("ats: post not expired; retried next sweep")
			continue
		}
		n++
	}
	return n, nil
}
