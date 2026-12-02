package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

type policyRecorder struct {
	mu       sync.Mutex
	policies []jobqueue.ExpiryPolicy
}

func (p *policyRecorder) ExpireStale(_ context.Context, pol jobqueue.ExpiryPolicy, _ time.Time) ([]jobqueue.SourceExpiry, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.policies = append(p.policies, pol)
	return nil, nil
}

func (p *policyRecorder) last() (jobqueue.ExpiryPolicy, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.policies) == 0 {
		return jobqueue.ExpiryPolicy{}, 0
	}
	return p.policies[len(p.policies)-1], len(p.policies)
}

// A runtime change to the expiry policy (admin settings) applies at the next
// sweep, and mode off pauses the sweep without stopping the loop.
func TestCatalogExpiry_RuntimePolicyHotReload(t *testing.T) {
	store := &policyRecorder{}
	var mode atomic.Value
	mode.Store(jobqueue.ReconcileOff)
	var maxRows atomic.Int32
	maxRows.Store(500)
	c := NewCatalogExpiry(store, jobqueue.ExpiryPolicy{}, time.Hour).WithRuntime(
		func() jobqueue.ExpiryPolicy {
			return jobqueue.ExpiryPolicy{Mode: mode.Load().(jobqueue.ReconcileMode), MaxRows: int(maxRows.Load())}
		},
		func() time.Duration { return 5 * time.Millisecond },
	)
	c.firstDelay = func(time.Duration) time.Duration { return 0 }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = c.Run(ctx) }()

	time.Sleep(50 * time.Millisecond)
	_, n := store.last()
	require.Zero(t, n, "mode off skips the sweep")

	mode.Store(jobqueue.ReconcileDryRun)
	require.Eventually(t, func() bool { p, n := store.last(); return n > 0 && p.Mode == jobqueue.ReconcileDryRun }, 2*time.Second, 5*time.Millisecond)
	maxRows.Store(42)
	require.Eventually(t, func() bool { p, _ := store.last(); return p.MaxRows == 42 }, 2*time.Second, 5*time.Millisecond)
}
