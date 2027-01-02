package tests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/handlers"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
)

const testAdminSecret = "ats-admin-secret-0123456789"

// startPostWithAdmin starts the ATS Connect mux with admin routes configured
// and returns both the Connect client server and the raw admin HTTP server.
func (s *PostSuite) startPostWithAdmin(
	t *testing.T,
	admin httpmw.AdminAuthConfig,
	outbox handlers.OutboxDrainRunner,
) (context.Context, *Deps, hireServer) {
	t.Helper()
	ctx, deps := s.CreateServiceWith(t, ServiceOptions{Mode: tenancy.ModeHybrid})
	mux, err := handlers.NewConnectMux(ctx, deps.Svc, handlers.ConnectOptions{
		AllowDevHeaders: true,
		Idempotency:     deps.Idempotency,
		Admin:           &admin,
		Outbox:          outbox,
	})
	require.NoError(t, err)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return ctx, deps, hireServer{url: srv.URL, http: srv.Client()}
}

func callAdmin(t *testing.T, ctx context.Context, srv hireServer, path, token string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.url+path, nil)
	require.NoError(t, err)
	if token != "" {
		req.Header.Set("X-Admin-Token", token)
	}
	resp, err := srv.http.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	var body map[string]any
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&body))
	}
	return resp.StatusCode, body
}

// The scheduled sweep endpoints are admin-only: no public exposure. A
// missing or wrong secret is refused; the configured shared secret works.
func (s *PostSuite) TestSweepAdminEndpoints_RequireAdminAuth() {
	t := s.T()
	ctx, _, srv := s.startPostWithAdmin(t, httpmw.AdminAuthConfig{
		SharedSecret: testAdminSecret,
	}, nil)

	code, _ := callAdmin(t, ctx, srv, "/_admin/workspaces/sweep", "")
	require.Equal(t, http.StatusUnauthorized, code, "no token")
	code, _ = callAdmin(t, ctx, srv, "/_admin/workspaces/sweep", "wrong-secret-0123456789")
	require.Equal(t, http.StatusForbidden, code, "wrong token")
	code, body := callAdmin(t, ctx, srv, "/_admin/workspaces/sweep", testAdminSecret)
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, true, body["ok"])

	// Every scheduled sweep route is mounted behind the same admin gate.
	for _, path := range []string{
		"/_admin/posts/expiry-sweep",
		"/_admin/posts/payments/reconcile",
		"/_admin/posts/refunds/sweep",
		"/_admin/outbox/drain",
	} {
		code, _ := callAdmin(t, ctx, srv, path, "")
		require.Equal(t, http.StatusUnauthorized, code, path)
	}
}

// POST /_admin/posts/expiry-sweep closes an expired post once; repeating
// the pass is idempotent.
func (s *PostSuite) TestSweepAdminEndpoints_PostExpiryIdempotent() {
	t := s.T()
	ctx, deps, srv := s.startPostWithAdmin(t, httpmw.AdminAuthConfig{
		AllowUnauthenticated: true,
	}, nil)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	created, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()})
	require.NoError(t, err)
	id := created.GetPost().GetId()
	s.setExpiry(ctx, deps, id, time.Now().Add(-time.Hour))

	code, body := callAdmin(t, ctx, srv, "/_admin/posts/expiry-sweep", "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 1, body["posts_expired"])
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, "expired", got.GetPost().GetStatus())

	code, body = callAdmin(t, ctx, srv, "/_admin/posts/expiry-sweep", "")
	require.Equal(t, http.StatusOK, code)
	require.EqualValues(t, 0, body["posts_expired"], "already expired once")
}

// POST /_admin/posts/payments/reconcile applies a paid checkout once;
// repeating the pass does not grant or activate it twice.
func (s *PostSuite) TestSweepAdminEndpoints_PaymentReconcileIdempotent() {
	t := s.T()
	ctx, deps, srv := s.startPostWithAdmin(t, httpmw.AdminAuthConfig{
		AllowUnauthenticated: true,
	}, nil)
	poster := "poster-" + util.IDString()
	deps.Emails.VerifyPhone(poster, newPhone())
	me := srv.as(poster, "")
	_, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp()}) // free post used
	require.NoError(t, err)
	created, err := me.CreatePost(ctx, &atsv1.CreatePostRequest{Post: houseHelp(), DurationDays: 30})
	require.NoError(t, err)
	id, prompt := created.GetPost().GetId(), created.GetPayment().GetPaymentId()
	deps.Checkout.Pay(prompt)

	code, body := callAdmin(t, ctx, srv, "/_admin/posts/payments/reconcile", "")
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, true, body["ok"])
	require.EqualValues(t, 1, body["activated"])
	got, err := me.GetMyPost(ctx, &atsv1.GetMyPostRequest{Id: id})
	require.NoError(t, err)
	require.Equal(t, "open", got.GetPost().GetStatus())

	code, body = callAdmin(t, ctx, srv, "/_admin/posts/payments/reconcile", "")
	require.Equal(t, http.StatusOK, code)
	require.EqualValues(t, 0, body["activated"], "the payment activates once")
}

// POST /_admin/outbox/drain takes one bounded batch per call and never
// delivers the same row twice across overlapping/retried passes.
func (s *OutboxSuite) TestAdminOutboxDrainEndpoint_BoundedAndIdempotent() {
	t := s.T()
	fake, cli := newFakeNotification(t)
	ctx, deps := s.CreateServiceWithNotify(t, cli)
	fake.setFail(connect.CodeUnavailable)
	cands := []string{util.IDString(), util.IDString()}
	var ivs []string
	for _, cand := range cands {
		ivs = append(ivs, s.bookInterview(ctx, deps, cand))
	}
	fake.setFail(0)

	worker := &business.OutboxWorker{Outbox: deps.Outbox, Notify: cli, Batch: 1, RetryBase: time.Millisecond}
	mux, err := handlers.NewConnectMux(ctx, deps.Svc, handlers.ConnectOptions{
		AllowDevHeaders: true,
		Idempotency:     deps.Idempotency,
		Admin:           &httpmw.AdminAuthConfig{AllowUnauthenticated: true},
		Outbox:          worker,
	})
	require.NoError(t, err)
	call := func() map[string]any {
		rec := httptest.NewRecorder()
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/_admin/outbox/drain", nil)
		mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		require.Equal(t, true, body["ok"])
		return body
	}

	first := call()
	require.EqualValues(t, 1, first["notifications_claimed"], "Batch=1 bounds each pass")
	require.EqualValues(t, 1, first["notifications_sent"])
	// Drain the remaining queued rows (proposed + scheduled notices) one
	// bounded pass at a time until empty.
	for range 10 {
		next := call()
		claimed, _ := next["notifications_claimed"].(float64)
		require.LessOrEqual(t, claimed, float64(1), "each pass claims at most Batch rows")
		if claimed == 0 {
			break
		}
	}
	final := call()
	require.EqualValues(t, 0, final["notifications_claimed"], "no row is claimed twice once drained")
	require.EqualValues(t, 0, final["notifications_sent"])

	for i, cand := range cands {
		require.Len(t, fake.sentTo(cand), 1, "candidate must get one interview-scheduled email")
		require.Equal(t, models.OutboxSent, s.outboxRow(ctx, deps, ivs[i]).Status)
	}
}
