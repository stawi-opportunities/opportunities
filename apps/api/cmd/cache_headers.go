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
)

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
// response to a credentialed request: the next visitor would get it.
func personalised(req *http.Request) bool {
	return req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != ""
}

// publicCache sets Cache-Control on a public read endpoint whose response
// depends on nothing but its URL:
//
//   - a credentialed request gets "private, no-store";
//   - a 5xx or 429 gets "no-store", so a failure is never cached;
//   - any other answer (200, and 400/404/410, which are as stable as the
//     URL) gets the policy, s-maxage included.
func publicCache(p cachePolicy, next http.HandlerFunc) http.HandlerFunc {
	return cacheWith(p, nil, next)
}

// countryKeyedCache is publicCache for the feed, which reads CF-IPCountry
// when the URL names no country. Cloudflare ignores Vary when caching, so
// such a response gets no s-maxage (only the visitor's browser keeps it);
// with ?country= it is keyed by the URL alone and Cloudflare may share it.
func countryKeyedCache(p cachePolicy, next http.HandlerFunc) http.HandlerFunc {
	return cacheWith(p, []string{"CF-IPCountry"}, next)
}

func cacheWith(p cachePolicy, varyHeaders []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, req *http.Request) {
		cw := &cacheHeaderWriter{ResponseWriter: w}
		if personalised(req) {
			cw.value = cacheControlPrivate
		} else {
			shared := true
			for _, h := range varyHeaders {
				if strings.TrimSpace(req.Header.Get(h)) != "" && !urlNamesCountry(req) {
					shared = false
				}
			}
			cw.value = p.header(shared)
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
	wroteHeader bool
}

func (w *cacheHeaderWriter) WriteHeader(status int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		v := w.value
		if status >= http.StatusInternalServerError || status == http.StatusTooManyRequests {
			v = cacheControlNoStore
		}
		w.Header().Set("Cache-Control", v)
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
