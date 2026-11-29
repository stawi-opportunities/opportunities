package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/ratelimiter"
	"github.com/pitabwire/util"
)

// clientIP is the caller's address as the edge saw it: Cloudflare's
// CF-Connecting-IP, else the first X-Forwarded-For hop, else the peer
// address without its port. Public traffic reaches the api only through
// the Cloudflare tunnel, which overwrites CF-Connecting-IP, so the header
// is not caller-controlled in production.
func clientIP(req *http.Request) string {
	if ip := strings.TrimSpace(req.Header.Get("CF-Connecting-IP")); ip != "" {
		return ip
	}
	if xff := req.Header.Get("X-Forwarded-For"); xff != "" {
		first, _, _ := strings.Cut(xff, ",")
		if ip := strings.TrimSpace(first); ip != "" {
			return ip
		}
	}
	if host, _, err := net.SplitHostPort(req.RemoteAddr); err == nil {
		return host
	}
	return req.RemoteAddr
}

// flagRateLimiter bounds how many flags one client IP may submit per
// window. It is process local (an in-memory Frame window limiter whose
// buckets expire with the window, so memory stays bounded by the request
// rate); the gateway's per-IP limit is the fleet-wide guard.
type flagRateLimiter struct {
	limiter *ratelimiter.IPRateLimiter
	max     int
	window  time.Duration
}

// newFlagRateLimiter allows perWindow flags per client IP per window.
// perWindow <= 0 disables the limit.
func newFlagRateLimiter(perWindow int, window time.Duration) (*flagRateLimiter, error) {
	if perWindow <= 0 {
		return nil, nil
	}
	l, err := ratelimiter.NewIPRateLimiter(nil, &ratelimiter.WindowConfig{
		WindowDuration: window,
		MaxPerWindow:   perWindow,
		KeyPrefix:      "ratelimit:flag",
	})
	if err != nil {
		return nil, fmt.Errorf("flag rate limiter: %w", err)
	}
	return &flagRateLimiter{limiter: l, max: perWindow, window: window}, nil
}

// Close releases the limiter's in-memory cache. Safe on nil.
func (f *flagRateLimiter) Close(_ context.Context) {
	if f == nil {
		return
	}
	_ = f.limiter.Close()
}

// middleware answers 429 with Retry-After once a client IP has used its
// window. A nil limiter passes every request through.
func (f *flagRateLimiter) middleware(next http.Handler) http.Handler {
	if f == nil {
		return next
	}
	retryAfter := strconv.Itoa(int(f.window.Round(time.Second) / time.Second))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !f.limiter.Allow(r.Context(), clientIP(r)) {
			util.Log(r.Context()).WithField("path", r.URL.Path).Debug("flags: rate limited")
			w.Header().Set("Retry-After", retryAfter)
			writeError(w, http.StatusTooManyRequests, "rate_limited",
				fmt.Sprintf("at most %d reports per %s; retry later", f.max, f.window))
			return
		}
		next.ServeHTTP(w, r)
	})
}
