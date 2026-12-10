package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

type fakeExpiryStore struct {
	calls  atomic.Int32
	policy jobqueue.ExpiryPolicy
	res    []jobqueue.SourceExpiry
	err    error
}

func (f *fakeExpiryStore) ExpireStale(_ context.Context, p jobqueue.ExpiryPolicy, _ time.Time) ([]jobqueue.SourceExpiry, error) {
	f.calls.Add(1)
	f.policy = p
	return f.res, f.err
}

func TestCatalogExpiry_RunSweepsEveryIntervalUntilCancelled(t *testing.T) {
	store := &fakeExpiryStore{res: []jobqueue.SourceExpiry{{SourceID: "s1", Expired: 2}, {SourceID: "s2", Parked: true, WouldExpire: 9}}}
	c := NewCatalogExpiry(store, jobqueue.ExpiryPolicy{Mode: jobqueue.ReconcileEnforce}, 10*time.Millisecond)
	c.firstDelay = func(time.Duration) time.Duration { return 0 }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx) }()
	require.Eventually(t, func() bool { return store.calls.Load() >= 3 }, 5*time.Second, 5*time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err, "Run returns nil on cancel so the worker keeps running")
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop on cancel")
	}
	require.Equal(t, jobqueue.ReconcileEnforce, store.policy.Mode)
}

// A failing sweep is logged; the loop keeps going.
func TestCatalogExpiry_ErrorsDoNotStopTheLoop(t *testing.T) {
	store := &fakeExpiryStore{err: errors.New("db down")}
	c := NewCatalogExpiry(store, jobqueue.ExpiryPolicy{}, 5*time.Millisecond)
	c.firstDelay = func(time.Duration) time.Duration { return 0 }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.Run(ctx) }()
	require.Eventually(t, func() bool { return store.calls.Load() >= 2 }, 5*time.Second, 5*time.Millisecond)
}

// The next sweep is due one interval after the previous one ended, not
// started: a sweep slower than the interval is not followed at once by another.
func TestCatalogExpiry_RearmsAfterTheSweep(t *testing.T) {
	const interval, sweepTime = 80 * time.Millisecond, 200 * time.Millisecond
	store := &slowExpiryStore{sweepTime: sweepTime}
	c := NewCatalogExpiry(store, jobqueue.ExpiryPolicy{}, interval)
	c.firstDelay = func(time.Duration) time.Duration { return 0 }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.Run(ctx) }()
	require.Eventually(t, func() bool { store.mu.Lock(); defer store.mu.Unlock(); return len(store.starts) >= 2 }, 5*time.Second, 5*time.Millisecond)
	store.mu.Lock()
	defer store.mu.Unlock()
	require.GreaterOrEqual(t, store.starts[1].Sub(store.ends[0]), interval-10*time.Millisecond,
		"the second sweep waited a full interval after the first finished")
}

type slowExpiryStore struct {
	mu           sync.Mutex
	sweepTime    time.Duration
	starts, ends []time.Time
}

func (s *slowExpiryStore) ExpireStale(context.Context, jobqueue.ExpiryPolicy, time.Time) ([]jobqueue.SourceExpiry, error) {
	s.mu.Lock()
	s.starts = append(s.starts, time.Now())
	s.mu.Unlock()
	time.Sleep(s.sweepTime)
	s.mu.Lock()
	s.ends = append(s.ends, time.Now())
	s.mu.Unlock()
	return nil, nil
}

func TestCatalogExpiry_Defaults(t *testing.T) {
	c := NewCatalogExpiry(&fakeExpiryStore{}, jobqueue.ExpiryPolicy{}, 0)
	require.Equal(t, time.Hour, c.interval)
	for i := 0; i < 100; i++ {
		d := c.firstDelay(time.Hour)
		require.GreaterOrEqual(t, d, time.Duration(0))
		require.Less(t, d, expiryFirstDelayMax)
	}
	require.Less(t, c.firstDelay(10*time.Second), 10*time.Second, "the first sweep never waits longer than the interval")
}

func TestBackgroundLoops_IncludeExpiryWhenEnabled(t *testing.T) {
	c := NewCatalogExpiry(&fakeExpiryStore{}, jobqueue.ExpiryPolicy{}, time.Hour)
	names := []string{}
	for _, l := range BackgroundLoops(nil, nil, c, nil) {
		names = append(names, l.Name)
	}
	require.Equal(t, []string{"ingest-drain", "catalog-commands", "catalog-expiry"}, names)
}

type fakeRetentionStore struct {
	calls   atomic.Int32
	maxRows int
	res     jobqueue.RetentionResult
	err     error
}

func (f *fakeRetentionStore) ApplyRetention(_ context.Context, _ time.Time, maxRows int) (jobqueue.RetentionResult, error) {
	f.calls.Add(1)
	f.maxRows = maxRows
	return f.res, f.err
}

// The age retention pass runs on every sweep, whatever the lineage expiry
// mode: it is its own rule (LISTING_RETENTION_*).
func TestCatalogExpiry_SweepAppliesAgeRetention(t *testing.T) {
	cases := []struct {
		name string
		mode jobqueue.ReconcileMode
		err  error
	}{
		{name: "lineage expiry enforcing", mode: jobqueue.ReconcileEnforce},
		{name: "lineage expiry off", mode: jobqueue.ReconcileOff},
		{name: "retention pass failing is logged", mode: jobqueue.ReconcileEnforce, err: errors.New("db down")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			expiry := &fakeExpiryStore{}
			retention := &fakeRetentionStore{res: jobqueue.RetentionResult{Expired: 3}, err: tc.err}
			c := NewCatalogExpiry(expiry, jobqueue.ExpiryPolicy{Mode: tc.mode}, time.Hour).WithRetention(retention, 250)
			c.Sweep(context.Background())
			require.EqualValues(t, 1, retention.calls.Load())
			require.Equal(t, 250, retention.maxRows)
			if tc.mode == jobqueue.ReconcileOff {
				require.Zero(t, expiry.calls.Load())
			} else {
				require.EqualValues(t, 1, expiry.calls.Load())
			}
		})
	}
}
