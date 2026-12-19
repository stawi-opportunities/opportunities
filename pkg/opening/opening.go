// Package opening lets jobs from every country into the catalogue a share at
// a time. The sources that used to keep African jobs only (global employer
// boards, multi-tenant ATS recipes) now also keep a share of their other
// jobs, set by the crawl setting crawl.worldwide_share: 0 keeps what was
// crawled before, 100 keeps every job whatever its country.
//
// A job is in or out by a hash of its own id, so every pass over a board
// makes the same choice (a listing never flaps in and out of the catalogue),
// and raising the share only ever adds jobs. The choice is made before a
// job's page is fetched wherever the list allows it, so the share bounds
// requests as well as rows and AI calls.
package opening

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
)

type shareKey struct{}

// WithShare carries the share of other countries' jobs to keep, in percent.
func WithShare(ctx context.Context, percent int) context.Context {
	return context.WithValue(ctx, shareKey{}, min(max(percent, 0), 100))
}

// Share is the percentage ctx carries; 0 when none was set.
func Share(ctx context.Context) int {
	p, _ := ctx.Value(shareKey{}).(int)
	return p
}

// Opened reports whether the job identified by key falls in ctx's share. key
// must be stable across passes (the board's own id or the job's URL).
func Opened(ctx context.Context, key string) bool {
	switch p := Share(ctx); {
	case p >= 100:
		return true
	case p <= 0 || key == "":
		return false
	default:
		sum := sha256.Sum256([]byte(key))
		return binary.BigEndian.Uint64(sum[:8])%100 < uint64(p)
	}
}
