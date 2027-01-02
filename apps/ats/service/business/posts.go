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
	"github.com/stawi-opportunities/opportunities/pkg/billing"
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
	// DefaultPostsWaitingMax caps a poster's posts awaiting payment.
	DefaultPostsWaitingMax = 3
	// UnpaidPostRetention: a post still awaiting payment this long after
	// it was made is deleted (an abandoned checkout).
	UnpaidPostRetention = 7 * 24 * time.Hour
	// PostEditsPerDay caps edits per post in 24 hours (each one republishes
	// the listing and may re-run review).
	PostEditsPerDay = 10
)

// PostingConfig is what a caller can do with posts.
type PostingConfig struct {
	Enabled bool
	// Blocker is why the caller cannot post yet ("verification_required"),
	// or "".
	Blocker string
	// WorkspaceID is the caller's personal workspace ("" before a post).
	WorkspaceID string
	Limits      repository.PostLimits
	// FreePostAvailable: the caller has not had their free post.
	FreePostAvailable bool
	// Credits are the caller's unused paid posts by length in days.
	Credits map[int]int
	// PaidAvailable: paid posting (more jobs, longer lengths, renewals) can be
	// bought; false while payments are not wired.
	PaidAvailable bool
}

// BlockerVerificationRequired: the caller has no verified email or phone.
const BlockerVerificationRequired = "verification_required"

// postLimits are the configured limits with defaults filled in.
func (s *Service) postLimits() repository.PostLimits {
	l := s.PostLimits
	l.PerPosterPerDay = orDefault(l.PerPosterPerDay, DefaultPostsPerDay)
	l.OpenPerPoster = orDefault(l.OpenPerPoster, DefaultOpenPostsMax)
	l.GlobalPerDay = orDefault(l.GlobalPerDay, DefaultPostsGlobalDaily)
	l.WaitingPerPoster = orDefault(l.WaitingPerPoster, DefaultPostsWaitingMax)
	return l
}

// posting returns the caller's profile id when posting is available to
// them: posts are configured and the caller's token is a Stawi CV token.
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
	cfg := PostingConfig{Enabled: true, Limits: s.postLimits(), PaidAvailable: s.paymentsOn()}
	verified, err := s.isVerified(ctx, profileID)
	if err != nil {
		return PostingConfig{}, err
	}
	if !verified {
		cfg.Blocker = BlockerVerificationRequired
	}
	if cfg.FreePostAvailable, _, err = s.freePostAvailable(ctx, profileID); err != nil {
		return PostingConfig{}, err
	}
	ws, part, err := s.personalPartition(ctx, profileID)
	if err != nil {
		return PostingConfig{}, err
	}
	if ws != nil {
		cfg.WorkspaceID = ws.ID
		if cfg.Credits, err = s.Posts.UnusedCredits(ctx, part, profileID); err != nil {
			return PostingConfig{}, err
		}
	}
	return cfg, nil
}

// isVerified reports whether the caller has a verified email or phone (the
// rule for creating any workspace, so a post is traceable to a real
// person).
func (s *Service) isVerified(ctx context.Context, profileID string) (bool, error) {
	if s.Emails == nil {
		return false, fmt.Errorf("%w: contact check not configured", models.ErrUnavailable)
	}
	v, err := s.Emails.VerifiedContacts(ctx, profileID)
	if err != nil {
		return false, err
	}
	return len(v.Emails) > 0 || len(v.Phones) > 0, nil
}

// personalPartition is the poster's personal workspace and its partition,
// or a nil workspace when they have not posted yet.
func (s *Service) personalPartition(ctx context.Context, profileID string) (*models.Workspace, repository.Partition, error) {
	ws, err := s.FindPersonalWorkspace(ctx, profileID)
	if err != nil || ws == nil {
		return nil, repository.Partition{}, err
	}
	return ws, repository.Partition{TenantID: ws.DataTenantID, PartitionID: ws.DataPartitionID}, nil
}

// CreatePost posts a job for the caller for durationDays. It goes up at
// once when it is the caller's free post or an unused credit of that
// length pays for it (the catalog decides whether it waits for review);
// otherwise it waits for payment and the returned checkout is where the
// poster pays. draftToken, when the post came from a WhatsApp/SMS message,
// is the draft link: the checkout link is sent back there too.
//
// posts (0 or 1: just this one) is how many jobs the poster pays for at
// once: more than one always opens a checkout for all of them, this post
// uses one of the credits it grants and the rest wait for later posts.
//
// checkSimilar refuses a job the poster already has up or awaiting payment
// (repository.SimilarPostError), so they can go on with that one.
func (s *Service) CreatePost(ctx context.Context, in PostInput, durationDays, posts int32, draftToken string, checkSimilar bool) (*repository.PostedJob, *PostPayment, error) {
	profileID, err := s.posting(ctx)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	c, err := ValidatePost(in, now)
	if err != nil {
		return nil, nil, err
	}
	days, err := validDuration(durationDays)
	if err != nil {
		return nil, nil, err
	}
	jobs, err := jobCount(posts)
	if err != nil {
		return nil, nil, err
	}
	if durationDays == 0 {
		// No length picked: the free post while the poster has it, else
		// the paid default (the free length is not sold).
		if days, err = s.defaultNewPostDays(ctx, profileID); err != nil {
			return nil, nil, err
		}
	}
	limits := s.postLimits()
	// Checked here too (cheaply, before a workspace is made for a first
	// post); the create checks it again under its lock.
	if all, err := s.Posts.CountCreatedSince(ctx, now.Add(-24*time.Hour)); err != nil {
		return nil, nil, err
	} else if all >= limits.GlobalPerDay {
		return nil, nil, fmt.Errorf("%w: too many new posts today; try again tomorrow", models.ErrRateLimited)
	}
	// The first post makes the poster's personal Hire workspace (verified
	// email or phone required, like any workspace); every post is a job in
	// it, so applicants are managed in Hire.
	ws, _, err := s.PersonalWorkspace(ctx)
	if err != nil {
		return nil, nil, err
	}
	part := repository.Partition{TenantID: ws.DataTenantID, PartitionID: ws.DataPartitionID}
	j := &models.Job{Origin: models.OriginPost, ListingRevision: 1}
	j.ID = util.IDString()
	j.OpportunityID = j.ID
	j.TenantID, j.PartitionID = part.TenantID, part.PartitionID
	p := &models.Post{PosterProfileID: profileID, ExpiresAt: now.AddDate(0, 0, days)}
	applyContent(j, p, c)
	pj := repository.PostedJob{Job: j, Post: p, WorkspaceID: ws.ID}

	if checkSimilar {
		// Here before a checkout is opened; the create checks it again
		// under its lock.
		limits.RefuseSimilar = true
		if have, err := s.Posts.FindSimilar(ctx, part, pj, now); err != nil {
			return nil, nil, err
		} else if have != nil {
			return nil, nil, &repository.SimilarPostError{JobID: have.Job.ID}
		}
	}
	ent, payment, err := s.newPostEntitlement(ctx, profileID, part, days, jobs)
	if err != nil {
		return nil, nil, err
	}
	var msg *models.OutboxMessage
	if payment == nil {
		// Up now: the free post or a credit pays for it.
		p.Free = len(ent.FreeClaimKeys) > 0
		j.Status, j.Visibility, j.PublishedAt = models.JobStatusOpen, models.VisibilityPublished, &now
		if msg, err = s.postListingMessage(pj, c, true, ""); err != nil {
			return nil, nil, err
		}
	} else {
		// Waits for its payment, off the board.
		j.Status, j.Visibility = models.JobStatusDraft, models.VisibilityPrivate
		p.ClosedReason, p.PendingPromptID, p.PendingSince = models.PostUnpaid, payment.PromptID, &now
	}
	if err := s.Posts.Create(answering(ctx, &pj, payment), part, pj, msg, limits, ent, now); err != nil {
		return nil, nil, err
	}
	if payment != nil && draftToken != "" {
		s.replyPaymentLink(ctx, profileID, draftToken, part, pj, payment)
	}
	return &pj, payment, nil
}

// defaultNewPostDays is the length of a new post the poster picked none
// for: the free post's while they have it (or hold a credit of that
// length), else DefaultPaidPostDays.
func (s *Service) defaultNewPostDays(ctx context.Context, profileID string) (int, error) {
	free := DefaultPostDays()
	if slices.Contains(postingDays(), free) {
		return free, nil
	}
	available, _, err := s.freePostAvailable(ctx, profileID)
	if err != nil || available {
		return free, err
	}
	_, part, err := s.personalPartition(ctx, profileID)
	if err != nil {
		return 0, err
	}
	if part.PartitionID != "" {
		credits, err := s.Posts.UnusedCredits(ctx, part, profileID)
		if err != nil {
			return 0, err
		}
		if credits[free] > 0 {
			return free, nil
		}
	}
	return DefaultPaidPostDays(), nil
}

// jobCount reads how many jobs a request pays for: 0 is 1. The catalog
// refuses more than one purchase holds.
func jobCount(posts int32) (int, error) {
	if posts < 0 {
		return 0, fmt.Errorf("%w: posts must be positive", models.ErrInvalid)
	}
	return max(1, int(posts)), nil
}

// newPostEntitlement decides what pays for a new post of days: the free
// post (when days is the free length and the poster identity has not had
// it), else an unused credit of days, else a checkout (opened here).
// Paying for several posts at once is always a checkout.
func (s *Service) newPostEntitlement(ctx context.Context, profileID string, part repository.Partition, days, posts int) (repository.PostEntitlement, *PostPayment, error) {
	if posts == 1 && days == billing.Posting().FreePostDays {
		free, keys, err := s.freePostAvailable(ctx, profileID)
		if err != nil {
			return repository.PostEntitlement{}, nil, err
		}
		if free {
			return repository.PostEntitlement{FreeClaimKeys: keys}, nil, nil
		}
	}
	credits, err := s.Posts.UnusedCredits(ctx, part, profileID)
	if err != nil {
		return repository.PostEntitlement{}, nil, err
	}
	if posts == 1 && credits[days] > 0 {
		return repository.PostEntitlement{CreditDays: days}, nil, nil
	}
	product, ok := billing.PostingProductByID(billing.PostingProductID(days, posts))
	if !ok {
		if posts == 1 && days == billing.Posting().FreePostDays {
			return repository.PostEntitlement{}, nil, fmt.Errorf("%w: your free %d-day post is used; choose a longer post",
				models.ErrInvalid, days)
		}
		return repository.PostEntitlement{}, nil, fmt.Errorf("%w: no price for %d post(s) of %d days", models.ErrInvalid, posts, days)
	}
	// A post the limits would refuse opens no checkout: refused now, before
	// the poster is sent to pay (the create checks again under its lock).
	if err := s.checkPosterLimits(ctx, profileID, true, true, true); err != nil {
		return repository.PostEntitlement{}, nil, err
	}
	payment, err := s.startPostCheckout(ctx, profileID, product)
	return repository.PostEntitlement{}, payment, err
}

// checkPosterLimits refuses (ErrRateLimited) what the poster's limits would
// refuse: a new post today (newPost), one more running post (goesUp) and
// one more post awaiting payment (waits).
func (s *Service) checkPosterLimits(ctx context.Context, profileID string, newPost, goesUp, waits bool) error {
	limits := s.postLimits()
	open, recent, waiting, err := s.Posts.PosterLoad(ctx, profileID, time.Now().UTC().Add(-24*time.Hour))
	if err != nil {
		return err
	}
	if waits && waiting >= limits.WaitingPerPoster {
		return fmt.Errorf("%w: you have %d posts waiting for payment; pay for one or close it first", models.ErrRateLimited, waiting)
	}
	if newPost && recent >= limits.PerPosterPerDay {
		return fmt.Errorf("%w: at most %d new posts a day; try again tomorrow", models.ErrRateLimited, limits.PerPosterPerDay)
	}
	if goesUp && open >= limits.OpenPerPoster {
		return fmt.Errorf("%w: at most %d posts running at once; close one first", models.ErrRateLimited, limits.OpenPerPoster)
	}
	return nil
}

// applyContent copies validated content onto the job and post.
func applyContent(j *models.Job, p *models.Post, c PostContent) {
	j.Title, j.Description, j.Location, j.EmployerName = c.Title, c.Description, c.Town, c.BusinessName
	p.Occupation, p.Country = c.Occupation, c.Country
	p.PayMin, p.PayMax, p.PayCurrency, p.PayPeriod = c.PayMin, c.PayMax, c.PayCurrency, c.PayPeriod
	p.EmploymentType, p.StartDate = c.EmploymentType, c.StartDate
	// The content check reads every public field (a fee demand or a
	// discriminatory restriction in the town or business name is as public
	// as in the description).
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
		BusinessName: j.EmployerName,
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
	ws, part, err := s.personalPartition(ctx, profileID)
	if err != nil || ws == nil {
		return nil, "", err
	}
	rows, err := s.Posts.ListForPoster(ctx, part, profileID, page)
	if err != nil {
		return nil, "", err
	}
	for i := range rows {
		rows[i].WorkspaceID = ws.ID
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
	ws, part, err := s.personalPartition(ctx, profileID)
	if err != nil {
		return nil, err
	}
	if ws == nil {
		return nil, fmt.Errorf("%w: post", models.ErrNotFound)
	}
	pj, err := s.Posts.Get(ctx, part, profileID, strings.TrimSpace(id))
	if err != nil {
		return nil, err
	}
	if pj == nil {
		return nil, fmt.Errorf("%w: post", models.ErrNotFound)
	}
	pj.WorkspaceID = ws.ID
	return pj, nil
}

// UpdateMyPost replaces a running post's content.
func (s *Service) UpdateMyPost(ctx context.Context, id string, in PostInput) (*repository.PostedJob, error) {
	pj, err := s.GetMyPost(ctx, id)
	if err != nil {
		return nil, err
	}
	if pj.Post.ClosedReason != "" && pj.Post.ClosedReason != models.PostUnpaid {
		return nil, fmt.Errorf("%w: only a running post (or one awaiting payment) can be edited", models.ErrPrecondition)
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
	applyContent(pj.Job, pj.Post, c)
	return s.savePost(ctx, *pj, c,
		[]string{"title", "description", "location", "employer_name"},
		[]string{"occupation", "country", "pay_min", "pay_max", "pay_currency", "pay_period", "employment_type",
			"start_date", "hold_reason", "edit_window_start", "edits_in_window"}, "", 0, nil)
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
	return s.closePost(ctx, *pj, models.PostClosedByPoster, time.Now().UTC(), nil)
}

func (s *Service) closePost(ctx context.Context, pj repository.PostedJob, reason string, now time.Time, use *repository.CreditUse) (*repository.PostedJob, error) {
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
		[]string{"closed_reason", "closed_at"}, listingReason, 0, use)
}

// Renewable reports whether days can be bought for a post at now: it is
// running, awaiting its first payment, or expired up to 60 days ago.
func Renewable(p *models.Post, now time.Time) bool {
	switch p.ClosedReason {
	case "", models.PostUnpaid:
		return true
	case models.PostExpired:
		return now.Sub(p.ExpiresAt) <= postRenewAfterExpired
	}
	return false
}

// RenewMyPost buys durationDays more for the caller's post: an unused
// credit of that length is spent at once (added to a running post's end,
// or from now for one that is not running); otherwise a checkout is opened
// and the days are added when it is paid. posts is as for CreatePost.
func (s *Service) RenewMyPost(ctx context.Context, id string, durationDays, posts int32) (*repository.PostedJob, *PostPayment, error) {
	pj, err := s.GetMyPost(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	days, err := validDuration(durationDays)
	if err != nil {
		return nil, nil, err
	}
	jobs, err := jobCount(posts)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	if !Renewable(pj.Post, now) {
		return nil, nil, fmt.Errorf("%w: days can be added to a running post, one awaiting payment, or one that expired up to 60 days ago", models.ErrPrecondition)
	}
	_, part, err := s.personalPartition(ctx, pj.Post.PosterProfileID)
	if err != nil {
		return nil, nil, err
	}
	credits, err := s.Posts.UnusedCredits(ctx, part, pj.Post.PosterProfileID)
	if err != nil {
		return nil, nil, err
	}
	if durationDays == 0 && !slices.Contains(postingDays(), days) && credits[days] == 0 {
		// No length picked and the free length is not sold: the paid
		// default, unless this unpaid post can still be the free post.
		freeConversion := false
		if pj.Post.ClosedReason == models.PostUnpaid {
			if freeConversion, _, err = s.freePostAvailable(ctx, pj.Post.PosterProfileID); err != nil {
				return nil, nil, err
			}
		}
		if !freeConversion {
			days = DefaultPaidPostDays()
		}
	}
	// A post made at a paid length and not paid yet can still be the
	// poster's free post, at the free length.
	if jobs == 1 && pj.Post.ClosedReason == models.PostUnpaid && days == billing.Posting().FreePostDays {
		free, keys, err := s.freePostAvailable(ctx, pj.Post.PosterProfileID)
		if err != nil {
			return nil, nil, err
		}
		if free {
			pj.Post.Free = true
			out, err := s.addDays(answering(ctx, pj, nil), *pj, days, now, s.postLimits().OpenPerPoster, &repository.CreditUse{FreeClaimKeys: keys})
			return out, nil, err
		}
	}
	if jobs == 1 && credits[days] > 0 {
		// Putting a post back up counts against the running limit.
		out, err := s.addDays(answering(ctx, pj, nil), *pj, days, now, s.postLimits().OpenPerPoster, &repository.CreditUse{Days: days})
		return out, nil, err
	}
	product, ok := billing.PostingProductByID(billing.PostingProductID(days, jobs))
	if !ok {
		return nil, nil, fmt.Errorf("%w: no price for %d post(s) of %d days", models.ErrInvalid, jobs, days)
	}
	// Paying for a post that is not running puts it (back) up: refused now
	// when the running-posts limit would refuse it.
	if pj.Post.ClosedReason != "" {
		if err := s.checkPosterLimits(ctx, pj.Post.PosterProfileID, false, true, false); err != nil {
			return nil, nil, err
		}
	}
	payment, err := s.startPostCheckout(ctx, pj.Post.PosterProfileID, product)
	if err != nil {
		return nil, nil, err
	}
	// The post waits on this checkout (a newer one replaces an older one:
	// a paid older checkout still grants its credit, kept for later).
	pj.Post.PendingPromptID, pj.Post.PendingSince = payment.PromptID, &now
	fields := []string{"pending_prompt_id", "pending_since"}
	if pj.Post.ClosedReason == models.PostUnpaid {
		pj.Post.ExpiresAt = now.AddDate(0, 0, days)
		fields = append(fields, "expires_at")
	}
	// Nothing public changes until it is paid: no listing update.
	if err := s.Posts.Save(answering(ctx, pj, payment), *pj, nil, fields, nil, 0, nil); err != nil {
		return nil, nil, err
	}
	return pj, payment, nil
}

// PostReply renders the stored reply of a request that returns pj and the
// checkout to pay it with.
type PostReply func(pj *repository.PostedJob, payment *PostPayment) (string, error)

type postReplyKey struct{}

// WithPostReply returns ctx carrying the reply CreatePost and RenewMyPost
// store, with their effect, under the request's idempotency key.
func WithPostReply(ctx context.Context, reply PostReply) context.Context {
	return context.WithValue(ctx, postReplyKey{}, reply)
}

// answering marks the write under the returned context as the request's
// effect: it completes the request's idempotency key, if it has one, with
// the reply for pj and payment.
func answering(ctx context.Context, pj *repository.PostedJob, payment *PostPayment) context.Context {
	claim, claimed := repository.KeyClaimFrom(ctx)
	reply, ok := ctx.Value(postReplyKey{}).(PostReply)
	if !claimed || !ok {
		return ctx
	}
	claim.Response = func() (string, error) { return reply(pj, payment) }
	return repository.WithKeyClaim(ctx, claim)
}

// savePost writes the changed fields with the listing's new state: listed
// while the post runs, else unlisted with unlistReason ("" and not running:
// no listing change). use, when set, is the credit spent on the change.
func (s *Service) savePost(ctx context.Context, pj repository.PostedJob, c PostContent, jobFields, postFields []string, unlistReason string, reopenLimit int64, use *repository.CreditUse) (*repository.PostedJob, error) {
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
	if err := s.Posts.Save(ctx, pj, jobFields, postFields, msg, reopenLimit, use); err != nil {
		return nil, err
	}
	return &pj, nil
}

// postListingMessage is the post's listing state at its revision.
func (s *Service) postListingMessage(pj repository.PostedJob, c PostContent, listed bool, reason string) (*models.OutboxMessage, error) {
	j, p := pj.Job, pj.Post
	ev := eventsv1.EmployerListingV1{
		JobID: j.ID, TenantID: j.TenantID, PartitionID: j.PartitionID,
		Revision: j.ListingRevision, Listed: listed, Reason: reason,
		Title: j.Title, Description: listingDescription(j.Description, p.Occupation),
		Location: j.Location, EmployerName: j.EmployerName,
		// Seekers apply on the job's page (ApplyToJob), as for Hire jobs.
		ApplyURLTemplate: s.applyURLTemplate(),
		Post: &eventsv1.PostListingV1{
			PosterProfileID: p.PosterProfileID, Occupation: p.Occupation, Country: p.Country, City: j.Location,
			PayMin: p.PayMin, PayMax: p.PayMax, PayCurrency: p.PayCurrency, PayPeriod: p.PayPeriod,
			EmploymentType: p.EmploymentType, ExpiresAt: p.ExpiresAt.UTC().Format(time.RFC3339),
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
		if _, err := s.closePost(ctx, pj, models.PostExpired, now, nil); err != nil {
			// A poster's concurrent edit wins; the next sweep retries.
			util.Log(ctx).WithError(err).WithField("job_id", pj.Job.ID).Warn("ats: post not expired; retried next sweep")
			continue
		}
		n++
	}
	return n, nil
}
