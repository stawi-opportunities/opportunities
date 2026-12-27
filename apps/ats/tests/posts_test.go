package tests

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
)

// PostSuite covers free job posts end to end over Connect: the production
// interceptors (self-service routing, idempotency) under the hybrid RLS
// policy, with dev identity headers standing in for the JWT.
type PostSuite struct {
	ATSBaseTestSuite
}

func TestPostSuite(t *testing.T) {
	suite.Run(t, new(PostSuite))
}

// newPhone is a Kenyan mobile number no other test uses: the suite's tests
// share one database, and a phone is a free-post identity.
func newPhone() string {
	phoneSeq.Lock()
	defer phoneSeq.Unlock()
	phoneSeq.n++
	return fmt.Sprintf("+2547%02d%06d", time.Now().UnixNano()%90+10, phoneSeq.n)
}

var phoneSeq struct {
	sync.Mutex
	n int
}

func (s *PostSuite) start(t *testing.T) (context.Context, *Deps, hireServer) {
	return s.startWith(t, ServiceOptions{})
}

// startWith is start with opts (the tenancy mode is always hybrid).
func (s *PostSuite) startWith(t *testing.T, opts ServiceOptions) (context.Context, *Deps, hireServer) {
	opts.Mode = tenancy.ModeHybrid
	ctx, deps := s.CreateServiceWith(t, opts)
	mux, err := handlers.NewConnectMux(ctx, deps.Svc, handlers.ConnectOptions{AllowDevHeaders: true, Idempotency: deps.Idempotency})
	require.NoError(t, err)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return ctx, deps, hireServer{url: srv.URL, http: srv.Client()}
}

// houseHelp is a valid post as a household writes it.
func houseHelp() *atsv1.PostInput {
	return &atsv1.PostInput{
		Occupation:  "House help",
		Description: "Looking for a house help to cook, clean and care for two children. Live-in, Sundays off.",
		Town:        "Kisumu",
		Country:     "KE",
		Pay:         &atsv1.Pay{Min: 12000, Max: 15000, Period: "month"},
	}
}

func (s *PostSuite) listing(ctx context.Context, deps *Deps, jobID string) []eventsv1.EmployerListingV1 {
	t := s.T()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var rows []models.OutboxMessage
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Where("kind = ? AND idempotency_key LIKE ?", models.OutboxKindListing, "listing:"+jobID+":%").
		Order("created_at, id").Find(&rows).Error)
	out := make([]eventsv1.EmployerListingV1, 0, len(rows))
	for _, r := range rows {
		var l eventsv1.EmployerListingV1
		require.NoError(t, json.Unmarshal([]byte(r.PayloadJSON), &l))
		out = append(out, l)
	}
	return out
}

// setExpiry moves a post's expiry (time travel for the expiry rules).
func (s *PostSuite) setExpiry(ctx context.Context, deps *Deps, jobID string, at time.Time) {
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	require.NoError(s.T(), pool.DB(repository.SystemScope(ctx, "test"), false).
		Exec("UPDATE ats_posts SET expires_at = ? WHERE job_id = ?", at, jobID).Error)
}

// A household posts a job: it becomes a job in their personal Hire
// workspace, seekers apply on the site, the poster is told, and manages
// the applicant in Hire. Nobody else can reach any of it.
func (s *PostSuite) TestPost_CreateApplyAndManageInHire() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster, seeker, other := "poster-"+util.IDString(), "seeker-"+util.IDString(), "other-"+util.IDString()
	phone := newPhone()
	deps.Emails.VerifyPhone(poster, phone)

	cfg, err := srv.as(poster, "").GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.True(t, cfg.GetEnabled())
	require.Empty(t, cfg.GetBlocker())
	require.Empty(t, cfg.GetWorkspaceId(), "no workspace before the first post")
	require.Equal(t, []int32{7, 14, 30, 60, 90}, cfg.GetDurationDays())
	require.EqualValues(t, 7, cfg.GetDefaultDurationDays(), "the free post first")
	require.True(t, cfg.GetFreePostAvailable())
	require.EqualValues(t, 7, cfg.GetFreePostDays())

	created, err := srv.as(poster, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	p := created.GetPost()
	require.Equal(t, "House help", p.GetTitle(), "the occupation is the title when none is given")
	require.Equal(t, "KES", p.GetPay().GetCurrency(), "currency from the country")
	require.Equal(t, "open", p.GetStatus())
	require.NotEmpty(t, p.GetWorkspaceId())
	exp, err := time.Parse(time.RFC3339, p.GetExpiresAt())
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().AddDate(0, 0, 7), exp, time.Minute, "the free post: 7 days")
	require.True(t, p.GetFree())

	// The personal workspace is a Hire workspace the poster owns, with its
	// own partition (made once, through tenancy, like a company's).
	mine, err := srv.as(poster, "").ListMyWorkspaces(ctx, &atsv1.ListMyWorkspacesRequest{})
	require.NoError(t, err)
	require.Len(t, mine.GetWorkspaces(), 1)
	ws := mine.GetWorkspaces()[0]
	require.Equal(t, p.GetWorkspaceId(), ws.GetId())
	require.Equal(t, "personal", ws.GetKind())
	require.Equal(t, "owner", ws.GetRole())
	require.Len(t, deps.Partitions.Created, 1)
	s.buyCredits(ctx, deps, srv, poster, "post_30d_x5")
	second, err := srv.as(poster, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	require.Equal(t, "open", second.GetPost().GetStatus(), "a credit of the pack pays for it")
	require.Equal(t, ws.GetId(), second.GetPost().GetWorkspaceId(), "one personal workspace per poster")
	require.Len(t, deps.Partitions.Created, 1)
	cfg, err = srv.as(poster, "").GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, ws.GetId(), cfg.GetWorkspaceId())

	ls := s.listing(ctx, deps, p.GetId())
	require.Len(t, ls, 1)
	l := ls[0]
	require.True(t, l.Listed)
	require.Equal(t, ws.GetPartitionId(), l.PartitionID, "listed from the poster's workspace")
	require.Equal(t, "https://stawicv.test/jobs/{slug}/#apply", l.ApplyURLTemplate, "seekers apply on the job's page")
	require.Empty(t, l.EmployerName, "a household names no company")
	require.Contains(t, l.Description, "Mfanyakazi wa nyumbani", "the Swahili name helps search and matching")
	require.NotNil(t, l.Post)
	require.Equal(t, poster, l.Post.PosterProfileID)
	raw, err := json.Marshal(l)
	require.NoError(t, err)
	require.NotContains(t, string(raw), phone[4:], "no contact number anywhere in the listing")
	require.NotContains(t, string(raw), "contact_")

	// A seeker applies on the site; the poster is told.
	applied, err := srv.as(seeker, "").ApplyToJob(ctx, &atsv1.ApplyToJobRequest{JobId: p.GetId(), Consent: true})
	require.NoError(t, err)
	require.True(t, applied.GetCreated())
	notices := s.applicantNotices(ctx, deps, p.GetId())
	require.Len(t, notices, 1)
	require.Equal(t, poster, notices[0]["profile_id"])
	require.Equal(t, "House help", notices[0]["job_title"])
	require.Equal(t, "https://stawicv.test/ats/pipeline/?job="+p.GetId()+"&workspace="+ws.GetId(), notices[0]["applicants_url"])
	again, err := srv.as(seeker, "").ApplyToJob(ctx, &atsv1.ApplyToJobRequest{JobId: p.GetId(), Consent: true})
	require.NoError(t, err)
	require.False(t, again.GetCreated())
	require.Len(t, s.applicantNotices(ctx, deps, p.GetId()), 1, "one notice per application")

	// A post the catalog holds for review (or a moderator removed) takes
	// no applications, even from someone who has its id.
	deps.Catalog.Hide(second.GetPost().GetId())
	_, err = srv.as(seeker, "").ApplyToJob(ctx, &atsv1.ApplyToJobRequest{JobId: second.GetPost().GetId(), Consent: true})
	require.Equal(t, connect.CodeNotFound, code(err))

	// The poster manages the applicant in Hire: list, shortlist, reject.
	hire := srv.as(poster, ws.GetId())
	jobs, err := hire.ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.NoError(t, err)
	require.Len(t, jobs.GetJobs(), 2)
	pipeline, err := hire.ListApplications(ctx, &atsv1.ListApplicationsRequest{JobId: p.GetId()})
	require.NoError(t, err)
	require.Len(t, pipeline.GetApplications(), 1)
	app := pipeline.GetApplications()[0]
	require.Equal(t, seeker, app.GetProfileId())
	adv, err := hire.AdvanceApplication(ctx, &atsv1.AdvanceApplicationRequest{Id: app.GetId(), ToStage: "screen"})
	require.NoError(t, err)
	require.Equal(t, "screen", adv.GetApplication().GetStage())

	// The post's content and listing are managed on the Post a job page.
	_, err = hire.UpdateJob(ctx, &atsv1.UpdateJobRequest{Id: p.GetId(), Title: ptr("Changed")})
	require.Equal(t, connect.CodeFailedPrecondition, code(err))
	_, err = hire.CloseJob(ctx, &atsv1.CloseJobRequest{Id: p.GetId()})
	require.Equal(t, connect.CodeFailedPrecondition, code(err))
	_, err = hire.UnpublishJob(ctx, &atsv1.UnpublishJobRequest{Id: p.GetId()})
	require.Equal(t, connect.CodeFailedPrecondition, code(err))
	_, err = hire.CreateJob(ctx, &atsv1.CreateJobRequest{Title: "Driver"})
	require.Equal(t, connect.CodeFailedPrecondition, code(err), "a personal workspace holds posts only")

	// Nobody else sees or touches it.
	_, err = srv.as(other, "").GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: p.GetId()})
	require.Equal(t, connect.CodeNotFound, code(err))
	_, err = srv.as(other, "").CloseMyPost(ctx, &atsv1.CloseMyPostRequest{Id: p.GetId()})
	require.Equal(t, connect.CodeNotFound, code(err))
	theirs, err := srv.as(other, "").ListMyPosts(ctx, &atsv1.ListMyPostsRequest{})
	require.NoError(t, err)
	require.Empty(t, theirs.GetPosts())
	_, err = srv.as(other, ws.GetId()).ListApplications(ctx, &atsv1.ListApplicationsRequest{JobId: p.GetId()})
	require.Equal(t, connect.CodePermissionDenied, code(err), "another person naming the workspace is refused")
	_, err = srv.as(seeker, ws.GetId()).ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.Equal(t, connect.CodePermissionDenied, code(err), "an applicant has no role in it")
}

// applicantNotices is the poster's "new applicant" messages for jobID.
func (s *PostSuite) applicantNotices(ctx context.Context, deps *Deps, jobID string) []map[string]any {
	t := s.T()
	pool := deps.Frame.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
	var rows []models.OutboxMessage
	require.NoError(t, pool.DB(repository.SystemScope(ctx, "test"), true).
		Where("kind = ? AND payload_json LIKE ?", models.OutboxKindApplicantNew, "%"+jobID+"%").
		Order("created_at, id").Find(&rows).Error)
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(r.PayloadJSON), &m))
		out = append(out, m)
	}
	return out
}

func ptr[T any](v T) *T { return &v }

func (s *PostSuite) TestPost_Rules() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster, unverified := "poster-"+util.IDString(), "unverified-"+util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	deps.Emails.Unverified(unverified)

	cfg, err := srv.as(unverified, "").GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.True(t, cfg.GetEnabled())
	require.Equal(t, "verification_required", cfg.GetBlocker())

	with := func(f func(p *atsv1.PostInput)) *atsv1.PostInput {
		p := houseHelp()
		f(p)
		return p
	}
	cases := []struct {
		name string
		as   string
		post *atsv1.PostInput
		days int32
		want connect.Code
		msg  string
	}{
		{"an unverified account cannot post", unverified, houseHelp(), 0, connect.CodePermissionDenied, "verify"},
		{"phone in description", poster, with(func(p *atsv1.PostInput) { p.Description += " Call 0712 345 678 now." }), 0, connect.CodeInvalidArgument, "phone number"},
		{"link in description", poster, with(func(p *atsv1.PostInput) { p.Description += " Apply at jobs.example.com today" }), 0, connect.CodeInvalidArgument, "web address"},
		{"email in title", poster, with(func(p *atsv1.PostInput) { p.Title = "Write to me@x.co" }), 0, connect.CodeInvalidArgument, "email"},
		{"short description", poster, with(func(p *atsv1.PostInput) { p.Description = "Help needed" }), 0, connect.CodeInvalidArgument, "at least"},
		{"markup", poster, with(func(p *atsv1.PostInput) { p.Description += " <script>x</script>" }), 0, connect.CodeInvalidArgument, "plain text"},
		{"pay without period", poster, with(func(p *atsv1.PostInput) { p.Pay.Period = "" }), 0, connect.CodeInvalidArgument, "per hour"},
		{"pay min above max", poster, with(func(p *atsv1.PostInput) { p.Pay.Min = 20000 }), 0, connect.CodeInvalidArgument, "above"},
		{"no town", poster, with(func(p *atsv1.PostInput) { p.Town = " " }), 0, connect.CodeInvalidArgument, "town"},
		{"no job type", poster, with(func(p *atsv1.PostInput) { p.Occupation = "" }), 0, connect.CodeInvalidArgument, "job type"},
		{"start long after", poster, with(func(p *atsv1.PostInput) {
			p.StartDate = time.Now().AddDate(0, 6, 0).Format(time.DateOnly)
		}), 0, connect.CodeInvalidArgument, "start date"},
		{"odd duration", poster, houseHelp(), 10, connect.CodeInvalidArgument, "7, 14, 30, 60, 90"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := srv.as(tc.as, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: tc.post, DurationDays: tc.days})
			require.Equal(t, tc.want, code(err), "%v", err)
			require.Contains(t, err.Error(), tc.msg)
		})
	}
	mine, err := srv.as(poster, "").ListMyPosts(ctx, &atsv1.ListMyPostsRequest{})
	require.NoError(t, err)
	require.Empty(t, mine.GetPosts(), "nothing refused was stored")

	// An email-verified small business may post too.
	business := "biz-" + util.IDString()
	deps.Emails.Verify(business, "owner@example.test")
	_, err = srv.as(business, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
}

// Posting needs a Stawi CV token: a token for another partition (a
// different product) sees posting off.
func (s *PostSuite) TestPost_OnlyStawiCVAccounts() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	other := ClaimsContext(ctx, "another-tenant", "another-partition", "p-"+util.IDString())
	cfg, err := deps.Svc.GetPostingConfig(other)
	require.NoError(t, err)
	require.False(t, cfg.Enabled)
	_, _, err = deps.Svc.CreatePost(other, business.PostInput{Occupation: "Cook"}, 0, 0, "", false)
	require.ErrorIs(t, err, models.ErrPrecondition)
}

// GetPostingConfig says whether paid posting can be bought, from the same
// switch that gates the paid RPCs: off while the checkout is not wired, and
// off whenever posting itself is off for the caller.
func (s *PostSuite) TestGetPostingConfig_PaidAvailable() {
	cases := []struct {
		name        string
		noPayments  bool
		otherTenant bool
		wantEnabled bool
		wantPaid    bool
	}{
		{name: "payments wired", wantEnabled: true, wantPaid: true},
		{name: "payments not wired", noPayments: true, wantEnabled: true, wantPaid: false},
		{name: "posting off for the account", otherTenant: true, wantEnabled: false, wantPaid: false},
		{name: "posting off and payments not wired", noPayments: true, otherTenant: true},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			t := s.T()
			ctx, deps, srv := s.startWith(t, ServiceOptions{NoPayments: tc.noPayments})
			poster := "poster-" + util.IDString()
			deps.Emails.VerifyPhone(poster, newPhone())

			if tc.otherTenant {
				other := ClaimsContext(ctx, "another-tenant", "another-partition", poster)
				cfg, err := deps.Svc.GetPostingConfig(other)
				require.NoError(t, err)
				require.Equal(t, tc.wantEnabled, cfg.Enabled)
				require.Equal(t, tc.wantPaid, cfg.PaidAvailable)
				return
			}

			cfg, err := srv.as(poster, "").GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
			require.NoError(t, err)
			require.Equal(t, tc.wantEnabled, cfg.GetEnabled())
			require.Equal(t, tc.wantPaid, cfg.GetPaidAvailable())

			// The flag matches what a paid choice answers.
			_, err = srv.as(poster, "").BuyPostPack(ctx, &atsv1.BuyPostPackRequest{ProductId: "post_30d_x5"})
			if tc.wantPaid {
				require.NoError(t, err)
			} else {
				require.Equal(t, connect.CodeUnavailable, code(err))
			}
		})
	}
}

// Parallel creates cannot pass the per-poster daily limit together.
func (s *PostSuite) TestPost_DailyLimitHoldsUnderConcurrency() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	// The free post, then a pack: the parallel creates spend credits.
	_, err := srv.as(poster, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	s.buyCredits(ctx, deps, srv, poster, "post_30d_x10")

	var wg sync.WaitGroup
	var mu sync.Mutex
	codes := map[connect.Code]int{}
	for range 8 {
		wg.Go(func() {
			_, err := srv.as(poster, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				codes[0]++
				return
			}
			codes[code(err)]++
		})
	}
	wg.Wait()
	require.Equal(t, 2, codes[0], "3 posts a day, the free one included: %v", codes)
	require.Equal(t, 6, codes[connect.CodeResourceExhausted], "%v", codes)
	cfg, err := srv.as(poster, "").GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, []*atsv1.PostCredits{{Days: 30, Count: 8}}, protoCredits(cfg), "a refused create spends no credit")
}

func (s *PostSuite) TestPost_EditCloseRenewExpire() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")

	created, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	id := created.GetPost().GetId()
	require.True(t, created.GetPost().GetRenewable(), "days can be added to a running post")

	// An edit that asks the seeker for money is held by the scam check.
	edit := houseHelp()
	edit.Description = "House help wanted urgently. Registration fee of Ksh 500 before you start work."
	upd, err := me.UpdateMyPost(ctx, &atsv1.UpdateMyPostRequest{Id: id, Post: edit})
	require.NoError(t, err)
	require.Equal(t, "fee", upd.GetPost().GetHoldReason())
	ls := s.listing(ctx, deps, id)
	require.Len(t, ls, 2)
	require.Equal(t, "fee", ls[1].Post.HoldReason)
	require.NotEqual(t, ls[0].Post.ContentHash, ls[1].Post.ContentHash, "an edit changes the content hash")

	// Past its expiry, the sweep takes it off the board.
	s.setExpiry(ctx, deps, id, time.Now().Add(-time.Hour))
	n, err := deps.Svc.ExpirePosts(ctx, 50)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, "expired", got.GetPost().GetStatus())
	require.True(t, got.GetPost().GetRenewable())
	ls = s.listing(ctx, deps, id)
	last := ls[len(ls)-1]
	require.False(t, last.Listed)
	require.Equal(t, models.ListingReasonExpired, last.Reason)
	n, err = deps.Svc.ExpirePosts(ctx, 50)
	require.NoError(t, err)
	require.Zero(t, n, "an expired post is expired once")
	_, err = me.UpdateMyPost(ctx, &atsv1.UpdateMyPostRequest{Id: id, Post: houseHelp()})
	require.Equal(t, connect.CodeFailedPrecondition, code(err), "an expired post is renewed, not edited")

	// Renewing (paid for with a credit) puts it back for the new duration.
	s.buyCredits(ctx, deps, srv, poster, "post_30d_x5")
	ren, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 30})
	require.NoError(t, err)
	require.Nil(t, ren.GetPayment(), "a credit paid for it")
	require.Equal(t, "open", ren.GetPost().GetStatus())
	exp, err := time.Parse(time.RFC3339, ren.GetPost().GetExpiresAt())
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().AddDate(0, 0, 30), exp, time.Minute)
	ls = s.listing(ctx, deps, id)
	last = ls[len(ls)-1]
	require.True(t, last.Listed)
	require.Greater(t, last.Revision, ls[len(ls)-2].Revision)

	// Long after expiry it can no longer be renewed.
	s.setExpiry(ctx, deps, id, time.Now().Add(-time.Hour))
	_, err = deps.Svc.ExpirePosts(ctx, 50)
	require.NoError(t, err)
	s.setExpiry(ctx, deps, id, time.Now().AddDate(0, 0, -61))
	_, err = me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id})
	require.Equal(t, connect.CodeFailedPrecondition, code(err))

	// Closing is for good, and twice is harmless.
	second, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30})
	require.NoError(t, err)
	sid := second.GetPost().GetId()
	for range 2 {
		closed, err := me.CloseMyPost(ctx, &atsv1.CloseMyPostRequest{Id: sid})
		require.NoError(t, err)
		require.Equal(t, "closed", closed.GetPost().GetStatus())
	}
	ls = s.listing(ctx, deps, sid)
	require.Len(t, ls, 2, "one unlisting for two closes")
	require.Equal(t, models.ListingReasonClosed, ls[1].Reason)
	_, err = me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: sid})
	require.Equal(t, connect.CodeFailedPrecondition, code(err), "a closed post is not renewed")
}

// A retried create with the same Idempotency-Key posts once.
func (s *PostSuite) TestPost_IdempotentCreate() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	key := "post-" + util.IDString()
	var ids []string
	keyed := withHeader(srv, poster, "Idempotency-Key", key)
	for range 2 {
		resp, err := keyed.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
		require.NoError(t, err)
		ids = append(ids, resp.GetPost().GetId())
	}
	require.Equal(t, ids[0], ids[1])
	mine, err := srv.as(poster, "").ListMyPosts(ctx, &atsv1.ListMyPostsRequest{})
	require.NoError(t, err)
	require.Len(t, mine.GetPosts(), 1)
	require.NotEmpty(t, mine.GetPosts()[0].GetWorkspaceId())
}

// withHeader is h.as(profile, "") that also sends header name: value.
func withHeader(h hireServer, profile, name, value string) atsv1connect.AtsServiceClient {
	ic := connect.ClientInterceptor(func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				info.RequestHeader().Set("X-Profile-ID", profile)
				info.RequestHeader().Set("X-Tenant-ID", PostRegistry.TenantID)
				info.RequestHeader().Set("X-Partition-ID", PostRegistry.PartitionID)
				info.RequestHeader().Set(name, value)
			}
			return next(ctx, spec)
		}
	})
	return atsv1connect.NewAtsServiceClient(connect.NewClient(connecthttp.NewTransport(h.http, h.url), ic))
}

// Renewing an expired post counts against the running limit; edits are
// limited per post per day.
func (s *PostSuite) TestPost_RenewCapAndEditLimit() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	deps.Svc.PostLimits = repository.PostLimits{PerPosterPerDay: 5, OpenPerPoster: 2, GlobalPerDay: 100}
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")

	first, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	s.buyCredits(ctx, deps, srv, poster, "post_30d_x5")
	s.setExpiry(ctx, deps, first.GetPost().GetId(), time.Now().Add(-time.Hour))
	_, err = deps.Svc.ExpirePosts(ctx, 10)
	require.NoError(t, err)
	for range 2 {
		_, err = me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
		require.NoError(t, err)
	}
	_, err = me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: first.GetPost().GetId()})
	require.Equal(t, connect.CodeResourceExhausted, code(err), "two running already")
	cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.Equal(t, []*atsv1.PostCredits{{Days: 30, Count: 3}}, protoCredits(cfg), "the refused renewal spent no credit")

	second, err := me.ListMyPosts(ctx, &atsv1.ListMyPostsRequest{})
	require.NoError(t, err)
	id := second.GetPosts()[0].GetId()
	for i := range 10 {
		_, err := me.UpdateMyPost(ctx, &atsv1.UpdateMyPostRequest{Id: id, Post: houseHelp()})
		require.NoError(t, err, "edit %d", i+1)
	}
	_, err = me.UpdateMyPost(ctx, &atsv1.UpdateMyPostRequest{Id: id, Post: houseHelp()})
	require.Equal(t, connect.CodeResourceExhausted, code(err), "10 edits a day per post")
}

// Databases migrated before posts dropped their contact number have
// contact_phone/contact_method NOT NULL: the migration relaxes them, so
// new posts (which have none) can be written.
func (s *PostSuite) TestPost_MigrationRelaxesOldContactColumns() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	owner := s.OwnerDatastore(t, deps)
	db := owner.GetPool(ctx, datastore.DefaultPoolName).DB(repository.SystemScope(ctx, "test"), false)
	require.NoError(t, db.Exec(`UPDATE ats_posts SET contact_phone = '', contact_method = ''`).Error)
	require.NoError(t, db.Exec(`ALTER TABLE ats_posts ALTER COLUMN contact_phone SET NOT NULL, ALTER COLUMN contact_method SET NOT NULL`).Error)
	require.NoError(t, repository.Migrate(ctx, owner, "../migrations/0001"))
	var nullable []string
	require.NoError(t, db.Raw(`SELECT is_nullable FROM information_schema.columns
		WHERE table_name = 'ats_posts' AND column_name IN ('contact_phone', 'contact_method')`).Scan(&nullable).Error)
	require.Equal(t, []string{"YES", "YES"}, nullable)
}

// A personal workspace and company workspaces have separate limits: an
// employer who made their company workspaces today can still post.
func (s *PostSuite) TestPost_PersonalWorkspaceHasItsOwnLimits() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	owner := "owner-" + util.IDString()
	deps.Emails.VerifyPhone(owner, newPhone())
	for _, name := range []string{"Acme One", "Acme Two", "Acme Three"} {
		_, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: name})
		require.NoError(t, err)
	}
	_, err := srv.as(owner, "").CreateWorkspace(ctx, &atsv1.CreateWorkspaceRequest{Name: "Acme Four"})
	require.Equal(t, connect.CodeResourceExhausted, code(err), "3 company workspaces a day")
	created, err := srv.as(owner, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err, "the personal workspace is not a company workspace")
	require.NotEmpty(t, created.GetPost().GetWorkspaceId())
}
