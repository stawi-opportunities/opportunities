package tests

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

// buyCredits buys posting product for poster and pays it: its credits are
// the poster's.
func (s *PostSuite) buyCredits(ctx context.Context, deps *Deps, srv hireServer, poster, product string) {
	t := s.T()
	bought, err := srv.as(poster, "").BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: product})
	require.NoError(t, err)
	s.pay(ctx, deps, srv, poster, bought.GetPayment().GetPaymentId())
}

// pay settles promptID at the provider and polls it as the return page
// does, until it is applied.
func (s *PostSuite) pay(ctx context.Context, deps *Deps, srv hireServer, poster, promptID string) *atsv1.GetPostPaymentResponse {
	t := s.T()
	deps.Checkout.Pay(promptID)
	st, err := srv.as(poster, "").GetPostPayment(ctx, &atsv1.GetPostPaymentRequest{PaymentId: promptID})
	require.NoError(t, err)
	require.Equal(t, "paid", st.GetStatus())
	return st
}

func protoCredits(cfg *atsv1.GetPostingConfigResponse) []*atsv1.PostCredits {
	out := []*atsv1.PostCredits{}
	for _, c := range cfg.GetCredits() {
		out = append(out, &atsv1.PostCredits{Days: c.GetDays(), Count: c.GetCount()})
	}
	return out
}

func expiresAt(t require.TestingT, p *atsv1.Post) time.Time {
	at, err := time.Parse(time.RFC3339, p.GetExpiresAt())
	require.NoError(t, err)
	return at
}

// freeClaims counts the free-post claims recorded for poster.
func (s *PostSuite) freePosts(ctx context.Context, deps *Deps, poster string) int64 {
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var n int64
	require.NoError(s.T(), pool.DB(repository.SystemScope(ctx, "test"), true).Model(&models.Post{}).
		Where("poster_profile_id = ? AND free", poster).Count(&n).Error)
	return n
}

// The free post is 7 days and once per person: their profile, and every
// verified phone, email and sign-in contact they post with. Later posts
// wait for payment.
func (s *PostSuite) TestPaidPost_FreePostOncePerPerson() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster, phone := "poster-"+util.IDString(), newPhone()
	deps.Emails.VerifyPhone(poster, phone)
	me := srv.as(poster, "")

	// Choosing a longer post first is paid, and keeps the free one.
	long, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	require.Equal(t, "awaiting_payment", long.GetPost().GetStatus())
	require.False(t, long.GetPost().GetFree())
	require.Equal(t, "post_14d", long.GetPayment().GetProductId())
	require.EqualValues(t, 700, long.GetPayment().GetUsdCents())
	require.Equal(t, "https://pay.stawi.test/c/"+long.GetPayment().GetPaymentId(), long.GetPayment().GetRedirectUrl())
	require.Equal(t, long.GetPayment().GetPaymentId(), long.GetPost().GetPendingPaymentId())
	require.Empty(t, s.listing(ctx, deps, long.GetPost().GetId()), "nothing reaches the board before payment")
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.True(t, cfg.GetFreePostAvailable())

	free, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	require.Nil(t, free.GetPayment())
	require.True(t, free.GetPost().GetFree())
	require.Equal(t, "open", free.GetPost().GetStatus())
	require.WithinDuration(t, time.Now().AddDate(0, 0, 7), expiresAt(t, free.GetPost()), time.Minute)
	cfg, err = me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.False(t, cfg.GetFreePostAvailable())

	// The free length is not sold: once the free post is used it is refused.
	_, err = me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 7})
	require.Equal(t, connect.CodeInvalidArgument, code(err), "one free post only")
	again, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	require.Equal(t, "awaiting_payment", again.GetPost().GetStatus(), "one free post only")
	require.Equal(t, "post_30d", again.GetPayment().GetProductId(), "no length picked: a month")
	require.EqualValues(t, 1300, again.GetPayment().GetUsdCents())

	// A second account with the same phone gets no free post.
	twin := "twin-" + util.IDString()
	deps.Emails.VerifyPhone(twin, "0"+phone[4:7]+" "+phone[7:10]+" "+phone[10:]) // the same number, written locally
	twinPost, err := srv.as(twin, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	require.Equal(t, "awaiting_payment", twinPost.GetPost().GetStatus())

	// Nor one signed in with a contact that already had it.
	contact := "contact-" + util.IDString()
	a, b := "a-"+util.IDString(), "b-"+util.IDString()
	deps.Emails.VerifyPhone(a, newPhone())
	deps.Emails.VerifyPhone(b, newPhone())
	pa, err := srv.asContact(a, "", contact).CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	require.True(t, pa.GetPost().GetFree())
	pb, err := srv.asContact(b, "", contact).CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	require.False(t, pb.GetPost().GetFree())

	// A double tap on the first post: one free post, never two.
	racer := "racer-" + util.IDString()
	deps.Emails.VerifyPhone(racer, newPhone())
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			_, _ = srv.as(racer, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, s.freePosts(ctx, deps, racer))
}

// A post that waits for payment goes up when the payment lands, for the
// days bought from then: seen by the poster's return page or, if they
// never come back, by the reconcile sweep.
func (s *PostSuite) TestPaidPost_PaymentPutsPostUp() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()}) // the free one
	require.NoError(t, err)

	created, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30})
	require.NoError(t, err)
	id, prompt := created.GetPost().GetId(), created.GetPayment().GetPaymentId()
	require.Equal(t, poster, deps.Checkout.Last().ProfileID)
	require.Equal(t, billing.PlanID("post_30d"), deps.Checkout.Last().Plan.ID)
	row, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), prompt)
	require.NoError(t, err)
	require.Equal(t, poster, row.CandidateID)
	require.EqualValues(t, 1300, row.AmountCents)
	require.Equal(t, billing.StatusPending, row.Status)

	st, err := me.GetPostPayment(ctx, &atsv1.GetPostPaymentRequest{PaymentId: prompt})
	require.NoError(t, err)
	require.Equal(t, "pending", st.GetStatus())
	require.Equal(t, id, st.GetPostId())

	// Someone else cannot read it.
	_, err = srv.as("other-"+util.IDString(), "").GetPostPayment(ctx, &atsv1.GetPostPaymentRequest{PaymentId: prompt})
	require.Equal(t, connect.CodeNotFound, code(err))

	paid := s.pay(ctx, deps, srv, poster, prompt)
	require.Equal(t, id, paid.GetPostId())
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, "open", got.GetPost().GetStatus())
	require.Empty(t, got.GetPost().GetPendingPaymentId())
	require.WithinDuration(t, time.Now().AddDate(0, 0, 30), expiresAt(t, got.GetPost()), time.Minute, "30 days from payment")
	ls := s.listing(ctx, deps, id)
	require.Len(t, ls, 1)
	require.True(t, ls[0].Listed)

	// Polling again changes nothing (the credit is spent once).
	_, err = me.GetPostPayment(ctx, &atsv1.GetPostPaymentRequest{PaymentId: prompt})
	require.NoError(t, err)
	res, err := deps.Svc.ReconcilePostPayments(ctx)
	require.NoError(t, err)
	require.Zero(t, res.Activated)
	require.Len(t, s.listing(ctx, deps, id), 1)
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Empty(t, cfg.GetCredits(), "the one credit went to the post")

	// A poster who never comes back: the sweep applies it.
	later, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	deps.Checkout.Pay(later.GetPayment().GetPaymentId())
	res, err = deps.Svc.ReconcilePostPayments(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.Activated)
	got, err = me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: later.GetPost().GetId()})
	require.NoError(t, err)
	require.Equal(t, "open", got.GetPost().GetStatus())
	require.WithinDuration(t, time.Now().AddDate(0, 0, 14), expiresAt(t, got.GetPost()), time.Minute)
}

// A failed payment puts nothing up and grants nothing; the poster can pay
// again for the same post.
func (s *PostSuite) TestPaidPost_PaymentFailure() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)

	created, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	id, prompt := created.GetPost().GetId(), created.GetPayment().GetPaymentId()
	deps.Checkout.Fail(prompt)
	st, err := me.GetPostPayment(ctx, &atsv1.GetPostPaymentRequest{PaymentId: prompt})
	require.NoError(t, err)
	require.Equal(t, "failed", st.GetStatus())
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, "awaiting_payment", got.GetPost().GetStatus())
	require.True(t, got.GetPost().GetRenewable(), "it can be paid again")
	require.Empty(t, s.listing(ctx, deps, id))
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Empty(t, cfg.GetCredits())

	// The checkout being down refuses cleanly and stores nothing.
	deps.Checkout.Down = true
	_, err = me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 30})
	require.Equal(t, connect.CodeUnavailable, code(err))
	deps.Checkout.Down = false

	retry, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 30})
	require.NoError(t, err)
	require.Equal(t, "post_30d", retry.GetPayment().GetProductId())
	require.NotEqual(t, prompt, retry.GetPayment().GetPaymentId())
	s.pay(ctx, deps, srv, poster, retry.GetPayment().GetPaymentId())
	got, err = me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, "open", got.GetPost().GetStatus())
	require.WithinDuration(t, time.Now().AddDate(0, 0, 30), expiresAt(t, got.GetPost()), time.Minute)

	// A failed checkout that later settles still counts (late payment):
	// its credit waits for the next post, the post is not paid twice.
	deps.Checkout.Pay(prompt)
	res, err := deps.Svc.ReconcilePostPayments(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.LatePaid)
	cfg, err = me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, []*atsv1.PostCredits{{Days: 14, Count: 1}}, protoCredits(cfg))
}

// Several posts, one payment: the catalog lists one post of each length,
// a purchase of n posts costs n times as much (no volume discount) and
// grants one credit per post; prices come from ui/data/plans.json.
func (s *PostSuite) TestPaidPost_PacksAndPrices() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")

	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	prices := map[string]int32{}
	for _, p := range cfg.GetPrices() {
		prices[p.GetProductId()] = p.GetUsdCents()
		require.EqualValues(t, 1, p.GetPosts())
	}
	require.Equal(t, map[string]int32{
		"post_14d": 700, "post_30d": 1300, "post_60d": 2600, "post_90d": 3900,
	}, prices)
	require.EqualValues(t, 10, cfg.GetMaxPostsPerPurchase())

	for _, bad := range []string{"starter", "ats_report", "post_7d", "post_7d_x5", "post_21d", "post_30d_x11", "post_120d"} {
		_, err = me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: bad})
		require.Equal(t, connect.CodeInvalidArgument, code(err), "%s is not sold here", bad)
	}

	// 3 jobs × 1 month and 1 job × 3 months are the same money, one payment.
	for _, tc := range []struct {
		id          string
		cents       int32
		posts, days int32
	}{{"post_30d_x3", 3900, 3, 30}, {"post_90d", 3900, 1, 90}} {
		b, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: tc.id})
		require.NoError(t, err)
		require.EqualValues(t, tc.cents, b.GetPayment().GetUsdCents(), tc.id)
		require.EqualValues(t, tc.posts, b.GetPayment().GetPosts(), tc.id)
		require.EqualValues(t, tc.days, b.GetPayment().GetDays(), tc.id)
		require.Equal(t, "US$39", b.GetPayment().GetDisplay(), tc.id)
	}

	bought, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_14d_x5"})
	require.NoError(t, err)
	pay := bought.GetPayment()
	require.EqualValues(t, 3500, pay.GetUsdCents(), "5 × US$7")
	require.EqualValues(t, 5, pay.GetPosts())
	require.EqualValues(t, 14, pay.GetDays())
	row, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), pay.GetPaymentId())
	require.NoError(t, err)
	require.EqualValues(t, 3500, row.AmountCents)
	require.Equal(t, "post_14d_x5", row.PlanID)
	st := s.pay(ctx, deps, srv, poster, pay.GetPaymentId())
	require.Empty(t, st.GetPostId(), "a pack bought on its own is for no post yet")
	// The activation is applied once, however often it is seen.
	_, err = deps.Svc.ReconcilePostPayments(ctx)
	require.NoError(t, err)
	_, err = me.GetPostPayment(ctx, &atsv1.GetPostPaymentRequest{PaymentId: pay.GetPaymentId()})
	require.NoError(t, err)
	cfg, err = me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, []*atsv1.PostCredits{{Days: 14, Count: 5}}, protoCredits(cfg))

	// A 14-day post uses a credit at once; a 30-day one still needs paying.
	used, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	require.Nil(t, used.GetPayment())
	require.Equal(t, "open", used.GetPost().GetStatus())
	require.False(t, used.GetPost().GetFree())
	other, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30})
	require.NoError(t, err)
	require.NotNil(t, other.GetPayment())
	cfg, err = me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, []*atsv1.PostCredits{{Days: 14, Count: 4}}, protoCredits(cfg))
	require.True(t, cfg.GetFreePostAvailable(), "the free post is still there for a 7-day post")
}

// Extending a live post buys more days at the per-length price, added to
// its end once paid; the reminder before it ends links to that.
func (s *PostSuite) TestPaidPost_ExtendAndExpiry() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	created, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	id := created.GetPost().GetId()
	end := expiresAt(t, created.GetPost())

	ext, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 14})
	require.NoError(t, err)
	require.Equal(t, "post_14d", ext.GetPayment().GetProductId())
	require.EqualValues(t, 700, ext.GetPayment().GetUsdCents())
	require.Equal(t, "open", ext.GetPost().GetStatus(), "it keeps running meanwhile")
	require.Equal(t, end, expiresAt(t, ext.GetPost()), "no days before payment")

	s.pay(ctx, deps, srv, poster, ext.GetPayment().GetPaymentId())
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, end.AddDate(0, 0, 14), expiresAt(t, got.GetPost()), "14 days added to its end")
	ls := s.listing(ctx, deps, id)
	require.Len(t, ls, 2)
	require.True(t, ls[1].Listed)
	require.Equal(t, end.AddDate(0, 0, 14).Format(time.RFC3339), ls[1].Post.ExpiresAt, "the board learns the new end")

	// The reminder: once per end time, 48 hours before, with the extend link.
	n, err := deps.Svc.RemindExpiringPosts(ctx, 50)
	require.NoError(t, err)
	require.Zero(t, n, "21 days left: no reminder yet")
	soon := time.Now().Add(24 * time.Hour).Truncate(time.Second)
	s.setExpiry(ctx, deps, id, soon)
	n, err = deps.Svc.RemindExpiringPosts(ctx, 50)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	n, err = deps.Svc.RemindExpiringPosts(ctx, 50)
	require.NoError(t, err)
	require.Zero(t, n, "once per end time")
	reminders := s.outboxPayloads(ctx, deps, models.OutboxKindPostExpiring, id)
	require.Len(t, reminders, 1)
	require.Equal(t, poster, reminders[0]["profile_id"])
	require.Equal(t, "House help", reminders[0]["job_title"])
	require.Equal(t, soon.UTC().Format("2 January 2006, 15:04")+" UTC", reminders[0]["expires_at"])
	require.Equal(t, "https://stawicv.test/post-job/?extend="+id, reminders[0]["extend_url"])

	// Its end passes: off the board, and seekers no longer find it.
	s.setExpiry(ctx, deps, id, time.Now().Add(-time.Minute))
	n, err = deps.Svc.ExpirePosts(ctx, 50)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	ls = s.listing(ctx, deps, id)
	require.False(t, ls[len(ls)-1].Listed)
	require.Equal(t, models.ListingReasonExpired, ls[len(ls)-1].Reason)

	// Paying for an expired post puts it back up from the payment.
	back, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 90})
	require.NoError(t, err)
	require.Equal(t, "post_90d", back.GetPayment().GetProductId())
	require.EqualValues(t, 3900, back.GetPayment().GetUsdCents(), "3 months: 3 × US$13")
	s.pay(ctx, deps, srv, poster, back.GetPayment().GetPaymentId())
	got, err = me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, "open", got.GetPost().GetStatus())
	require.WithinDuration(t, time.Now().AddDate(0, 0, 90), expiresAt(t, got.GetPost()), time.Minute, "a 3-month post stays up 3 months")
	ls = s.listing(ctx, deps, id)
	require.True(t, ls[len(ls)-1].Listed)
}

// A refund (recorded by an operator after paying the money back, refund
// policy: within 14 days) takes down every post the payment paid for and
// withdraws its unused credits.
func (s *PostSuite) TestPaidPost_Refund() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)

	admin := httptest.NewServer(httpmw.RequireAdmin(httpmw.AdminAuthConfig{AllowUnauthenticated: true}, handlers.PostRefundHandler(deps.Svc)))
	t.Cleanup(admin.Close)
	refund := func(id string) (int, map[string]any) {
		body, _ := json.Marshal(map[string]string{"payment_id": id})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, admin.URL, bytes.NewReader(body))
		require.NoError(t, err)
		resp, err := admin.Client().Do(req)
		require.NoError(t, err)
		defer func() { _ = resp.Body.Close() }()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	// A single paid post.
	single, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	prompt := single.GetPayment().GetPaymentId()
	code0, _ := refund(prompt)
	require.Equal(t, http.StatusConflict, code0, "an unpaid payment cannot be refunded")
	s.pay(ctx, deps, srv, poster, prompt)

	status, out := refund(prompt)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, []any{single.GetPost().GetId()}, out["posts_taken_down"])
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: single.GetPost().GetId()})
	require.NoError(t, err)
	require.Equal(t, "refunded", got.GetPost().GetStatus())
	require.False(t, got.GetPost().GetRenewable())
	ls := s.listing(ctx, deps, single.GetPost().GetId())
	require.False(t, ls[len(ls)-1].Listed, "off the board")
	row, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), prompt)
	require.NoError(t, err)
	require.Equal(t, billing.StatusRefunded, row.Status)
	st, err := me.GetPostPayment(ctx, &atsv1.GetPostPaymentRequest{PaymentId: prompt})
	require.NoError(t, err)
	require.Equal(t, "refunded", st.GetStatus())
	status, out = refund(prompt)
	require.Equal(t, http.StatusOK, status, "recording it twice is harmless")
	require.Empty(t, out["posts_taken_down"])

	// A pack: the posts it put up come down, its unused credits go.
	pack, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_30d_x5"})
	require.NoError(t, err)
	s.pay(ctx, deps, srv, poster, pack.GetPayment().GetPaymentId())
	used, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()}) // a month: uses a credit
	require.NoError(t, err)
	require.Equal(t, "open", used.GetPost().GetStatus())
	status, out = refund(pack.GetPayment().GetPaymentId())
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, []any{used.GetPost().GetId()}, out["posts_taken_down"])
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Empty(t, cfg.GetCredits(), "the pack's unused credits are withdrawn")

	status, _ = refund("chk_unknown")
	require.Equal(t, http.StatusNotFound, status)

	// Only admins reach it in production.
	locked := httptest.NewServer(httpmw.RequireAdmin(httpmw.AdminAuthConfig{}, handlers.PostRefundHandler(deps.Svc)))
	t.Cleanup(locked.Close)
	resp, err := locked.Client().Post(locked.URL, "application/json", bytes.NewReader([]byte(`{"payment_id":"`+prompt+`"}`)))
	require.NoError(t, err)
	_ = resp.Body.Close()
	require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

// A job sent by WhatsApp that needs paying: the checkout link goes back on
// WhatsApp through the intake reply, as well as on the page.
func (s *PostSuite) TestPaidPost_WhatsAppIntakeGetsPaymentLink() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	phone := newPhone()
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, phone)
	h := handlers.IntakeHandler{Service: deps.Svc}

	// The first post by message is the free one: no payment link.
	require.NoError(t, h.Handle(ctx, nil, inbound("wamid-"+util.IDString(), phone, swahiliPost)))
	token := tokenOf(s.intakeReplies(ctx, deps, phone)[0].Link)
	claimed, err := srv.as(poster, "").ClaimPostDraft(ctx, &atsv1.ClaimPostDraftRequest{Token: token})
	require.NoError(t, err)
	first, err := srv.as(poster, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: claimed.GetPost(), DraftToken: token})
	require.NoError(t, err)
	require.True(t, first.GetPost().GetFree())
	require.Len(t, s.intakeReplies(ctx, deps, phone), 1)

	// The next one needs paying: the link is sent back on WhatsApp.
	require.NoError(t, h.Handle(ctx, nil, inbound("wamid-"+util.IDString(), phone, swahiliPost)))
	replies := s.intakeReplies(ctx, deps, phone)
	require.Len(t, replies, 2)
	token = tokenOf(replies[1].Link)
	claimed, err = srv.as(poster, "").ClaimPostDraft(ctx, &atsv1.ClaimPostDraftRequest{Token: token})
	require.NoError(t, err)
	second, err := srv.as(poster, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: claimed.GetPost(), DraftToken: token})
	require.NoError(t, err)
	require.NotNil(t, second.GetPayment())
	replies = s.intakeReplies(ctx, deps, phone)
	require.Len(t, replies, 3)
	pay := replies[2]
	require.Equal(t, business.IntakeReplyPay, pay.Kind)
	require.Equal(t, "whatsapp", pay.Channel)
	require.Equal(t, "sw", pay.Lang)
	require.Equal(t, second.GetPayment().GetRedirectUrl(), pay.Link)
	require.Equal(t, "Cook", pay.Job)
	payText := renderSyncedReply(t, s.intakePayloads(ctx, deps, phone)[2])
	require.Contains(t, payText, pay.Link, "the synced template carries the checkout link")

	// Someone else's draft token sends nothing to that number.
	other := "other-" + util.IDString()
	deps.Emails.VerifyPhone(other, newPhone())
	_, err = srv.as(other, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14, DraftToken: token})
	require.NoError(t, err)
	require.Len(t, s.intakeReplies(ctx, deps, phone), 3)
}

// outboxPayloads is the outbox rows of kind about jobID.
func (s *PostSuite) outboxPayloads(ctx context.Context, deps *Deps, kind, jobID string) []map[string]any {
	t := s.T()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var rows []models.OutboxMessage
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Where("kind = ? AND payload_json LIKE ?", kind, "%"+jobID+"%").
		Order("created_at, id").Find(&rows).Error)
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(r.PayloadJSON), &m))
		out = append(out, m)
	}
	return out
}

// adminRefund records a refund of paymentID through the operator endpoint.
func (s *PostSuite) adminRefund(ctx context.Context, deps *Deps, paymentID string) (int, map[string]any) {
	t := s.T()
	rec := httptest.NewRecorder()
	body, _ := json.Marshal(map[string]string{"payment_id": paymentID})
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/_admin/posts/refund", bytes.NewReader(body))
	httpmw.RequireAdmin(httpmw.AdminAuthConfig{AllowUnauthenticated: true}, handlers.PostRefundHandler(deps.Svc)).ServeHTTP(rec, req)
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return rec.Code, out
}

// Refunding a payment that added days takes back only those days: the
// post stays up to its earlier end, or comes down when that has passed.
func (s *PostSuite) TestPaidPost_RefundExtensionTakesBackItsDays() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	created, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()}) // free, 7 days
	require.NoError(t, err)
	id := created.GetPost().GetId()
	end := expiresAt(t, created.GetPost())

	ext, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 14})
	require.NoError(t, err)
	s.pay(ctx, deps, srv, poster, ext.GetPayment().GetPaymentId())
	code0, out := s.adminRefund(ctx, deps, ext.GetPayment().GetPaymentId())
	require.Equal(t, http.StatusOK, code0)
	require.Empty(t, out["posts_taken_down"])
	require.Equal(t, []any{id}, out["posts_shortened"])
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, "open", got.GetPost().GetStatus(), "the free post keeps running")
	require.Equal(t, end, expiresAt(t, got.GetPost()), "back to its end before the extension")
	ls := s.listing(ctx, deps, id)
	require.True(t, ls[len(ls)-1].Listed)
	require.Equal(t, end.Format(time.RFC3339), ls[len(ls)-1].Post.ExpiresAt, "the board learns the earlier end")
	// Recording it again takes nothing more.
	_, out = s.adminRefund(ctx, deps, ext.GetPayment().GetPaymentId())
	require.Empty(t, out["posts_shortened"])
	got, err = me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, end, expiresAt(t, got.GetPost()))

	// Extended in its last day, refunded after the earlier end passed:
	// it comes down.
	ext2, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 14})
	require.NoError(t, err)
	s.pay(ctx, deps, srv, poster, ext2.GetPayment().GetPaymentId())
	s.setExpiry(ctx, deps, id, time.Now().Add(13*24*time.Hour)) // 14 days added, earlier end a day ago
	_, out = s.adminRefund(ctx, deps, ext2.GetPayment().GetPaymentId())
	require.Equal(t, []any{id}, out["posts_taken_down"])
	got, err = me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, "refunded", got.GetPost().GetStatus())
}

// A full refund the checkout reports is applied by the sweep, through the
// same path as the operator endpoint; a partial one is left to an
// operator; nothing happens without a refund.
func (s *PostSuite) TestPaidPost_RefundSeenAtCheckout() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	full, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	s.pay(ctx, deps, srv, poster, full.GetPayment().GetPaymentId())
	part, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30})
	require.NoError(t, err)
	s.pay(ctx, deps, srv, poster, part.GetPayment().GetPaymentId())

	n, err := deps.Svc.SweepPostRefunds(ctx, 100)
	require.NoError(t, err)
	require.Zero(t, n, "no refunds yet")

	deps.Checkout.Refund(full.GetPayment().GetPaymentId(), billing.RefundFull)
	deps.Checkout.Refund(part.GetPayment().GetPaymentId(), billing.RefundPartial)
	n, err = deps.Svc.SweepPostRefunds(ctx, 100)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: full.GetPost().GetId()})
	require.NoError(t, err)
	require.Equal(t, "refunded", got.GetPost().GetStatus())
	got, err = me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: part.GetPost().GetId()})
	require.NoError(t, err)
	require.Equal(t, "open", got.GetPost().GetStatus(), "a partial refund is an operator's call")
	row, err := deps.Ledger.GetByPromptID(repository.SystemScope(ctx, "test"), full.GetPayment().GetPaymentId())
	require.NoError(t, err)
	require.Equal(t, billing.StatusRefunded, row.Status)

	n, err = deps.Svc.SweepPostRefunds(ctx, 100)
	require.NoError(t, err)
	require.Zero(t, n, "a refunded checkout is not refunded twice")
}

// A post the limits would refuse opens no checkout: the poster is not sent
// to pay for something that cannot go up.
func (s *PostSuite) TestPaidPost_LimitsCheckedBeforeCheckout() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	deps.Svc.PostLimits = repository.PostLimits{PerPosterPerDay: 2, OpenPerPoster: 1, GlobalPerDay: 100}
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	first, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()}) // free, running
	require.NoError(t, err)

	opened := deps.Checkout.Opened()
	_, err = me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.Equal(t, connect.CodeResourceExhausted, code(err), "one running post at most")
	require.Equal(t, opened, deps.Checkout.Opened(), "no checkout opened")

	// Close it: one more may go up, then the daily limit (2) is reached.
	_, err = me.CloseMyPost(ctx, &atsv1.CloseMyPostRequest{Id: first.GetPost().GetId()})
	require.NoError(t, err)
	second, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	require.NotNil(t, second.GetPayment())
	s.pay(ctx, deps, srv, poster, second.GetPayment().GetPaymentId())
	opened = deps.Checkout.Opened()
	_, err = me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30})
	require.Equal(t, connect.CodeResourceExhausted, code(err))
	require.Equal(t, opened, deps.Checkout.Opened())

	// Paying to put an expired post back up is refused at the running limit too.
	s.setExpiry(ctx, deps, second.GetPost().GetId(), time.Now().Add(-time.Hour))
	_, err = deps.Svc.ExpirePosts(ctx, 10)
	require.NoError(t, err)
	deps.Svc.PostLimits = repository.PostLimits{PerPosterPerDay: 5, OpenPerPoster: 1, GlobalPerDay: 100}
	third, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_30d_x5"})
	require.NoError(t, err)
	s.pay(ctx, deps, srv, poster, third.GetPayment().GetPaymentId())
	_, err = me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()}) // a paid month, running
	require.NoError(t, err)
	opened = deps.Checkout.Opened()
	_, err = me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: second.GetPost().GetId(), DurationDays: 14})
	require.Equal(t, connect.CodeResourceExhausted, code(err))
	require.Equal(t, opened, deps.Checkout.Opened())
}

// Abandoned checkouts do not use up the day's posts: posts awaiting
// payment count only against their own cap, and are deleted after a week.
func (s *PostSuite) TestPaidPost_UnpaidPostsCappedAndPurged() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	deps.Svc.PostLimits = repository.PostLimits{PerPosterPerDay: 2, OpenPerPoster: 5, GlobalPerDay: 100, WaitingPerPoster: 2}
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	var waiting []*atsv1.CreatePostResponse
	for range 2 {
		w, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
		require.NoError(t, err)
		waiting = append(waiting, w)
	}
	opened := deps.Checkout.Opened()
	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30})
	require.Equal(t, connect.CodeResourceExhausted, code(err), "two posts waiting for payment at most")
	require.Equal(t, opened, deps.Checkout.Opened())

	// The day's posts are still all there: the free one and one paid.
	free, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	require.True(t, free.GetPost().GetFree())
	s.pay(ctx, deps, srv, poster, waiting[0].GetPayment().GetPaymentId())
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: waiting[0].GetPost().GetId()})
	require.NoError(t, err)
	require.Equal(t, "open", got.GetPost().GetStatus())

	// A week later the abandoned one is gone; a late payment still counts.
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), false).
		Exec("UPDATE ats_posts SET created_at = ?, pending_since = created_at - interval '8 days' WHERE job_id IN ?", time.Now().AddDate(0, 0, -8),
			[]string{waiting[0].GetPost().GetId(), waiting[1].GetPost().GetId()}).Error)
	n, err := deps.Svc.PurgeUnpaidPosts(ctx, 100)
	require.NoError(t, err)
	require.Equal(t, 1, n, "only the one still waiting")
	_, err = me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: waiting[1].GetPost().GetId()})
	require.Equal(t, connect.CodeNotFound, code(err))
	s.pay(ctx, deps, srv, poster, waiting[1].GetPayment().GetPaymentId())
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, []*atsv1.PostCredits{{Days: 14, Count: 1}}, protoCredits(cfg))
}

// A post made at a paid length and not paid yet becomes the free post when
// the poster picks the free length instead.
func (s *PostSuite) TestPaidPost_UnpaidPostCanBecomeTheFreePost() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	w, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30})
	require.NoError(t, err)
	opened := deps.Checkout.Opened()
	ren, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: w.GetPost().GetId(), DurationDays: 7})
	require.NoError(t, err)
	require.Nil(t, ren.GetPayment())
	require.Equal(t, opened, deps.Checkout.Opened())
	require.Equal(t, "open", ren.GetPost().GetStatus())
	require.True(t, ren.GetPost().GetFree())
	require.WithinDuration(t, time.Now().AddDate(0, 0, 7), expiresAt(t, ren.GetPost()), time.Minute)
	require.Len(t, s.listing(ctx, deps, w.GetPost().GetId()), 1)
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.False(t, cfg.GetFreePostAvailable())
}

// Days bought for a post whose end passed before the sweep closed it run
// from the payment, not from the lapsed end.
func (s *PostSuite) TestPaidPost_ExtensionOfLapsedPostRunsFromNow() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	created, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	id := created.GetPost().GetId()
	ext, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 14})
	require.NoError(t, err)
	s.setExpiry(ctx, deps, id, time.Now().Add(-3*time.Hour)) // lapsed, not swept yet
	s.pay(ctx, deps, srv, poster, ext.GetPayment().GetPaymentId())
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().AddDate(0, 0, 14), expiresAt(t, got.GetPost()), time.Minute)
}

// A paid checkout whose activation never completed can be recorded as
// refunded only with force; after that nothing is granted for it.
func (s *PostSuite) TestPaidPost_ForceRefundOfStuckActivation() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	bought, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_30d_x5"})
	require.NoError(t, err)
	prompt := bought.GetPayment().GetPaymentId()
	// Paid at the provider, activation not run (as after exhausted retries).
	_, _, err = deps.Ledger.ResolveStatus(repository.SystemScope(ctx, "test"), prompt, billing.StatusPaid, "", "")
	require.NoError(t, err)

	code0, _ := s.adminRefund(ctx, deps, prompt)
	require.Equal(t, http.StatusConflict, code0, "it may be being applied")
	rec := httptest.NewRecorder()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", bytes.NewReader([]byte(`{"payment_id":"`+prompt+`","force":true}`)))
	httpmw.RequireAdmin(httpmw.AdminAuthConfig{AllowUnauthenticated: true}, handlers.PostRefundHandler(deps.Svc)).ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	deps.Checkout.Pay(prompt)
	_, err = deps.Svc.ReconcilePostPayments(ctx)
	require.NoError(t, err)
	st, err := me.GetPostPayment(ctx, &atsv1.GetPostPaymentRequest{PaymentId: prompt})
	require.NoError(t, err)
	require.Equal(t, "refunded", st.GetStatus())
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Empty(t, cfg.GetCredits(), "nothing granted for a refunded checkout")
}

// A credit withdrawn by a refund cannot be spent by a create racing it.
func (s *PostSuite) TestPaidPost_WithdrawnCreditCannotBeSpent() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	pack, err := me.BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_14d_x5"})
	require.NoError(t, err)
	s.pay(ctx, deps, srv, poster, pack.GetPayment().GetPaymentId())
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)

	var wg sync.WaitGroup
	results := make(chan *atsv1.CreatePostResponse, 4)
	for range 4 {
		wg.Go(func() {
			if r, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14}); err == nil {
				results <- r
			}
		})
	}
	wg.Go(func() { s.adminRefund(ctx, deps, pack.GetPayment().GetPaymentId()) })
	wg.Wait()
	close(results)
	// However the race fell, no post is up on a withdrawn credit.
	_, _ = s.adminRefund(ctx, deps, pack.GetPayment().GetPaymentId())
	for r := range results {
		got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: r.GetPost().GetId()})
		require.NoError(t, err)
		require.NotEqual(t, "open", got.GetPost().GetStatus(), "post %s is up on a refunded pack", r.GetPost().GetId())
	}
	require.NotNil(t, cfg)
	cfg, err = me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Empty(t, cfg.GetCredits())
}
