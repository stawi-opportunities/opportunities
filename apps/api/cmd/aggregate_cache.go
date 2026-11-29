package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3/cache"
	"github.com/pitabwire/util"
	"golang.org/x/sync/singleflight"
)

// aggregateCache holds the expensive, slowly-changing parts of a listing
// response for a short time: the match count of a query and the facet
// term-aggregations of a kind. A page of hits is always read fresh; only
// the totals around it may be up to ttl old, which no visitor can tell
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
	flight singleflight.Group
}

func newAggregateCache(ttl time.Duration) *aggregateCache {
	raw := cache.NewInMemoryCache()
	return &aggregateCache{
		ttl:    ttl,
		raw:    raw,
		counts: cache.NewGenericCache[string, int](raw, func(k string) string { return "count:" + k }),
		facets: cache.NewGenericCache[string, map[string]map[string]int](raw, func(k string) string { return "facets:" + k }),
	}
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
	shared, err, _ := c.flight.Do(fmt.Sprintf("%T:%s", store, key), func() (any, error) {
		v, err := load(ctx)
		if err != nil {
			return v, err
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
