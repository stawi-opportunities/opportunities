package main

import (
	"context"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/ratelimiter"
	"github.com/pitabwire/util"
)

// unknownClient is the key for a request whose address cannot be parsed
// from any trusted source. All such requests share one limiter bucket.
const unknownClient = "unknown"

// clientIP is the caller's address as the edge saw it: Cloudflare's
// CF-Connecting-IP when the request came through the edge and the header
// parses as an IP address, else the peer address without its port.
//
// Public traffic reaches the api only through the Cloudflare tunnel and the
// cluster gateway (Envoy). Both sit inside the cluster, so the peer is a
// private or loopback address, and the tunnel overwrites CF-Connecting-IP.
// The header is believed only from such a peer. A request from a public
// peer (the origin reached directly, if it ever were exposed) is keyed by
// that peer, so it cannot pick its own key. X-Forwarded-For is never used:
// its first hop is whatever the client sent. The result is always a
// canonical IP string (or unknownClient), never a raw header value, so it is
// safe as a limiter key or hash input.
func clientIP(req *http.Request) string {
	peer, peerOK := peerAddr(req.RemoteAddr)
	if !peerOK || fromEdge(peer) {
		if ip, err := netip.ParseAddr(strings.TrimSpace(req.Header.Get("CF-Connecting-IP"))); err == nil {
			return canonicalIP(ip)
		}
	}
	if peerOK {
		return canonicalIP(peer)
	}
	return unknownClient
}

func peerAddr(remote string) (netip.Addr, bool) {
	if ap, err := netip.ParseAddrPort(remote); err == nil {
		return ap.Addr(), true
	}
	if ip, err := netip.ParseAddr(remote); err == nil {
		return ip, true
	}
	return netip.Addr{}, false
}

// fromEdge reports whether peer is inside the cluster or host (the tunnel
// or gateway), the only place the edge's CF-Connecting-IP comes from.
// Documentation ranges count too: they are never routable, and tests use
// them as the peer.
func fromEdge(peer netip.Addr) bool {
	peer = peer.Unmap()
	return peer.IsPrivate() || peer.IsLoopback() || testNets.Contains(peer)
}

var testNets = prefixSet{
	netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("2001:db8::/32"),
}

type prefixSet []netip.Prefix

func (s prefixSet) Contains(a netip.Addr) bool {
	for _, p := range s {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// canonicalIP renders an address without zone and with IPv4-mapped IPv6
// unmapped, so one client has one key.
func canonicalIP(ip netip.Addr) string {
	return ip.WithZone("").Unmap().String()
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
