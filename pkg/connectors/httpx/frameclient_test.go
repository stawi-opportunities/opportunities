package httpx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// tracedContext installs W3C propagation and a recording tracer, as a
// service with telemetry on has them, and returns a context inside a span.
func tracedContext(t *testing.T) context.Context {
	t.Helper()
	prevTP, prevProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSampler(sdktrace.AlwaysSample()))
	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(propagation.TraceContext{}, propagation.Baggage{}))
	ctx, span := tp.Tracer("test").Start(context.Background(), "crawl")
	t.Cleanup(func() {
		span.End()
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
		_ = tp.Shutdown(context.Background())
	})
	return ctx
}

func TestPublicClient_TimeoutIsTheConfiguredOne(t *testing.T) {
	require.Equal(t, 7*time.Second, NewPublicClient(7*time.Second).Timeout)
}

// Every third-party path (NewClient, the unblocker proxy, scrape.do and
// Bright Data defaults) goes through thirdPartyClient: one attempt per Do
// (Client.Get owns the retries) and no trace-context headers to the site.
func TestThirdPartyClient_OneAttemptAndNoTraceHeaders(t *testing.T) {
	ctx := tracedContext(t)
	var hits atomic.Int32
	var sawTrace atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("traceparent") != "" || r.Header.Get("tracestate") != "" || r.Header.Get("baggage") != "" {
			sawTrace.Store(true)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL, nil)
	require.NoError(t, err)
	resp, err := thirdPartyClient(5*time.Second, nil).Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	require.EqualValues(t, 1, hits.Load(), "the transport must not replay; Client.Get owns retries")
	require.False(t, sawTrace.Load(), "trace context leaked to a third-party host")
}

func TestClientGet_RetriesOnlyThroughItsOwnPolicy(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if hits.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	t.Cleanup(srv.Close)

	body, status, err := NewClient(5*time.Second, "test/1.0").Get(context.Background(), srv.URL, nil)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, status)
	require.Equal(t, "ok", string(body))
	require.EqualValues(t, 3, hits.Load(), "two 502s then success: three requests, not 3x3")
}

func TestProxyDoer_GoesThroughTheProxyWithoutTraceHeaders(t *testing.T) {
	ctx := tracedContext(t)
	var gotURI, gotTrace atomic.Value
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotURI.Store(r.RequestURI)
		gotTrace.Store(r.Header.Get("traceparent"))
		_, _ = w.Write([]byte("via proxy"))
	}))
	t.Cleanup(proxy.Close)

	d, insecure, err := NewProxyDoer(proxy.URL, "", 5*time.Second)
	require.NoError(t, err)
	require.True(t, insecure)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://board.example/jobs?page=2", nil)
	require.NoError(t, err)
	resp, err := d.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode)
	require.Equal(t, "http://board.example/jobs?page=2", gotURI.Load(), "request must be proxied with an absolute URI")
	require.Empty(t, gotTrace.Load())
}
