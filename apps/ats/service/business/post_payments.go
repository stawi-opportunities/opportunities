package business

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// Paid posting reuses the seeker products' checkout end to end: a posting
// product (pkg/billing, priced in ui/data/plans.json) is sold through the
// same gateway (the hosted checkout at pay.stawi.org), recorded in the same
// ledger (pkg/billing.Store, in this service's database) and confirmed by
// the same Activator, status poll and Reconciler. The Activator calls
// FulfillOneTime below, which grants the checkout's post credits and puts
// up (or extends) the post that was waiting on it.

// PostPayment is a posting checkout the poster is sent to.
type PostPayment struct {
	PromptID    string
	ProductID   string
	RedirectURL string
	USDCents    int
	Days        int
	Posts       int
}

// PostReminderLead is how long before a post ends its poster is told, with
// a link to add days.
const PostReminderLead = 48 * time.Hour

// refuseSubscriptions satisfies billing.SubscriptionActivator for the
// posting ledger, which only ever holds one-time products: a subscription
// row here is a bug, and activating it fails loudly.
type refuseSubscriptions struct{}

func (refuseSubscriptions) ActivateSubscription(context.Context, string, string, string) (bool, error) {
	return false, errors.New("ats: the posting ledger sells no subscriptions")
}

func (refuseSubscriptions) HoldsSubscription(context.Context, string, string) (bool, error) {
	return false, nil
}

// ledgerScope is ctx for the checkout ledger: one table for every poster
// (keyed by profile id, no tenancy columns), read and written as the
// service, as the reconcile sweep does.
func ledgerScope(ctx context.Context) context.Context {
	return repository.SystemScope(ctx, "posting checkout ledger")
}

// paymentsOn reports whether paid posting is wired.
func (s *Service) paymentsOn() bool {
	return s.PostCheckout != nil && s.PostLedger != nil && s.activator != nil
}

// postingDays are the lengths a post can run for.
func postingDays() []int { return billing.Posting().PostDays() }

// freeClaimKeys are the poster identity's free-post keys: the profile and
// every verified email, phone and the signed-in contact, hashed.
func (s *Service) freeClaimKeys(ctx context.Context, profileID string) ([]string, error) {
	raw := []string{"profile:" + profileID}
	if s.Emails != nil {
		v, err := s.Emails.VerifiedContacts(ctx, profileID)
		if err != nil {
			return nil, err
		}
		for _, e := range v.Emails {
			if e = strings.ToLower(strings.TrimSpace(e)); e != "" {
				raw = append(raw, "email:"+e)
			}
		}
		for _, p := range v.Phones {
			if n, ok := NormalizePhone(p, "KE"); ok {
				raw = append(raw, "phone:"+n)
			}
		}
	}
	if c := securityClaims(ctx); c != nil {
		if id := strings.TrimSpace(c.GetContactID()); id != "" {
			raw = append(raw, "contact:"+id)
		}
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		sum := sha256.Sum256([]byte(r))
		h := hex.EncodeToString(sum[:])
		if !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out, nil
}

// freePostAvailable reports whether the caller may still post for free.
func (s *Service) freePostAvailable(ctx context.Context, profileID string) (bool, []string, error) {
	keys, err := s.freeClaimKeys(ctx, profileID)
	if err != nil {
		return false, nil, err
	}
	used, err := s.Posts.FreePostClaimed(ctx, keys)
	if err != nil {
		return false, nil, err
	}
	return !used, keys, nil
}

// startPostCheckout opens a hosted checkout for product and records it in
// the ledger (keyed by the poster's profile id).
func (s *Service) startPostCheckout(ctx context.Context, profileID string, product billing.PostingProduct) (*PostPayment, error) {
	if !s.paymentsOn() {
		return nil, fmt.Errorf("%w: paid posts are not available yet", models.ErrUnavailable)
	}
	res, err := s.PostCheckout.CreateCheckout(ctx, billing.CheckoutRequest{
		CandidateID: profileID, ProfileID: profileID, Plan: product.Plan,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: could not start checkout: %w", models.ErrUnavailable, err)
	}
	if res.PromptID == "" || res.RedirectURL == "" || res.Status == billing.StatusFailed {
		return nil, fmt.Errorf("%w: could not start checkout: %s", models.ErrUnavailable, res.Error)
	}
	if err := s.PostLedger.Create(ledgerScope(ctx), billing.Checkout{
		PromptID: res.PromptID, CandidateID: profileID, PlanID: string(product.ID), Route: string(res.Route),
		Status: billing.StatusPending, AmountCents: int64(product.USDCents), Currency: product.Currency,
		RedirectURL: res.RedirectURL,
	}); err != nil {
		return nil, err
	}
	return &PostPayment{
		PromptID: res.PromptID, ProductID: string(product.ID), RedirectURL: res.RedirectURL,
		USDCents: product.USDCents, Days: product.Days, Posts: product.Posts,
	}, nil
}

// BuyPostPack starts the checkout for a posting product on its own (its
// credits wait for the caller's next posts).
func (s *Service) BuyPostPack(ctx context.Context, productID string) (*PostPayment, error) {
	profileID, err := s.posting(ctx)
	if err != nil {
		return nil, err
	}
	product, ok := billing.PostingProductByID(billing.PlanID(productID))
	if !ok {
		return nil, fmt.Errorf("%w: unknown posting product", models.ErrInvalid)
	}
	// The credits are kept with the poster's posts, in their personal
	// workspace: made now (verified contact required) if they have none.
	if _, _, err := s.PersonalWorkspace(ctx); err != nil {
		return nil, err
	}
	return s.startPostCheckout(ctx, profileID, product)
}

// PostPaymentState is a posting checkout as its payer sees it.
type PostPaymentState struct {
	Status    billing.Status
	ProductID string
	PostID    string
}

// GetPostPayment is the caller's posting checkout promptID, polled from
// the provider: a paid one is applied now (the reconciler would anyway).
func (s *Service) GetPostPayment(ctx context.Context, promptID string) (*PostPaymentState, error) {
	profileID, err := s.posting(ctx)
	if err != nil {
		return nil, err
	}
	if !s.paymentsOn() {
		return nil, fmt.Errorf("%w: paid posts are not available yet", models.ErrUnavailable)
	}
	promptID = strings.TrimSpace(promptID)
	notFound := fmt.Errorf("%w: payment", models.ErrNotFound)
	row, err := s.PostLedger.GetByPromptID(ledgerScope(ctx), promptID)
	if errors.Is(err, billing.ErrNotFound) || (err == nil && row.CandidateID != profileID) {
		return nil, notFound
	}
	if err != nil {
		return nil, err
	}
	if row.Status == billing.StatusPending || row.Status == billing.StatusRedirect {
		st, perr := s.PostCheckout.CheckoutStatus(ctx, promptID)
		if perr != nil {
			util.Log(ctx).WithError(perr).WithField("prompt_id", promptID).Warn("ats: payment status poll failed; the reconciler retries")
		} else if aerr := s.activator.Activate(ledgerScope(ctx), promptID, st.Status, st.SubscriptionID, st.Error); aerr != nil {
			util.Log(ctx).WithError(aerr).WithField("prompt_id", promptID).Warn("ats: inline payment activation failed; the reconciler retries")
		}
		if row, err = s.PostLedger.GetByPromptID(ledgerScope(ctx), promptID); err != nil {
			return nil, err
		}
	}
	out := &PostPaymentState{Status: row.Status, ProductID: row.PlanID}
	if row.Status == billing.StatusRedirect {
		out.Status = billing.StatusPending
	}
	if row.Status == billing.StatusPaid && row.ActivatedAt == nil {
		// Paid, being applied: the page keeps polling.
		out.Status = billing.StatusPending
	}
	_, part, err := s.personalPartition(ctx, profileID)
	if err != nil || part.PartitionID == "" {
		return out, err
	}
	if pj, err := s.Posts.PendingFor(ctx, part, promptID); err != nil {
		return nil, err
	} else if pj != nil {
		out.PostID = pj.Job.ID
	} else if id, err := s.Posts.PostOfPayment(ctx, part, promptID); err != nil {
		return nil, err
	} else {
		out.PostID = id
	}
	return out, nil
}

// ReconcilePostPayments resolves pending and paid-unapplied posting
// checkouts against the provider (the poster may never come back to the
// page that polls).
func (s *Service) ReconcilePostPayments(ctx context.Context) (billing.ReconcileResult, error) {
	if !s.paymentsOn() {
		return billing.ReconcileResult{}, nil
	}
	return billing.NewReconciler(s.PostLedger, s.PostCheckout, s.activator, 200).Run(ledgerScope(ctx))
}

// FulfillOneTime implements billing.OneTimeFulfiller for posting products:
// it grants the checkout's credits and spends one on the post that waited
// on the checkout (put up, or given its days). Idempotent per checkout: a
// credit is granted once per (checkout, seq) and the waiting post is
// cleared in the transaction that spends one.
func (s *Service) FulfillOneTime(ctx context.Context, posterProfileID, productID, promptID string) error {
	product, ok := billing.PostingProductByID(billing.PlanID(productID))
	if !ok || s.Posts == nil {
		return nil
	}
	ws, part, err := s.personalPartition(ctx, posterProfileID)
	if err != nil {
		return err
	}
	if ws == nil {
		return fmt.Errorf("ats: paid checkout %s: poster %s has no personal workspace", promptID, posterProfileID)
	}
	credits := make([]*models.PostCredit, product.Posts)
	for i := range credits {
		credits[i] = &models.PostCredit{
			PosterProfileID: posterProfileID, PromptID: promptID, Seq: i, ProductID: string(product.ID), Days: product.Days,
		}
	}
	if err := s.Posts.GrantCredits(ctx, part, credits); err != nil {
		return err
	}
	pj, err := s.Posts.PendingFor(ctx, part, promptID)
	if err != nil || pj == nil {
		return err
	}
	pj.WorkspaceID = ws.ID
	switch pj.Post.ClosedReason {
	case models.PostClosedByPoster, models.PostRefunded:
		// Taken down meanwhile: the credit stays for the next post.
		pj.Post.PendingPromptID = ""
		return s.Posts.Save(ctx, *pj, nil, []string{"pending_prompt_id"}, nil, 0, nil)
	}
	// Paid: no running-posts limit (the poster was sent to pay for it).
	_, err = s.addDays(ctx, *pj, product.Days, time.Now().UTC(), 0, &repository.CreditUse{PromptID: promptID})
	return err
}

// addDays puts days on the post with use spent on it: added to a running
// post's end, or from now for one that is not running (awaiting payment,
// or expired), which goes up again. reopenLimit is the running-posts
// limit for one that goes up again (0: none).
func (s *Service) addDays(ctx context.Context, pj repository.PostedJob, days int, now time.Time, reopenLimit int64, use *repository.CreditUse) (*repository.PostedJob, error) {
	p, j := pj.Post, pj.Job
	jobFields := []string{}
	postFields := []string{"expires_at", "pending_prompt_id"}
	if use != nil && use.PromptID != "" && p.PendingPromptID == use.PromptID {
		p.PendingPromptID = ""
	}
	switch p.ClosedReason {
	case "":
		p.ExpiresAt = p.ExpiresAt.AddDate(0, 0, days)
		reopenLimit = 0
	default:
		if p.ClosedReason == models.PostExpired {
			p.Renewals++
			postFields = append(postFields, "renewals")
		}
		p.ExpiresAt = now.AddDate(0, 0, days)
		p.ClosedReason, p.ClosedAt = "", nil
		postFields = append(postFields, "closed_reason", "closed_at")
		j.Status, j.Visibility = models.JobStatusOpen, models.VisibilityPublished
		jobFields = append(jobFields, "status", "visibility")
		if j.PublishedAt == nil {
			j.PublishedAt = &now
			jobFields = append(jobFields, "published_at")
		}
	}
	return s.savePost(ctx, pj, contentOf(pj), jobFields, postFields, "", reopenLimit, use)
}

// RefundPostPayment withdraws what a refunded posting checkout bought: its
// unused credits, and every post its credits put up or extended comes off
// the board (closed, refunded). The refund itself is issued at the
// provider; this records it. Idempotent. It returns the posts taken down.
func (s *Service) RefundPostPayment(ctx context.Context, promptID string) ([]string, error) {
	if !s.paymentsOn() {
		return nil, fmt.Errorf("%w: paid posts are not available", models.ErrUnavailable)
	}
	row, err := s.PostLedger.GetByPromptID(ledgerScope(ctx), strings.TrimSpace(promptID))
	if errors.Is(err, billing.ErrNotFound) {
		return nil, fmt.Errorf("%w: payment", models.ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	if !billing.IsPostingProduct(billing.PlanID(row.PlanID)) {
		return nil, fmt.Errorf("%w: not a job posting payment", models.ErrInvalid)
	}
	if row.Status != billing.StatusPaid && row.Status != billing.StatusRefunded {
		return nil, fmt.Errorf("%w: only a paid payment can be refunded (it is %s)", models.ErrPrecondition, row.Status)
	}
	if row.Status == billing.StatusPaid && row.ActivatedAt == nil {
		// Its posts are being put up right now: refunding in between would
		// leave credits granted after the withdrawal.
		return nil, fmt.Errorf("%w: the payment is still being applied; retry in a minute", models.ErrPrecondition)
	}
	now := time.Now().UTC()
	var down []string
	ws, part, err := s.personalPartition(ctx, row.CandidateID)
	if err != nil {
		return nil, err
	}
	if ws != nil {
		postIDs, err := s.Posts.RevokeCredits(ctx, part, row.PromptID, now)
		if err != nil {
			return nil, err
		}
		for _, id := range postIDs {
			pj, err := s.Posts.Get(ctx, part, row.CandidateID, id)
			if err != nil {
				return nil, err
			}
			if pj == nil || (pj.Post.ClosedReason != "" && pj.Post.ClosedReason != models.PostExpired) {
				continue
			}
			pj.WorkspaceID = ws.ID
			if _, err := s.closePost(ctx, *pj, models.PostRefunded, now); err != nil {
				return nil, err
			}
			down = append(down, id)
		}
		// A post still waiting on this checkout waits no more.
		if pj, err := s.Posts.PendingFor(ctx, part, row.PromptID); err != nil {
			return nil, err
		} else if pj != nil {
			pj.Post.PendingPromptID = ""
			if err := s.Posts.Save(ctx, *pj, nil, []string{"pending_prompt_id"}, nil, 0, nil); err != nil {
				return nil, err
			}
		}
	}
	if _, _, err := s.PostLedger.MarkRefunded(ledgerScope(ctx), row.PromptID); err != nil {
		return nil, err
	}
	util.Log(ctx).WithField("prompt_id", row.PromptID).WithField("posts_down", len(down)).Info("ats: posting payment refunded")
	return down, nil
}

// RemindExpiringPosts tells each poster whose post ends within
// PostReminderLead, once per end time, with a link to add days. It
// returns how many were queued.
func (s *Service) RemindExpiringPosts(ctx context.Context, batch int) (int, error) {
	if s.Posts == nil {
		return 0, nil
	}
	now := time.Now().UTC()
	due, err := s.Posts.DueForReminder(ctx, now, now.Add(PostReminderLead), batch)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, pj := range due {
		msg, err := postExpiringMessage(s.SiteBaseURL, pj)
		if err != nil {
			return n, err
		}
		at := pj.Post.ExpiresAt
		pj.Post.ReminderFor = &at
		if err := s.Posts.Save(ctx, pj, nil, []string{"reminder_for"}, msg, 0, nil); err != nil {
			util.Log(ctx).WithError(err).WithField("job_id", pj.Job.ID).Warn("ats: post reminder not queued; retried next sweep")
			continue
		}
		n++
	}
	return n, nil
}

// postExpiringMessage is the "your post ends soon" message to its poster
// (by their profile: email, SMS or WhatsApp), with the link to add days.
func postExpiringMessage(siteBaseURL string, pj repository.PostedJob) (*models.OutboxMessage, error) {
	title := pj.Job.Title
	if title == "" {
		title = pj.Post.Occupation
	}
	raw, err := json.Marshal(map[string]any{
		"profile_id": pj.Post.PosterProfileID,
		"job_title":  title,
		"expires_at": pj.Post.ExpiresAt.UTC().Format("2 January 2006"),
		"extend_url": ExtendPostURL(siteBaseURL, pj.Job.ID),
	})
	if err != nil {
		return nil, fmt.Errorf("ats: encode post reminder: %w", err)
	}
	return &models.OutboxMessage{
		Kind: models.OutboxKindPostExpiring, PayloadJSON: string(raw), Status: models.OutboxPending,
		IdempotencyKey: "post.expiring:" + pj.Job.ID + ":" + strconv.FormatInt(pj.Post.ExpiresAt.Unix(), 10),
	}, nil
}

// ExtendPostURL is the page where a poster adds days to post jobID.
func ExtendPostURL(siteBaseURL, jobID string) string {
	return strings.TrimRight(siteBaseURL, "/") + "/post-job/?extend=" + url.QueryEscape(jobID)
}

// postExpiringNotice is the reminder as a notification (template variables
// are the payload).
func postExpiringNotice(template, id string, payload map[string]any) notify.Message {
	profileID, _ := payload["profile_id"].(string)
	return notify.Message{
		ID: id, Template: notify.OrDefault(template, notify.DefaultTemplatePostExpiring),
		ProfileID: profileID, Variables: payload,
	}
}

// replyPaymentLink sends a post's checkout link back on the WhatsApp/SMS
// conversation it came from (the draft the caller claimed), through the
// intake reply outbox. Best effort: the poster has the link on the page.
func (s *Service) replyPaymentLink(ctx context.Context, profileID, draftToken string, part repository.Partition, pj repository.PostedJob, payment *PostPayment) {
	log := util.Log(ctx).WithField("job_id", pj.Job.ID)
	if s.Drafts == nil || s.Outbox == nil {
		return
	}
	d, err := s.Drafts.Open(ctx, hashToken(strings.TrimSpace(draftToken)), time.Now().UTC())
	if err != nil || d == nil || d.ClaimedBy != profileID {
		if err != nil {
			log.WithError(err).Warn("ats: draft for payment link not read")
		}
		return
	}
	msg, err := intakeOutbox(IntakeReply{
		Kind: IntakeReplyPay, Phone: d.Phone, ContactID: d.ContactID, Channel: d.Channel, Lang: d.Lang,
		Link: payment.RedirectURL, Job: pj.Post.Occupation,
	}, "intake-pay:"+payment.PromptID)
	if err != nil {
		log.WithError(err).Warn("ats: payment link reply not encoded")
		return
	}
	msg.TenantID, msg.PartitionID = part.TenantID, part.PartitionID
	if err := s.Outbox.CreateFor(ctx, msg); err != nil {
		log.WithError(err).Warn("ats: payment link reply not queued")
	}
}
