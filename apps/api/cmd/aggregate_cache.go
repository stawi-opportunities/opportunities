package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/pitabwire/frame/v3/cache"
	"github.com/pitabwire/util"
	"golang.org/x/sync/singleflight"
)

// aggregateCache holds the expensive, slowly-changing parts of a listing
// response for a short time: the match count of a query, the facet
// term-aggregations of a kind, the home page's pools of recent jobs (fresh.go)
// and the first page of the varied worldwide feed. Every other page of hits is
// read fresh; what is held may be up to ttl old, which no visitor can tell
// apart from a listing published a minute later.
//
// Concurrent misses on one key share a single database round trip
// (singleflight), so a burst of identical searches after expiry costs one
// count, not one per request.
type aggregateCache struct {
	ttl    time.Duration
	raw    cache.RawCache
	counts cache.Cache[string, int]
	facets cache.Cache[string, map[string]map[string]int]
	fresh  cache.Cache[string, []searchResult]
	varied cache.Cache[string, variedPage]
	flight singleflight.Group

	// maxEntries bounds the number of distinct keys held for ttl. Count keys
	// come from user query text, so without a bound a stream of distinct
	// searches grows the cache for the whole ttl. A key that would exceed it
	// is loaded and returned but not stored.
	maxEntries int
	mu         sync.Mutex
	expiries   map[string]time.Time
}

// defaultAggregateMaxEntries and maxAggregateKeyLen bound the cache: a
// count entry is small, so 10k keys is a few MB, and a key longer than
// maxAggregateKeyLen is a query nobody repeats.
const (
	defaultAggregateMaxEntries = 10000
	maxAggregateKeyLen         = 512
)

func newAggregateCache(ttl time.Duration) *aggregateCache {
	raw := cache.NewInMemoryCache()
	return &aggregateCache{
		ttl:        ttl,
		maxEntries: defaultAggregateMaxEntries,
		expiries:   make(map[string]time.Time),
		raw:        raw,
		counts:     cache.NewGenericCache[string, int](raw, func(k string) string { return "count:" + k }),
		facets:     cache.NewGenericCache[string, map[string]map[string]int](raw, func(k string) string { return "facets:" + k }),
		fresh:      cache.NewGenericCache[string, []searchResult](raw, func(k string) string { return "fresh:" + k }),
		varied:     cache.NewGenericCache[string, variedPage](raw, func(k string) string { return "varied:" + k }),
	}
}

// admit reserves a slot for key, pruning expired reservations first. It
// reports false when the cache is full of live keys or the key is oversized.
func (c *aggregateCache) admit(key string) bool {
	if len(key) > maxAggregateKeyLen {
		return false
	}
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if exp, ok := c.expiries[key]; ok && now.Before(exp) {
		return true
	}
	if len(c.expiries) >= c.maxEntries {
		for k, exp := range c.expiries {
			if !now.Before(exp) {
				delete(c.expiries, k)
			}
		}
		if len(c.expiries) >= c.maxEntries {
			return false
		}
	}
	c.expiries[key] = now.Add(c.ttl)
	return true
}

// Close stops the cache's cleanup goroutine.
func (c *aggregateCache) Close() error {
	if c == nil {
		return nil
	}
	return c.raw.Close()
}

// cachedAggregate returns the cached value of key, or loads, stores and
// returns it. A cache failure is logged and falls through to load: the cache
// only ever saves work, it never fails a request.
func cachedAggregate[V any](
	ctx context.Context,
	c *aggregateCache,
	store cache.Cache[string, V],
	key string,
	load func(context.Context) (V, error),
) (V, error) {
	if v, ok, err := store.Get(ctx, key); err == nil && ok {
		return v, nil
	} else if err != nil {
		util.Log(ctx).WithError(err).Debug("aggregate cache: get failed")
	}
	flightKey := fmt.Sprintf("%T:%s", store, key)
	shared, err, _ := c.flight.Do(flightKey, func() (any, error) {
		v, err := load(ctx)
		if err != nil {
			return v, err
		}
		if !c.admit(flightKey) {
			return v, nil
		}
		if serr := store.Set(ctx, key, v, c.ttl); serr != nil {
			util.Log(ctx).WithError(serr).Debug("aggregate cache: set failed")
		}
		return v, nil
	})
	if err != nil && ctx.Err() == nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		// The shared load ran under another request's context, which ended;
		// this request is still live, so it loads for itself.
		return load(ctx)
	}
	if err != nil {
		var zero V
		return zero, err
	}
	return shared.(V), nil
}

// countCacheKey normalises a count query: the backend, the query text with
// case and spacing folded (both backends match case-insensitively), and the
// filter clauses in a stable order. Two requests that would run the same
// count share one key.
func countCacheKey(backend, q string, filter []map[string]any) string {
	clauses := make([]string, 0, len(filter))
	for _, clause := range filter {
		raw, err := json.Marshal(clause) // map keys marshal sorted
		if err != nil {
			raw = []byte(fmt.Sprintf("%v", clause))
		}
		clauses = append(clauses, string(raw))
	}
	sort.Strings(clauses)
	q = strings.Join(strings.Fields(strings.ToLower(q)), " ")
	return backend + "\x1f" + q + "\x1f" + strings.Join(clauses, "\x1e")
}
