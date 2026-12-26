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
	"github.com/stawi-opportunities/opportunities/pkg/fx"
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
	// AmountMinor / Currency are what the poster is charged (hundredths
	// of the currency unit): the local price of their country, or USD.
	AmountMinor int64
	Currency    string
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
			if n, ok := claimPhone(p); ok {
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

// claimPhone is a verified number as a free-post key holds it. The keys of
// the posts already made were hashed from this form, so it never changes,
// whatever NormalizePhone learns: a number that read differently would get
// its poster a second free post.
func claimPhone(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if strings.Trim(s, "+0123456789 -().") != "" {
		return "", false
	}
	d := strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
	switch {
	case strings.HasPrefix(s, "+"):
	case strings.HasPrefix(d, "00"):
		d = d[2:]
	case strings.HasPrefix(d, "0"):
		d = "254" + d[1:]
	case len(d) == 9 && !strings.HasPrefix(d, "254"):
		d = "254" + d
	}
	if len(d) < 8 || len(d) > 15 || d[0] == '0' {
		return "", false
	}
	return "+" + d, true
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

// payerReach is what poster profileID can be charged where they are: the
// day's rates, where mobile money collects, and the phones it could charge.
// A poster with an email and no phone mobile money serves is charged by card
// in USD in one tap, not sent to a mobile money page they cannot pay on.
func (s *Service) payerReach(ctx context.Context, profileID, country, rateID string) (billing.PayerReach, error) {
	reach := billing.PayerReach{Market: s.Markets.For(ctx, country, rateID), Anonymous: profileID == ""}
	if _, ok := reach.LocalRate(country); !ok || s.Emails == nil || profileID == "" {
		return reach, nil
	}
	v, err := s.Emails.VerifiedContacts(ctx, profileID)
	if err != nil {
		return reach, err
	}
	for _, ph := range v.Phones {
		if n, ok := NormalizePhone(ph, country); ok {
			reach.Phones = append(reach.Phones, n)
		}
	}
	return reach, nil
}

// postPrice is what poster profileID is charged for plan (the payer on ctx,
// billing.ChoosePayerPrice). The rate of the amount they were shown is
// honoured while it may be; otherwise the new amount comes back with the
// payment, and the page shows it for one more tap before they pay.
func (s *Service) postPrice(ctx context.Context, profileID string, plan billing.Plan) (billing.Price, error) {
	payer := billing.PayerFromContext(ctx)
	reach, err := s.payerReach(ctx, profileID, payer.Country, payer.RateID)
	if err != nil {
		return billing.Price{}, err
	}
	choice, err := billing.ChoosePayerPrice(plan, payer.Country,
		billing.PriceAsk{Currency: payer.Currency, RateID: payer.RateID}, reach)
	if errors.Is(err, billing.ErrPriceChanged) {
		err = nil
	}
	return choice.Price, err
}

// PostingPrices are the caller's prices for the posting products on sale
// (what startPostCheckout would charge them), keyed by product id, and
// the day's rate of their own currency (zero without a usable one): what a
// purchase's total is charged at when those prices are local, and what its
// US dollar price is roughly worth to them when they are not.
func (s *Service) PostingPrices(ctx context.Context, country string) (map[billing.PlanID]billing.Price, fx.Quote) {
	profileID, _ := callerProfile(ctx)
	reach, err := s.payerReach(ctx, profileID, country, "")
	if err != nil {
		util.Log(ctx).WithError(err).Warn("ats: poster's phones unread; prices shown in USD")
		reach.MobileMoney = nil
	}
	out := map[billing.PlanID]billing.Price{}
	rate, _ := reach.Rates.Rate(fx.CurrencyOf(country))
	for _, p := range billing.Posting().Products() {
		choice, _ := billing.ChoosePayerPrice(p.Plan, country, billing.PriceAsk{}, reach)
		out[p.ID] = choice.Price
		if choice.Rate.RateID != "" {
			rate = choice.Rate
		}
	}
	return out, rate
}

// startPostCheckout opens a hosted checkout for product and records it in
// the ledger (keyed by the poster's profile id). The price is postPrice's
// for the payer on ctx (billing.WithPayer).
func (s *Service) startPostCheckout(ctx context.Context, profileID string, product billing.PostingProduct) (*PostPayment, error) {
	if !s.paymentsOn() {
		return nil, fmt.Errorf("%w: paid posts are not available yet", models.ErrUnavailable)
	}
	payer := billing.PayerFromContext(ctx)
	price, err := s.postPrice(ctx, profileID, product.Plan)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", models.ErrInvalid, err)
	}
	res, err := s.PostCheckout.CreateCheckout(ctx, billing.CheckoutRequest{
		CandidateID: profileID, ProfileID: profileID, Plan: product.Plan,
		Country: payer.Country, Price: price,
	})
	if err != nil {
		return nil, fmt.Errorf("%w: could not start checkout: %w", models.ErrUnavailable, err)
	}
	if res.PromptID == "" || res.RedirectURL == "" || res.Status == billing.StatusFailed {
		return nil, fmt.Errorf("%w: could not start checkout: %s", models.ErrUnavailable, res.Error)
	}
	amountMinor, currency := price.AmountMinor, price.Currency
	if res.AmountMinor > 0 && res.Currency != "" {
		amountMinor, currency = res.AmountMinor, res.Currency
	}
	if err := s.PostLedger.Create(ledgerScope(ctx), billing.Checkout{
		PromptID: res.PromptID, CandidateID: profileID, PlanID: string(product.ID), Route: string(res.Route),
		Status: billing.StatusPending, AmountCents: amountMinor, Currency: currency,
		Country:     payer.Country,
		RedirectURL: res.RedirectURL,
		Kind:        res.Kind, BillingInvoiceID: res.BillingInvoiceID, BillingSessionRef: res.BillingSessionRef,
	}.PricedAt(price)); err != nil {
		return nil, err
	}
	// USD posting checkouts are card-only: start the card provider on the
	// poster's tap instead of showing a payment-options page first.
	billing.StartDirectCheckout(ctx, s.PostStarter, s.PostCheckoutPublicBaseURL, res)
	return &PostPayment{
		PromptID: res.PromptID, ProductID: string(product.ID), RedirectURL: res.RedirectURL,
		USDCents: product.USDCents, Days: product.Days, Posts: product.Posts,
		AmountMinor: amountMinor, Currency: currency,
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
		st, perr := s.PostCheckout.CheckoutStatus(ctx, row.SessionRef())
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
	// What the checkout bought is read from its product id, on sale or not
	// (a purchase from an earlier price list is granted all the same).
	days, posts, ok := billing.ParsePostingProductID(billing.PlanID(productID))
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
	credits := make([]*models.PostCredit, posts)
	for i := range credits {
		credits[i] = &models.PostCredit{
			PosterProfileID: posterProfileID, PromptID: promptID, Seq: i, ProductID: productID, Days: days,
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
	_, err = s.addDays(ctx, *pj, days, time.Now().UTC(), 0, &repository.CreditUse{PromptID: promptID})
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
	// The checkout the post waited on is done with when it paid for this
	// change, or when the post awaited its first payment and goes up by
	// other means (the free post, a credit): a later payment of that
	// checkout grants a credit kept for later, not spent on this post.
	if use != nil && (p.ClosedReason == models.PostUnpaid || (use.PromptID != "" && p.PendingPromptID == use.PromptID)) {
		p.PendingPromptID = ""
	}
	wasRunning := p.ClosedReason == ""
	switch p.ClosedReason {
	case "":
		// From its end, or from now when that passed and the sweep has not
		// closed it yet: the days bought are never cut short.
		from := p.ExpiresAt
		if from.Before(now) {
			from = now
		}
		p.ExpiresAt = from.AddDate(0, 0, days)
		reopenLimit = 0
	default:
		if p.ClosedReason == models.PostExpired {
			p.Renewals++
			postFields = append(postFields, "renewals")
		}
		p.ExpiresAt = now.AddDate(0, 0, days)
		p.ClosedReason, p.ClosedAt = "", nil
		p.Runs++
		postFields = append(postFields, "closed_reason", "closed_at", "runs")
		j.Status, j.Visibility = models.JobStatusOpen, models.VisibilityPublished
		jobFields = append(jobFields, "status", "visibility")
		if j.PublishedAt == nil {
			j.PublishedAt = &now
			jobFields = append(jobFields, "published_at")
		}
	}
	if use != nil {
		use.Effect, use.Run = models.CreditPutUp, p.Runs
		if wasRunning {
			use.Effect = models.CreditExtended
		}
		if len(use.FreeClaimKeys) > 0 {
			postFields = append(postFields, "free")
		}
	}
	return s.savePost(ctx, pj, contentOf(pj), jobFields, postFields, "", reopenLimit, use)
}

// RefundResult is what a recorded refund undid.
type RefundResult struct {
	// Down are the posts taken off the board: put up by the payment, or
	// extended by it past their end.
	Down []string
	// Shortened are running posts that lost the days the payment added.
	Shortened []string
}

// RefundPostPayment withdraws what a refunded posting checkout bought: its
// unused credits, then each spent one undone: a post the payment put up
// comes down (refunded); a running post it extended loses those days (and
// comes down if its earlier end has passed). A post that went back up
// since on another payment (a later run) is not touched: only the credit
// is withdrawn. The refund itself is issued at the provider; this records
// it (operator endpoint, or the provider's refund seen by the sweep).
//
// The ledger row is marked refunded first, so no activation runs after;
// unused credits are withdrawn before spent ones are read, so none is
// spent in between; each spent credit is withdrawn in the transaction of
// its post change. Only when every step succeeded is the refund marked
// applied: a refund that failed part way is completed by the next refund
// sweep (or by recording it again). Idempotent.
//
// A paid checkout whose activation has not completed is refused (it may be
// running now) unless force: an operator recording the refund of an
// activation that is stuck. Even forced, a refund is refused while an
// activation holds a live claim on the checkout.
func (s *Service) RefundPostPayment(ctx context.Context, promptID string, force bool) (RefundResult, error) {
	var res RefundResult
	if !s.paymentsOn() {
		return res, fmt.Errorf("%w: paid posts are not available", models.ErrUnavailable)
	}
	row, err := s.PostLedger.GetByPromptID(ledgerScope(ctx), strings.TrimSpace(promptID))
	if errors.Is(err, billing.ErrNotFound) {
		return res, fmt.Errorf("%w: payment", models.ErrNotFound)
	}
	if err != nil {
		return res, err
	}
	if !billing.IsPostingProduct(billing.PlanID(row.PlanID)) {
		return res, fmt.Errorf("%w: not a job posting payment", models.ErrInvalid)
	}
	if row.Status != billing.StatusPaid && row.Status != billing.StatusRefunded {
		return res, fmt.Errorf("%w: only a paid payment can be refunded (it is %s)", models.ErrPrecondition, row.Status)
	}
	if row.Status == billing.StatusRefunded && row.RefundAppliedAt != nil {
		return res, nil
	}
	if row.Status == billing.StatusPaid && row.ActivatedAt == nil && !force {
		return res, fmt.Errorf("%w: the payment is still being applied; retry in a minute (or force it if its activation is stuck)", models.ErrPrecondition)
	}
	_, _, err = s.PostLedger.MarkRefunded(ledgerScope(ctx), row.PromptID)
	if errors.Is(err, billing.ErrActivationRunning) {
		return res, fmt.Errorf("%w: the payment is being applied right now; retry in a few minutes", models.ErrPrecondition)
	}
	if err != nil {
		return res, err
	}
	if res, err = s.withdrawPurchase(ctx, row.PromptID, row.CandidateID); err != nil {
		return res, err
	}
	if err := s.PostLedger.MarkRefundApplied(ledgerScope(ctx), row.PromptID); err != nil {
		return res, err
	}
	util.Log(ctx).WithField("prompt_id", row.PromptID).WithField("posts_down", len(res.Down)).
		WithField("posts_shortened", len(res.Shortened)).Info("ats: posting payment refunded")
	return res, nil
}

// withdrawPurchase undoes what refunded checkout promptID of poster bought.
// Every step is idempotent, so a retry after a failure part way finishes
// the job.
func (s *Service) withdrawPurchase(ctx context.Context, promptID, poster string) (RefundResult, error) {
	var res RefundResult
	now := time.Now().UTC()
	ws, part, err := s.personalPartition(ctx, poster)
	if err != nil || ws == nil {
		return res, err
	}
	if err := s.Posts.RevokeUnusedCredits(ctx, part, promptID, now); err != nil {
		return res, err
	}
	spent, err := s.Posts.SpentCredits(ctx, part, promptID)
	if err != nil {
		return res, err
	}
	for _, c := range spent {
		outcome, err := s.undoCredit(ctx, part, ws.ID, poster, c, now)
		if err != nil {
			return res, fmt.Errorf("ats: undo credit %s on post %s: %w", c.ID, c.PostID, err)
		}
		switch outcome {
		case undoneDown:
			res.Down = append(res.Down, c.PostID)
		case undoneShortened:
			res.Shortened = append(res.Shortened, c.PostID)
		}
	}
	// A post still waiting on this checkout waits no more.
	pj, err := s.Posts.PendingFor(ctx, part, promptID)
	if err != nil || pj == nil {
		return res, err
	}
	pj.Post.PendingPromptID = ""
	return res, s.Posts.Save(ctx, *pj, nil, []string{"pending_prompt_id"}, nil, 0, nil)
}

// RefundSweepWindow is how far back the refund sweep looks for paid
// posting checkouts (the 14-day guarantee, plus fault refunds after it).
const RefundSweepWindow = 30 * 24 * time.Hour

// SweepPostRefunds completes refunds recorded earlier whose withdrawal
// failed part way, and applies refunds the checkout reports on paid
// posting checkouts (a full refund, through the same path as the operator
// endpoint). A partial refund is left to an operator, who is told once per
// amount. It returns how many refunds it applied or completed.
func (s *Service) SweepPostRefunds(ctx context.Context, batch int) (int, error) {
	if !s.paymentsOn() {
		return 0, nil
	}
	rows, err := s.PostLedger.ListRefundSweep(ledgerScope(ctx), time.Now().UTC().Add(-RefundSweepWindow), batch)
	if err != nil {
		return 0, err
	}
	rr, canRead := s.PostCheckout.(billing.RefundReader)
	n := 0
	for _, row := range rows {
		if !billing.IsPostingProduct(billing.PlanID(row.PlanID)) {
			continue
		}
		log := util.Log(ctx).WithField("prompt_id", row.PromptID)
		if row.Status == billing.StatusRefunded {
			// Recorded, not completed: finish it.
			if _, err := s.RefundPostPayment(ctx, row.PromptID, false); err != nil {
				log.WithError(err).Warn("ats: refunded posting payment not fully withdrawn; the next refund sweep retries")
				// To the back of the retry queue: one that keeps failing
				// does not hold the head of every sweep.
				if terr := s.PostLedger.TouchChecked(ledgerScope(ctx), row.PromptID); terr != nil {
					log.WithError(terr).Warn("ats: refund retry not requeued")
				}
				continue
			}
			n++
			continue
		}
		if !canRead || row.ActivatedAt == nil {
			continue
		}
		st, err := rr.CheckoutRefund(ctx, row.SessionRef())
		if errors.Is(err, billing.ErrRefundsUnsupported) {
			canRead = false
			continue
		}
		if err != nil {
			log.WithError(err).Warn("ats: refund check failed; the next refund sweep retries")
			continue
		}
		switch st.State {
		case billing.RefundFull:
			if _, err := s.RefundPostPayment(ctx, row.PromptID, false); err != nil {
				log.WithError(err).Warn("ats: refunded posting payment not applied; the next refund sweep retries")
				continue
			}
			n++
		case billing.RefundPartial:
			first, err := s.PostLedger.NotePartialRefund(ledgerScope(ctx), row.PromptID, strings.TrimSpace(st.Amount+" "+st.Currency))
			if err != nil {
				log.WithError(err).Warn("ats: partial refund not noted")
			}
			if first || err != nil {
				log.WithField("refunded_amount", st.Amount).WithField("currency", st.Currency).
					Warn("ats: posting payment partly refunded; an operator decides what it withdraws (POST /_admin/posts/refund for all of it)")
			}
		}
	}
	return n, nil
}

type undoOutcome int

const (
	undoneNothing undoOutcome = iota
	undoneDown
	undoneShortened
)

// undoConflictRetries bounds how often undoCredit rereads a post another
// writer changed under it (the expiry sweep, a poster edit) and reapplies.
const undoConflictRetries = 4

// undoCredit undoes what spent credit c did to its post and withdraws it,
// in one transaction, rereading the post when another writer changed it
// in between.
func (s *Service) undoCredit(ctx context.Context, part repository.Partition, wsID, poster string, c repository.SpentCredit, now time.Time) (undoOutcome, error) {
	var (
		out undoOutcome
		err error
	)
	for range undoConflictRetries {
		out, err = s.undoCreditOnce(ctx, part, wsID, poster, c, now)
		if !errors.Is(err, models.ErrConflict) {
			return out, err
		}
	}
	return out, err
}

func (s *Service) undoCreditOnce(ctx context.Context, part repository.Partition, wsID, poster string, c repository.SpentCredit, now time.Time) (undoOutcome, error) {
	switch c.Effect {
	case models.CreditPutUp, models.CreditExtended:
	default:
		return undoneNothing, fmt.Errorf("ats: spent credit %s has unknown effect %q", c.ID, c.Effect)
	}
	pj, err := s.Posts.Get(ctx, part, poster, c.PostID)
	if err != nil {
		return undoneNothing, err
	}
	revokeOnly := func() (undoOutcome, error) {
		return undoneNothing, s.Posts.RevokeCredit(ctx, part, c.ID, now)
	}
	// Gone, or back up since on another payment (a later run this credit
	// did not pay for): only the credit is withdrawn.
	if pj == nil || pj.Post.Runs != c.Run {
		return revokeOnly()
	}
	pj.WorkspaceID = wsID
	use := &repository.CreditUse{Revoke: c.ID}
	running := pj.Post.ClosedReason == ""
	if c.Effect == models.CreditExtended {
		if !running {
			// Off the board already (expired, closed): nothing to take back.
			return revokeOnly()
		}
		end := pj.Post.ExpiresAt.AddDate(0, 0, -c.Days)
		if end.After(now) {
			pj.Post.ExpiresAt = end
			_, err := s.savePost(ctx, *pj, contentOf(*pj), nil, []string{"expires_at"}, "", 0, use)
			return undoneShortened, ignoreWithdrawn(err)
		}
	} else if !running && pj.Post.ClosedReason != models.PostExpired {
		return revokeOnly()
	}
	_, err = s.closePost(ctx, *pj, models.PostRefunded, now, use)
	return undoneDown, ignoreWithdrawn(err)
}

// ignoreWithdrawn: a credit another refund record already withdrew (with
// its post change) is done.
func ignoreWithdrawn(err error) error {
	if errors.Is(err, repository.ErrCreditWithdrawn) {
		return nil
	}
	return err
}

// RemindExpiringPosts tells each poster whose post ends within
// PostReminderLead, once per end time, with a link to add days. It
// returns how many were queued. A post that fails is skipped (retried next
// sweep) and the sweep reads on past it, so failing posts never starve the
// ones after them; it stops after batch queued reminders.
func (s *Service) RemindExpiringPosts(ctx context.Context, batch int) (int, error) {
	if s.Posts == nil {
		return 0, nil
	}
	now := time.Now().UTC()
	n := 0
	var after repository.ReminderCursor
	for n < batch {
		due, err := s.Posts.DueForReminder(ctx, now, now.Add(PostReminderLead), after, batch)
		if err != nil {
			return n, err
		}
		for _, pj := range due {
			after = repository.ReminderCursor{ExpiresAt: pj.Post.ExpiresAt, JobID: pj.Post.JobID}
			if s.remindExpiringPost(ctx, pj) {
				n++
			}
		}
		if len(due) < batch {
			break
		}
	}
	return n, nil
}

// remindExpiringPost queues pj's reminder (or records why it gets none),
// reporting whether one was queued. Failures are logged; the post is
// retried next sweep.
func (s *Service) remindExpiringPost(ctx context.Context, pj repository.PostedJob) bool {
	log := util.Log(ctx).WithField("job_id", pj.Job.ID)
	at := pj.Post.ExpiresAt
	pj.Post.ReminderFor = &at
	if s.Catalog != nil {
		live, err := s.Catalog.ListingLive(ctx, pj.Job.ID)
		if err != nil {
			log.WithError(err).Warn("ats: post reminder: listing state unknown; retried next sweep")
			return false
		}
		if !live {
			// Held for review or removed by a moderator: no invitation to
			// pay for more days of it.
			if err := s.Posts.Save(ctx, pj, nil, []string{"reminder_for"}, nil, 0, nil); err != nil {
				log.WithError(err).Warn("ats: post reminder skip not recorded")
			}
			return false
		}
	}
	msg, err := postExpiringMessage(s.SiteBaseURL, pj)
	if err != nil {
		log.WithError(err).Warn("ats: post reminder not built; retried next sweep")
		return false
	}
	if err := s.Posts.Save(ctx, pj, nil, []string{"reminder_for"}, msg, 0, nil); err != nil {
		log.WithError(err).Warn("ats: post reminder not queued; retried next sweep")
		return false
	}
	return true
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
		// With its time and zone: the day alone is wrong for part of the world.
		"expires_at": pj.Post.ExpiresAt.UTC().Format("2 January 2006, 15:04 MST"),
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

// PurgeUnpaidPosts deletes posts that waited for payment longer than
// UnpaidPostRetention (abandoned checkouts). A payment that settles later
// still grants its credit for the next post.
func (s *Service) PurgeUnpaidPosts(ctx context.Context, batch int) (int, error) {
	if s.Posts == nil {
		return 0, nil
	}
	return s.Posts.PurgeUnpaid(ctx, time.Now().UTC().Add(-UnpaidPostRetention), batch)
}
