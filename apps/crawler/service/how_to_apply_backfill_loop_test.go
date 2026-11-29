package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/howtoapply"
)

// scriptedTicks returns the given results in order, then empty ticks, and
// records when each tick ran.
type scriptedTicks struct {
	mu      sync.Mutex
	results []howtoapply.Result
	at      []time.Time
}

func (s *scriptedTicks) run(context.Context) (howtoapply.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.at = append(s.at, time.Now())
	if len(s.results) == 0 {
		return howtoapply.Result{}, nil
	}
	r := s.results[0]
	s.results = s.results[1:]
	if r.Failed < 0 {
		return howtoapply.Result{}, errors.New("db down")
	}
	return r, nil
}

func (s *scriptedTicks) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.at)
}

// The loop drains the backlog back to back while ticks come back full, then
// waits the interval between ticks; it stops with ctx.
func TestHowToApplyBackfillLoop_DrainsThenWaits(t *testing.T) {
	const limit = 10
	full := howtoapply.Result{Scanned: limit, Peeled: limit}
	ticks := &scriptedTicks{results: []howtoapply.Result{full, full, full, {Scanned: 3, Peeled: 3}}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runHowToApplyBackfillLoop(ctx, ticks.run, limit, time.Hour, 0) }()

	require.Eventually(t, func() bool { return ticks.count() == 4 }, 2*time.Second, 5*time.Millisecond,
		"three full ticks and the partial one run back to back")
	time.Sleep(100 * time.Millisecond)
	require.Equal(t, 4, ticks.count(), "after a partial tick the loop waits the interval")
	cancel()
	require.NoError(t, <-done)
}

func TestHowToApplyBackfillLoop_KeepsGoingAfterAnError(t *testing.T) {
	ticks := &scriptedTicks{results: []howtoapply.Result{{Failed: -1}, {Scanned: 1}}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = runHowToApplyBackfillLoop(ctx, ticks.run, 10, 20*time.Millisecond, 0) }()
	require.Eventually(t, func() bool { return ticks.count() >= 3 }, 2*time.Second, 5*time.Millisecond)
}
