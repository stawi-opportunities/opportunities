package main

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

// cachePolicy is how long an anonymous public response may be reused:
// MaxAge by the browser, SharedMaxAge by shared caches (Cloudflare), and
// StaleWhileRevalidate past that while a shared cache refreshes it.
type cachePolicy struct {
	MaxAge               time.Duration
	SharedMaxAge         time.Duration
	StaleWhileRevalidate time.Duration
}

// Cache policies of the public read endpoints. Listings change on crawl
// cadence (minutes to hours), so a minute in a shared cache is invisible to
// visitors and turns a launch spike into one origin request per URL per
// minute per edge.
var (
	listingCache = cachePolicy{MaxAge: 30 * time.Second, SharedMaxAge: 60 * time.Second, StaleWhileRevalidate: 120 * time.Second}
	detailCache  = cachePolicy{MaxAge: 60 * time.Second, SharedMaxAge: 300 * time.Second, StaleWhileRevalidate: 600 * time.Second}
	statsCache   = cachePolicy{MaxAge: 300 * time.Second, SharedMaxAge: 300 * time.Second, StaleWhileRevalidate: 600 * time.Second}
)

// Cache-Control values the policy sets besides the public one.
const (
	cacheControlPrivate = "private, no-store"
	cacheControlNoStore = "no-store"
	// negativeCache is the shared lifetime of a 4xx answer.
	negativeCache = "public, max-age=30, s-maxage=30"
)

// markUncacheable lets a handler behind publicCache say its 200 is a
// degraded answer (a fallback after a failed query): it is sent no-store.
func markUncacheable(w http.ResponseWriter) {
	if cw, ok := w.(*cacheHeaderWriter); ok {
		cw.degraded = true
		return
	}
	w.Header().Set("Cache-Control", cacheControlNoStore)
}

// header returns the public Cache-Control value. shared false leaves out
// s-maxage, so only the visitor's own browser keeps the response.
func (p cachePolicy) header(shared bool) string {
	parts := []string{"public", "max-age=" + seconds(p.MaxAge)}
	if shared {
		parts = append(parts, "s-maxage="+seconds(p.SharedMaxAge))
		if p.StaleWhileRevalidate > 0 {
			parts = append(parts, "stale-while-revalidate="+seconds(p.StaleWhileRevalidate))
		}
	}
	return strings.Join(parts, ", ")
}

func seconds(d time.Duration) string { return strconv.Itoa(int(d / time.Second)) }

// personalised reports whether the request carries credentials. Public
// endpoints answer it like any other, but a shared cache must never keep a
// response to a credentialed request: the next visitor would get it. Only
// Authorization counts: no public read route authenticates by cookie or sets
// one, and browsers send analytics cookies on every request, so keying on
// Cookie would send every real visitor past the edge cache. The cache
// wrapper strips Set-Cookie so a shared cache can never store a session.
func personalised(req *http.Request) bool {
	return req.Header.Get("Authorization") != ""
}

// publicCache sets Cache-Control on a public read endpoint whose response
// depends on nothing but its URL:
//
//   - a credentialed request gets "private, no-store";
//   - a 5xx or 429 gets "no-store", so a failure is never cached;
//   - any other 4xx (400/404/410) gets negativeCache: shared for a few
//     seconds, so a probe flood is absorbed but a listing that appears (or a
//     fixed deploy) is not hidden for the full policy;
//   - a response a handler marked degraded (markUncacheable) gets "no-store";
//   - any other answer gets the policy, s-maxage included.
func publicCache(p cachePolicy, next http.HandlerFunc) http.HandlerFunc {
	return cacheWith(p, nil, next)
}

// countryKeyedCache is publicCache for the feed, which reads CF-IPCountry
// when the URL names no country. Cloudflare ignores Vary and, without
// s-maxage, uses max-age as the edge TTL, so any response that depends on
// CF-IPCountry must be "private": a public max-age alone would serve one
// country's feed to everyone. With ?country= the response is keyed by the
// URL alone and may be shared.
func countryKeyedCache(p cachePolicy, next http.HandlerFunc) http.HandlerFunc {
	return cacheWith(p, []string{"CF-IPCountry"}, next)
}

func cacheWith(p cachePolicy, varyHeaders []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		cw := &cacheHeaderWriter{ResponseWriter: w}
		if personalised(req) {
			cw.value = cacheControlPrivate
		} else {
			cw.value = p.header(true)
			cw.negative = negativeCache
			for _, h := range varyHeaders {
				if strings.TrimSpace(req.Header.Get(h)) != "" && !urlNamesCountry(req) {
					cw.value = "private, max-age=" + seconds(p.MaxAge)
					cw.negative = cw.value
				}
			}
		}
		// The edge CORS policy echoes the request Origin.
		cw.Header().Add("Vary", "Origin")
		for _, h := range varyHeaders {
			cw.Header().Add("Vary", h)
		}
		next(cw, req)
	}
}

func urlNamesCountry(req *http.Request) bool {
	return strings.TrimSpace(req.URL.Query().Get("country")) != ""
}

// cacheHeaderWriter writes the chosen Cache-Control just before the status
// line, when the status is known. A handler's own Cache-Control is replaced.
type cacheHeaderWriter struct {
	http.ResponseWriter
	value       string
	negative    string
	degraded    bool
	wroteHeader bool
}

func (w *cacheHeaderWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		v := w.value
		switch {
		case status >= http.StatusInternalServerError || status == http.StatusTooManyRequests:
			v = cacheControlNoStore
		case status >= http.StatusBadRequest && w.negative != "":
			v = w.negative
		case w.degraded && v != cacheControlPrivate:
			v = cacheControlNoStore
		}
		w.Header().Set("Cache-Control", v)
		w.Header().Del("Set-Cookie")
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *cacheHeaderWriter) Write(b []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *cacheHeaderWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
