package tests

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
)

// dropper is the service behind a connection that can be cut the moment the
// answer is written: the request's context is cancelled and no byte of the
// answer arrives, as when the caller disconnects.
type dropper struct {
	next http.Handler
	drop atomic.Bool
}

func (d *dropper) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !d.drop.CompareAndSwap(true, false) {
		d.next.ServeHTTP(w, r)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	d.next.ServeHTTP(&cutWriter{ResponseWriter: w, cut: cancel}, r.WithContext(ctx))
	panic(http.ErrAbortHandler)
}

type cutWriter struct {
	http.ResponseWriter
	cut context.CancelFunc
}

func (c *cutWriter) WriteHeader(int) { c.cut() }

func (c *cutWriter) Write([]byte) (int, error) {
	c.cut()
	return 0, http.ErrHandlerTimeout
}

func (s *PostSuite) startDroppable(t *testing.T) (context.Context, *Deps, hireServer, *dropper) {
	ctx, deps := s.CreateServiceWith(t, ServiceOptions{Mode: tenancy.ModeHybrid})
	mux, err := handlers.NewConnectMux(ctx, deps.Svc, handlers.ConnectOptions{AllowDevHeaders: true, Idempotency: deps.Idempotency})
	require.NoError(t, err)
	d := &dropper{next: mux}
	srv := httptest.NewServer(d)
	t.Cleanup(srv.Close)
	// On a reused connection net/http itself repeats a cut request that has
	// an Idempotency-Key; the tests see the loss and repeat it themselves.
	c := srv.Client()
	c.Transport.(*http.Transport).DisableKeepAlives = true
	return ctx, deps, hireServer{url: srv.URL, http: c}, d
}

// endLease moves key's claim into the past, beyond its lease.
func (s *PostSuite) endLease(ctx context.Context, deps *Deps, key string) {
	res := s.sysDB(ctx, deps).Exec("UPDATE ats_idempotency_keys SET claimed_at = ? WHERE key = ?", time.Now().Add(-time.Minute), key)
	require.NoError(s.T(), res.Error)
	require.EqualValues(s.T(), 1, res.RowsAffected, "the key is claimed")
}

func (s *PostSuite) requirePosts(ctx context.Context, me atsv1connect.AtsServiceClient, n int) []*atsv1.Post {
	mine, err := me.ListMyPosts(ctx, &atsv1.ListMyPostsRequest{})
	require.NoError(s.T(), err)
	require.Len(s.T(), mine.GetPosts(), n)
	return mine.GetPosts()
}

// paidPoster has used the free post: the next one opens a checkout.
func (s *PostSuite) paidPoster(ctx context.Context, deps *Deps, srv hireServer) (string, atsv1connect.AtsServiceClient) {
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(s.T(), err)
	return poster, me
}

// The caller disconnects after the post was made: the retry gets that post
// and its checkout at once, and nothing is made twice.
func (s *PostSuite) TestIdempotentPost_AnswerLostAfterCreate() {
	t := s.T()
	ctx, deps, srv, conn := s.startDroppable(t)
	poster, me := s.paidPoster(ctx, deps, srv)
	key := "lost-" + util.IDString()
	keyed := withHeader(srv, poster, "Idempotency-Key", key)
	req := &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30}

	conn.drop.Store(true)
	_, err := keyed.CreatePost(ctx, req)
	require.Error(t, err)
	made := s.requirePosts(ctx, me, 2)[0]

	got, err := keyed.CreatePost(ctx, req)
	require.NoError(t, err, "no wait: the answer was stored with the post")
	require.Equal(t, made.GetId(), got.GetPost().GetId())
	require.NotEmpty(t, got.GetPost().GetWorkspaceId())
	require.Equal(t, made.GetPendingPaymentId(), got.GetPayment().GetPaymentId())
	require.NotEmpty(t, got.GetPayment().GetRedirectUrl())
	s.requirePosts(ctx, me, 2)
	require.Equal(t, 1, deps.Checkout.Opened())
}

// The caller disconnects before anything was made: the key is held for the
// short lease, then a retry runs the request, once, however many come.
func (s *PostSuite) TestIdempotentPost_DisconnectBeforeCreate() {
	t := s.T()
	ctx, deps, srv, _ := s.startDroppable(t)
	poster, me := s.paidPoster(ctx, deps, srv)
	key := "gone-" + util.IDString()
	keyed := withHeader(srv, poster, "Idempotency-Key", key)
	req := &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30}

	callCtx, hangUp := context.WithCancel(ctx)
	ended := make(chan struct{})
	deps.Checkout.OnCreate = func(reqCtx context.Context) error {
		hangUp()
		<-reqCtx.Done() // the server sees the disconnect
		close(ended)
		return reqCtx.Err()
	}
	_, err := keyed.CreatePost(callCtx, req)
	require.Error(t, err)
	<-ended
	deps.Checkout.OnCreate = nil
	s.requirePosts(ctx, me, 1)

	_, err = keyed.CreatePost(ctx, req)
	require.Equal(t, connect.CodeAborted, connect.CodeOf(err), "held for its lease")

	s.endLease(ctx, deps, key)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if _, err := keyed.CreatePost(ctx, req); err != nil {
				require.Equal(t, connect.CodeAborted, connect.CodeOf(err))
			}
		})
	}
	wg.Wait()
	made := s.requirePosts(ctx, me, 2)[0]
	got, err := keyed.CreatePost(ctx, req)
	require.NoError(t, err)
	require.Equal(t, made.GetId(), got.GetPost().GetId())
	require.Equal(t, 1, deps.Checkout.Opened())
}

// A request still running when its claim is taken over makes nothing: only
// the retry's post exists, and the key answers with it.
func (s *PostSuite) TestIdempotentPost_TakenOverWhileStillRunning() {
	t := s.T()
	ctx, deps, srv, _ := s.startDroppable(t)
	poster, me := s.paidPoster(ctx, deps, srv)
	key := "slow-" + util.IDString()
	keyed := withHeader(srv, poster, "Idempotency-Key", key)
	req := &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30}

	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	deps.Checkout.OnCreate = func(context.Context) error {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		return nil
	}
	slow := make(chan error, 1)
	go func() {
		_, err := keyed.CreatePost(ctx, req)
		slow <- err
	}()
	<-started
	s.endLease(ctx, deps, key)
	got, err := keyed.CreatePost(ctx, req)
	require.NoError(t, err)
	close(release)
	require.Equal(t, connect.CodeAborted, connect.CodeOf(<-slow), "the first execution lost its claim")

	require.Equal(t, got.GetPost().GetId(), s.requirePosts(ctx, me, 2)[0].GetId())
	again, err := keyed.CreatePost(ctx, req)
	require.NoError(t, err, "the loser did not release the key")
	require.Equal(t, got.GetPost().GetId(), again.GetPost().GetId())
	require.Equal(t, got.GetPayment().GetPaymentId(), again.GetPayment().GetPaymentId())
}

// Adding days with a credit spends one credit, also when the answer is
// lost and the request repeated; a new request (another key) spends the
// next.
func (s *PostSuite) TestIdempotentPost_RenewSpendsOneCredit() {
	t := s.T()
	ctx, deps, srv, conn := s.startDroppable(t)
	poster, me := s.paidPoster(ctx, deps, srv)
	s.buyCredits(ctx, deps, srv, poster, "post_30d_x3")
	post := s.requirePosts(ctx, me, 1)[0]
	credits := func() []*atsv1.PostCredits {
		cfg, err := me.GetPostingConfig(ctx, &atsv1.GetPostingConfigRequest{})
		require.NoError(t, err)
		return protoCredits(cfg)
	}
	req := &atsv1.RenewMyPostRequest{Id: post.GetId(), DurationDays: 30}
	keyed := withHeader(srv, poster, "Idempotency-Key", "renew-"+util.IDString())

	conn.drop.Store(true)
	_, err := keyed.RenewMyPost(ctx, req)
	require.Error(t, err)
	for range 2 {
		got, err := keyed.RenewMyPost(ctx, req)
		require.NoError(t, err)
		require.Nil(t, got.GetPayment())
		require.Equal(t, expiresAt(t, post).AddDate(0, 0, 30), expiresAt(t, got.GetPost()))
	}
	require.Equal(t, []*atsv1.PostCredits{{Days: 30, Count: 2}}, credits())

	_, err = withHeader(srv, poster, "Idempotency-Key", "renew-"+util.IDString()).RenewMyPost(ctx, req)
	require.NoError(t, err)
	require.Equal(t, []*atsv1.PostCredits{{Days: 30, Count: 1}}, credits())
}

// A renewal that opens a checkout repeats with that checkout.
func (s *PostSuite) TestIdempotentPost_RenewRepeatsItsCheckout() {
	t := s.T()
	ctx, deps, srv, conn := s.startDroppable(t)
	poster, me := s.paidPoster(ctx, deps, srv)
	post := s.requirePosts(ctx, me, 1)[0]
	keyed := withHeader(srv, poster, "Idempotency-Key", "renew-"+util.IDString())
	req := &atsv1.RenewMyPostRequest{Id: post.GetId(), DurationDays: 30}
	conn.drop.Store(true)
	_, err := keyed.RenewMyPost(ctx, req)
	require.Error(t, err)
	got, err := keyed.RenewMyPost(ctx, req)
	require.NoError(t, err)
	require.Equal(t, s.requirePosts(ctx, me, 1)[0].GetPendingPaymentId(), got.GetPayment().GetPaymentId())
	require.Equal(t, 1, deps.Checkout.Opened())
}
