package main

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCachedAggregate(t *testing.T) {
	ctx := context.Background()

	t.Run("hit within ttl, reload after", func(t *testing.T) {
		c := newAggregateCache(50 * time.Millisecond)
		t.Cleanup(func() { _ = c.Close() })
		var loads atomic.Int32
		load := func(context.Context) (int, error) { return int(loads.Add(1)), nil }

		v, err := cachedAggregate(ctx, c, c.counts, "k", load)
		require.NoError(t, err)
		require.Equal(t, 1, v)
		v, err = cachedAggregate(ctx, c, c.counts, "k", load)
		require.NoError(t, err)
		require.Equal(t, 1, v, "served from cache")

		require.Eventually(t, func() bool {
			v, err := cachedAggregate(ctx, c, c.counts, "k", load)
			return err == nil && v == 2
		}, time.Second, 10*time.Millisecond, "reloaded after ttl")
	})

	t.Run("errors are not cached", func(t *testing.T) {
		c := newAggregateCache(time.Minute)
		t.Cleanup(func() { _ = c.Close() })
		boom := errors.New("boom")
		_, err := cachedAggregate(ctx, c, c.counts, "k", func(context.Context) (int, error) { return 0, boom })
		require.ErrorIs(t, err, boom)
		v, err := cachedAggregate(ctx, c, c.counts, "k", func(context.Context) (int, error) { return 7, nil })
		require.NoError(t, err)
		require.Equal(t, 7, v)
	})

	t.Run("concurrent misses share one load", func(t *testing.T) {
		c := newAggregateCache(time.Minute)
		t.Cleanup(func() { _ = c.Close() })
		var loads atomic.Int32
		release := make(chan struct{})
		load := func(context.Context) (map[string]map[string]int, error) {
			loads.Add(1)
			<-release
			return map[string]map[string]int{"kind": {"job": 3}}, nil
		}
		var wg sync.WaitGroup
		results := make([]map[string]map[string]int, 8)
		for i := range results {
			wg.Add(1)
			go func() {
				defer wg.Done()
				v, err := cachedAggregate(ctx, c, c.facets, "job", load)
				require.NoError(t, err)
				results[i] = v
			}()
		}
		time.Sleep(50 * time.Millisecond)
		close(release)
		wg.Wait()
		require.Equal(t, int32(1), loads.Load())
		for _, r := range results {
			require.Equal(t, 3, r["kind"]["job"])
		}
	})

	t.Run("a live request reloads when the shared load was cancelled", func(t *testing.T) {
		c := newAggregateCache(time.Minute)
		t.Cleanup(func() { _ = c.Close() })
		var loads atomic.Int32
		v, err := cachedAggregate(ctx, c, c.counts, "k", func(context.Context) (int, error) {
			if loads.Add(1) == 1 {
				return 0, context.Canceled // the leader's request went away
			}
			return 5, nil
		})
		require.NoError(t, err)
		require.Equal(t, 5, v, "reloaded under this live context")
	})

	t.Run("a cancelled request gets its error", func(t *testing.T) {
		c := newAggregateCache(time.Minute)
		t.Cleanup(func() { _ = c.Close() })
		cctx, cancel := context.WithCancel(ctx)
		cancel()
		_, err := cachedAggregate(cctx, c, c.counts, "k", func(ctx context.Context) (int, error) { return 0, ctx.Err() })
		require.ErrorIs(t, err, context.Canceled)
	})
}

func TestDBReadinessCachesAndReportsErrors(t *testing.T) {
	var calls atomic.Int32
	down := errors.New("connection refused")
	c := newDBReadiness(func(context.Context) (*sql.DB, error) {
		calls.Add(1)
		return nil, down
	})
	c.ttl = 40 * time.Millisecond
	require.Equal(t, "database", c.Name())
	require.ErrorIs(t, c.CheckHealth(), down)
	require.ErrorIs(t, c.CheckHealth(), down)
	require.Equal(t, int32(1), calls.Load(), "second probe within ttl reuses the result")
	require.Eventually(t, func() bool {
		_ = c.CheckHealth()
		return calls.Load() == 2
	}, time.Second, 10*time.Millisecond)
}
