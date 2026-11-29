package outbound

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pitabwire/frame/v3/client"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

func TestNewClient_SendsEachRequestOnce(t *testing.T) {
	cases := []struct {
		name   string
		status int
	}{
		{"bad gateway", http.StatusBadGateway},
		{"unavailable", http.StatusServiceUnavailable},
		{"gateway timeout", http.StatusGatewayTimeout},
		{"ok", http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				w.WriteHeader(tc.status)
			}))
			t.Cleanup(srv.Close)

			resp, err := NewClient(5*time.Second).Post(srv.URL, "application/json", nil)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())
			require.Equal(t, tc.status, resp.StatusCode)
			require.EqualValues(t, 1, hits.Load(), "Frame must not replay the request")
		})
	}
}

func TestNewClient_TransportErrorReturnsWithoutWaiting(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := ln.Addr().String()
	require.NoError(t, ln.Close()) // nothing listens: connection refused

	start := time.Now()
	_, err = NewClient(5 * time.Second).Get("http://" + addr)
	require.Error(t, err)
	require.Less(t, time.Since(start), 2*time.Second, "a single failed attempt must not sit in a retry backoff")
}

func TestNewClient_TimeoutIsSetAtConstruction(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() { close(release); srv.Close() })

	_, err := NewClient(100 * time.Millisecond).Get(srv.URL)
	require.Error(t, err)
	var ne net.Error
	require.True(t, errors.As(err, &ne) && ne.Timeout(), "want a client timeout, got %v", err)
}

func TestNewClient_KeepsTheCallersAuthorization(t *testing.T) {
	got := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		got <- r.Header.Get("Authorization")
	}))
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer provider-api-key")
	resp, err := NewClient(5 * time.Second).Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, "Bearer provider-api-key", <-got)
}

// withTracing installs a recording tracer provider and the W3C propagators,
// as a service with telemetry on has them, and returns a context in a span.
func withTracing(t *testing.T) context.Context {
	t.Helper()
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()))
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
		_ = tp.Shutdown(context.Background())
	})
	ctx, span := tp.Tracer("test").Start(context.Background(), "parent")
	t.Cleanup(func() { span.End() })
	return ctx
}

func TestWithoutTracePropagation(t *testing.T) {
	cases := []struct {
		name      string
		strip     bool
		wantTrace bool
	}{
		{"plain frame client propagates trace context", false, true},
		{"stripped client sends no trace context", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := withTracing(t)
			got := make(chan http.Header, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got <- r.Header.Clone()
			}))
			t.Cleanup(srv.Close)

			var c *http.Client
			if tc.strip {
				c = NewClient(5*time.Second, client.WithHTTPTransport(WithoutTracePropagation(http.DefaultTransport)))
			} else {
				c = NewClient(5 * time.Second)
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
			require.NoError(t, err)
			req.Header.Set("X-Keep", "yes")
			resp, err := c.Do(req)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			h := <-got
			require.Equal(t, "yes", h.Get("X-Keep"))
			require.Equal(t, tc.wantTrace, h.Get("traceparent") != "", "traceparent sent: %q", h.Get("traceparent"))
			require.Empty(t, req.Header.Get("traceparent"), "the caller's request is never modified")
		})
	}
}

func TestWithoutTracePropagation_DoesNotModifyTheCallersRequest(t *testing.T) {
	var seen http.Header
	rt := WithoutTracePropagation(roundTripFunc(func(r *http.Request) (*http.Response, error) {
		seen = r.Header
		return &http.Response{StatusCode: http.StatusNoContent, Body: http.NoBody, Request: r}, nil
	}))
	req := httptest.NewRequest(http.MethodGet, "https://example.com/", nil)
	req.Header.Set("traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
	req.Header.Set("Baggage", "k=v")
	req.Header.Set("Accept", "text/html")

	resp, err := rt.RoundTrip(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Empty(t, seen.Get("traceparent"))
	require.Empty(t, seen.Get("baggage"))
	require.Equal(t, "text/html", seen.Get("Accept"))
	require.NotEmpty(t, req.Header.Get("traceparent"), "the caller's headers are untouched")
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
