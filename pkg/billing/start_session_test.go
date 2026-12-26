package billing_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// StartSession posts once to the session's start path with the internal
// token, and reads checkout's outcome.
func TestHTTPCheckoutClient_StartSession(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		status      int
		body        string
		wantErr     bool
		wantOutcome string
	}{
		{"push", http.StatusOK, `{"ref":"s/1","outcome":"push","page_url":"https://pay.test/c/s1"}`, false, billing.StartOutcomePush},
		{"already started", http.StatusOK, `{"ref":"s/1","outcome":"started"}`, false, billing.StartOutcomeStarted},
		{"unauthorized", http.StatusUnauthorized, `{"error":"unauthorized"}`, true, ""},
		{"not found", http.StatusNotFound, `{"error":"not_found"}`, true, ""},
		{"server error", http.StatusBadGateway, `oops`, true, ""},
		{"error field on 200", http.StatusOK, `{"error":"internal"}`, true, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				require.Equal(t, http.MethodPost, r.Method)
				require.Equal(t, "/internal/v1/sessions/s%2F1/start", r.URL.EscapedPath())
				require.Equal(t, "tok", r.Header.Get("X-Checkout-Internal-Token"))
				require.Equal(t, "application/json", r.Header.Get("Content-Type"))
				body, _ := io.ReadAll(r.Body)
				require.JSONEq(t, `{}`, string(body))
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			t.Cleanup(srv.Close)
			c := billing.NewHTTPCheckoutClient(srv.URL, "tok", "")

			got, err := c.StartSession(context.Background(), "s/1")
			require.Equal(t, int32(1), calls.Load(), "never retried")
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantOutcome, got.Outcome)
		})
	}
}

func TestHTTPCheckoutClient_StartSessionRefusesEmptyRef(t *testing.T) {
	t.Parallel()
	c := billing.NewHTTPCheckoutClient("http://checkout.invalid", "tok", "")
	_, err := c.StartSession(context.Background(), "  ")
	require.Error(t, err)
}

// Without the internal token nothing is sent: checkout would refuse it,
// and the pay page starts the payment.
func TestHTTPCheckoutClient_StartSessionWithoutTokenSendsNothing(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)
	c := billing.NewHTTPCheckoutClient(srv.URL, "  ", "")

	_, err := c.StartSession(context.Background(), "s1")
	require.ErrorIs(t, err, billing.ErrStartNotConfigured)
	require.Zero(t, calls.Load())
}

// The start call has its own client with a short timeout: a slow checkout
// never holds the payer's Upgrade tap for the 30 s create-session budget.
func TestHTTPCheckoutClient_StartSessionHasItsOwnShortTimeout(t *testing.T) {
	t.Parallel()
	c := billing.NewHTTPCheckoutClient("http://checkout.invalid", "tok", "")
	require.NotNil(t, c.StartHTTPClient)
	require.NotSame(t, c.HTTPClient, c.StartHTTPClient)
	require.Positive(t, c.StartHTTPClient.Timeout)
	require.LessOrEqual(t, c.StartHTTPClient.Timeout, 10*time.Second)
	require.Less(t, c.StartHTTPClient.Timeout, c.HTTPClient.Timeout)

	// And it is the client the start uses.
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })
	c = billing.NewHTTPCheckoutClient(srv.URL, "tok", "")
	c.StartHTTPClient = &http.Client{Timeout: 50 * time.Millisecond}
	started := time.Now()
	_, err := c.StartSession(context.Background(), "s1")
	require.Error(t, err)
	require.Less(t, time.Since(started), 5*time.Second)
}

func TestHostedSessionRef(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, url, base, want string
		ok                    bool
	}{
		{"valid", "https://pay.stawi.org/c/abc123", "https://pay.stawi.org", "abc123", true},
		{"trailing slash", "https://pay.stawi.org/c/abc123/", "https://pay.stawi.org", "abc123", true},
		{"query", "https://pay.stawi.org/c/abc123?receipt=1", "https://pay.stawi.org", "abc123", true},
		{"no base configured", "https://pay.example/c/abc123", "", "abc123", true},
		{"host case-insensitive", "https://PAY.stawi.org/c/abc123", "https://pay.stawi.org/", "abc123", true},
		{"path prefix", "https://stawicv.com/pay/c/abc123", "https://stawicv.com/pay", "abc123", true},
		{"path prefix trailing slash", "https://stawicv.com/pay/c/abc123/", "https://stawicv.com/pay/", "abc123", true},
		{"wrong prefix", "https://stawicv.com/app/c/abc123", "https://stawicv.com/pay", "", false},
		{"root base does not accept a prefix", "https://stawicv.com/pay/c/abc123", "https://stawicv.com", "", false},
		{"wrong host", "https://evil.example/c/abc123", "https://pay.stawi.org", "", false},
		{"nested path", "https://pay.stawi.org/c/abc123/status", "https://pay.stawi.org", "", false},
		{"not a session page", "https://pay.stawi.org/l/abc123", "https://pay.stawi.org", "", false},
		{"no ref", "https://pay.stawi.org/c/", "https://pay.stawi.org", "", false},
		{"empty", "", "https://pay.stawi.org", "", false},
		{"relative", "/c/abc123", "", "", false},
		{"other scheme", "javascript://pay.stawi.org/c/abc123", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, ok := billing.HostedSessionRef(tc.url, tc.base)
			require.Equal(t, tc.ok, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestStartsDirect(t *testing.T) {
	t.Parallel()
	sub := billing.CheckoutResult{
		Status: billing.StatusRedirect, Route: billing.RouteCheckout, Kind: billing.KindSubscription,
		RedirectURL: "https://pay.stawi.org/c/abc", SinglePayable: true,
	}
	with := func(f func(*billing.CheckoutResult)) billing.CheckoutResult { r := sub; f(&r); return r }
	cases := []struct {
		name string
		res  billing.CheckoutResult
		want bool
	}{
		{"subscription checkout", sub, true},
		{"a month by mobile money", with(func(r *billing.CheckoutResult) { r.Kind = billing.KindInvoice }), true},
		{"one-time invoice", with(func(r *billing.CheckoutResult) { r.Kind, r.SinglePayable = billing.KindInvoice, false }), false},
		{"gateway pass (no kind)", with(func(r *billing.CheckoutResult) { r.Kind, r.SinglePayable = "", false }), false},
		{"failed", with(func(r *billing.CheckoutResult) { r.Status = billing.StatusFailed }), false},
		{"paid", with(func(r *billing.CheckoutResult) { r.Status = billing.StatusPaid }), false},
		{"no page", with(func(r *billing.CheckoutResult) { r.RedirectURL = " " }), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, billing.StartsDirect(tc.res))
		})
	}
}

type recordingStarter struct {
	refs []string
	err  error
}

func (s *recordingStarter) StartSession(_ context.Context, ref string) (billing.StartSessionResult, error) {
	s.refs = append(s.refs, ref)
	if s.err != nil {
		return billing.StartSessionResult{}, s.err
	}
	return billing.StartSessionResult{Outcome: billing.StartOutcomeCard}, nil
}

func TestStartDirectCheckout(t *testing.T) {
	t.Parallel()
	base := billing.CheckoutResult{
		Status: billing.StatusRedirect, Route: billing.RouteCheckout,
		Kind: billing.KindInvoice, SinglePayable: true,
		BillingSessionRef: "sess_inv", RedirectURL: "https://pay.test/c/sess_inv",
	}

	t.Run("starts with the billing session ref", func(t *testing.T) {
		t.Parallel()
		starter := &recordingStarter{}
		started, ok := billing.StartDirectCheckout(context.Background(), starter, "", base)
		require.True(t, ok)
		require.Equal(t, billing.StartOutcomeCard, started.Outcome)
		require.Equal(t, []string{"sess_inv"}, starter.refs)
	})

	t.Run("falls back to the prefixed page URL", func(t *testing.T) {
		t.Parallel()
		starter := &recordingStarter{}
		res := base
		res.BillingSessionRef = ""
		res.RedirectURL = "https://stawicv.com/pay/c/sess_url"
		_, ok := billing.StartDirectCheckout(context.Background(), starter, "https://stawicv.com/pay", res)
		require.True(t, ok)
		require.Equal(t, []string{"sess_url"}, starter.refs)
	})

	t.Run("refuses a page off the configured prefix", func(t *testing.T) {
		t.Parallel()
		starter := &recordingStarter{}
		res := base
		res.BillingSessionRef = ""
		res.RedirectURL = "https://stawicv.com/other/c/sess_url"
		_, ok := billing.StartDirectCheckout(context.Background(), starter, "https://stawicv.com/pay", res)
		require.False(t, ok)
		require.Empty(t, starter.refs)
	})

	t.Run("does nothing when not single payable", func(t *testing.T) {
		t.Parallel()
		starter := &recordingStarter{}
		res := base
		res.SinglePayable = false
		_, ok := billing.StartDirectCheckout(context.Background(), starter, "", res)
		require.False(t, ok)
		require.Empty(t, starter.refs)
	})

	t.Run("failure is best effort", func(t *testing.T) {
		t.Parallel()
		starter := &recordingStarter{err: errors.New("checkout down")}
		_, ok := billing.StartDirectCheckout(context.Background(), starter, "", base)
		require.False(t, ok)
		require.Equal(t, []string{"sess_inv"}, starter.refs)
	})
}
