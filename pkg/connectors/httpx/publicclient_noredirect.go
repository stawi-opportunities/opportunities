package httpx

import (
	"net/http"
	"time"
)

// NewPublicNoRedirectClient is NewPublicClient that never follows a
// redirect: a 3xx comes back as the response. Callers that must inspect
// every hop (destination resolution: per-hop robots.txt, rate limits, loop
// and shortener-chain detection) follow the Location themselves, so each hop
// is a separate request bounded by timeout and dialled through the same
// public-address guard.
func NewPublicNoRedirectClient(timeout time.Duration) *http.Client {
	c := NewPublicClient(timeout)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}
