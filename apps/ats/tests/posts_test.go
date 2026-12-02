package tests

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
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

const posterPhone = "+254712345678"

func (s *PostSuite) start(t *testing.T) (context.Context, *Deps, hireServer) {
	ctx, deps := s.CreateServiceInMode(t, nil, tenancy.ModeHybrid)
	mux, err := handlers.NewConnectMux(ctx, deps.Svc, handlers.ConnectOptions{AllowDevHeaders: true, Idempotency: deps.Idempotency})
	require.NoError(t, err)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return ctx, deps, hireServer{url: srv.URL, http: srv.Client()}
}

// houseHelp is a valid post as a household writes it.
func houseHelp() *atsv1.PostInput {
	return &atsv1.PostInput{
		Occupation:    "House help",
		Description:   "Looking for a house help to cook, clean and care for two children. Live-in, Sundays off.",
		Town:          "Kisumu",
		Country:       "KE",
		Pay:           &atsv1.Pay{Min: 12000, Max: 15000, Period: "month"},
		ContactPhone:  "0712 345 678",
		ContactMethod: "both",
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

func (s *PostSuite) TestPost_CreateListsAndPublishes() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster, other := "poster-"+util.IDString(), "other-"+util.IDString()
	deps.Emails.VerifyPhone(poster, "+254 712 345 678")

	cfg, err := srv.as(poster, "").GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.True(t, cfg.GetEnabled())
	require.Empty(t, cfg.GetBlocker())
	require.Equal(t, []string{posterPhone}, cfg.GetVerifiedPhones())
	require.Equal(t, []int32{14, 21, 30}, cfg.GetDurationDays())

	created, err := srv.as(poster, "").CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	p := created.GetPost()
	require.Equal(t, "House help", p.GetTitle(), "the occupation is the title when none is given")
	require.Equal(t, posterPhone, p.GetContactPhone(), "the local number is stored as E.164")
	require.Equal(t, "KES", p.GetPay().GetCurrency(), "currency from the country")
	require.Equal(t, "open", p.GetStatus())
	require.Empty(t, p.GetHoldReason())
	exp, err := time.Parse(time.RFC3339, p.GetExpiresAt())
	require.NoError(t, err)
	require.WithinDuration(t, time.Now().AddDate(0, 0, 21), exp, time.Minute, "21 days by default")

	ls := s.listing(ctx, deps, p.GetId())
	require.Len(t, ls, 1)
	l := ls[0]
	require.True(t, l.Listed)
	require.Equal(t, int64(1), l.Revision)
	require.Equal(t, PostRegistry.PartitionID, l.PartitionID)
	require.Equal(t, "https://stawicv.test/jobs/{slug}/#contact", l.ApplyURLTemplate)
	require.Empty(t, l.EmployerName, "a household names no company")
	require.Contains(t, l.Description, "Mfanyakazi wa nyumbani", "the Swahili name helps search and matching")
	require.NotContains(t, l.Description, "712", "the number is never in the public text")
	require.NotNil(t, l.Post)
	require.Equal(t, poster, l.Post.PosterProfileID)
	require.Equal(t, posterPhone, l.Post.ContactPhone)
	require.Equal(t, "KE", l.Post.Country)
	require.Equal(t, "Kisumu", l.Post.City)
	require.Equal(t, int64(15000), l.Post.PayMax)
	require.Equal(t, "month", l.Post.PayPeriod)
	require.NotEmpty(t, l.Post.ContentHash)

	mine, err := srv.as(poster, "").ListMyPosts(ctx, &atsv1.ListMyPostsRequest{})
	require.NoError(t, err)
	require.Len(t, mine.GetPosts(), 1)

	// Nobody else sees or touches it, and it takes no applications.
	_, err = srv.as(other, "").GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: p.GetId()})
	require.Equal(t, connect.CodeNotFound, code(err))
	_, err = srv.as(other, "").CloseMyPost(ctx, &atsv1.CloseMyPostRequest{Id: p.GetId()})
	require.Equal(t, connect.CodeNotFound, code(err))
	theirs, err := srv.as(other, "").ListMyPosts(ctx, &atsv1.ListMyPostsRequest{})
	require.NoError(t, err)
	require.Empty(t, theirs.GetPosts())
	_, err = srv.as(other, "").ApplyToJob(ctx, &atsv1.ApplyToJobRequest{JobId: p.GetId(), Consent: true})
	require.Equal(t, connect.CodeNotFound, code(err), "posts take no in-site applications")
	// Nor is it any workspace's job.
	_, err = srv.as(poster, "").ListJobs(ctx, &atsv1.ListJobsRequest{})
	require.Equal(t, connect.CodePermissionDenied, code(err))
}

func (s *PostSuite) TestPost_Rules() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster, emailOnly := "poster-"+util.IDString(), "email-"+util.IDString()
	deps.Emails.VerifyPhone(poster, posterPhone)
	deps.Emails.Verify(emailOnly, "e@example.test")

	cfg, err := srv.as(emailOnly, "").GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
	require.NoError(t, err)
	require.True(t, cfg.GetEnabled())
	require.Equal(t, "phone_required", cfg.GetBlocker())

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
		{"email sign-in cannot post", emailOnly, houseHelp(), 0, connect.CodePermissionDenied, "phone number"},
		{"someone else's number", poster, with(func(p *atsv1.PostInput) { p.ContactPhone = "+254700000001" }), 0, connect.CodePermissionDenied, "signed in with"},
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
		{"odd duration", poster, houseHelp(), 10, connect.CodeInvalidArgument, "14, 21 or 30"},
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
	_, err = deps.Svc.CreatePost(other, business.PostInput{Occupation: "Cook"}, 0)
	require.ErrorIs(t, err, models.ErrPrecondition)
}

// Parallel creates cannot pass the per-poster daily limit together.
func (s *PostSuite) TestPost_DailyLimitHoldsUnderConcurrency() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, posterPhone)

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
	require.Equal(t, 3, codes[0], "3 posts a day: %v", codes)
	require.Equal(t, 5, codes[connect.CodeResourceExhausted], "%v", codes)
}

func (s *PostSuite) TestPost_EditCloseRenewExpire() {
	t := s.T()
	ctx, deps, srv := s.start(t)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, posterPhone)
	me := srv.as(poster, "")

	created, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 14})
	require.NoError(t, err)
	id := created.GetPost().GetId()
	require.False(t, created.GetPost().GetRenewable(), "14 days left: not yet renewable")
	_, err = me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id})
	require.Equal(t, connect.CodeFailedPrecondition, code(err))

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

	// Renewing puts it back for the new duration.
	ren, err := me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: id, DurationDays: 30})
	require.NoError(t, err)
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
	second, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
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
	deps.Emails.VerifyPhone(poster, posterPhone)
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
	require.True(t, strings.HasPrefix(mine.GetPosts()[0].GetContactPhone(), "+254"))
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
	deps.Emails.VerifyPhone(poster, posterPhone)
	me := srv.as(poster, "")

	first, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	s.setExpiry(ctx, deps, first.GetPost().GetId(), time.Now().Add(-time.Hour))
	_, err = deps.Svc.ExpirePosts(ctx, 10)
	require.NoError(t, err)
	for range 2 {
		_, err = me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
		require.NoError(t, err)
	}
	_, err = me.RenewMyPost(ctx, &atsv1.RenewMyPostRequest{Id: first.GetPost().GetId()})
	require.Equal(t, connect.CodeResourceExhausted, code(err), "two running already")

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
