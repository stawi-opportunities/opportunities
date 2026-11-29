// Package outbound builds Frame HTTP clients for peers that do not take the
// service's OAuth bearer: third-party sites and APIs that authenticate with
// their own scheme (an API key header, a token in the query), and internal
// endpoints guarded by a shared header token.
//
// A bare &http.Client{} or http.DefaultClient skips Frame's OTEL tracing,
// span URL redaction and connection-pool tuning, and http.DefaultClient has
// no timeout at all. Every client built here carries a timeout fixed at
// construction, no service bearer, and no transport-level retry: the callers
// either retry with their own policy (pkg/connectors/httpx, pkg/extraction)
// or send requests that are not safe to replay (checkout session creation).
package outbound

import (
	"context"
	"net/http"
	"time"

	"github.com/pitabwire/frame/v3/client"
)

// NoRetry is a Frame retry policy that sends each request once. Use it when
// the caller already retries (stacking Frame's three attempts under the
// caller's loop multiplies every wait) or when a replay could act twice.
func NoRetry() *client.RetryPolicy {
	return &client.RetryPolicy{
		MaxAttempts: 1,
		// Frame sleeps Backoff(attempt) after a failed attempt even when no
		// attempt follows, so the policy must not wait at all.
		Backoff: func(int) time.Duration { return 0 },
	}
}

// Options are the HTTPOptions every outbound client starts from: the request
// timeout, no service OAuth bearer, and no transport-level retry. Pass them
// to svc.HTTPClientManager().Client(ctx, outbound.Options(t)...) in a
// service main; extra options (a transport, a redirect policy) go after.
func Options(timeout time.Duration, extra ...client.HTTPOption) []client.HTTPOption {
	return append([]client.HTTPOption{
		client.WithHTTPTimeout(timeout),
		client.WithHTTPNoAuth(),
		client.WithHTTPRetryPolicy(NoRetry()),
	}, extra...)
}

// NewClient builds a Frame HTTP client with Options(timeout, extra...). It is
// for library defaults and constructors that have no Frame service in reach;
// service mains should prefer svc.HTTPClientManager().Client.
func NewClient(timeout time.Duration, extra ...client.HTTPOption) *http.Client {
	// Background is right here: this constructs a long-lived client, it does
	// not run a request.
	return client.NewHTTPClient(context.Background(), Options(timeout, extra...)...)
}

// traceHeaders are the W3C trace-context and baggage headers otelhttp
// injects into every outbound request.
var traceHeaders = []string{"traceparent", "tracestate", "baggage"}

// WithoutTracePropagation wraps next so requests leave without trace-context
// headers. Frame wraps every client transport in otelhttp, which both records
// a span (wanted) and injects traceparent/tracestate/baggage (not wanted on
// requests to third-party sites: it hands them our trace ids, and the extra
// headers make a browser-shaped crawl request look less like a browser).
// The span is still recorded; only the propagation headers are removed.
func WithoutTracePropagation(next http.RoundTripper) http.RoundTripper {
	if next == nil {
		next = http.DefaultTransport
	}
	return stripTraceHeaders{next: next}
}

type stripTraceHeaders struct{ next http.RoundTripper }

func (s stripTraceHeaders) RoundTrip(req *http.Request) (*http.Response, error) {
	for _, h := range traceHeaders {
		if req.Header.Get(h) != "" {
			// A RoundTripper must not modify the caller's request.
			req = req.Clone(req.Context())
			for _, h := range traceHeaders {
				req.Header.Del(h)
			}
			break
		}
	}
	return s.next.RoundTrip(req)
}

// CloseIdleConnections forwards to the wrapped transport so http.Client's
// CloseIdleConnections still reaches the connection pool.
func (s stripTraceHeaders) CloseIdleConnections() {
	if c, ok := s.next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
