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
	go func() { done <- runHowToApplyBackfillLoop(ctx, ticks.run, limit, time.Hour, 0, time.Hour) }()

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
	go func() { _ = runHowToApplyBackfillLoop(ctx, ticks.run, 10, 20*time.Millisecond, 0, time.Second) }()
	require.Eventually(t, func() bool { return ticks.count() >= 3 }, 2*time.Second, 5*time.Millisecond)
}

// Review repro: a tick that scanned its full limit but only skipped rows
// did no model work, so it must not trigger an immediate re-run (that
// hot-spun the loop, rewriting rows back to back).
func TestHowToApplyBackfillLoop_SkippedTicksDoNotSpin(t *testing.T) {
	const limit = 10
	ticks := &scriptedTicks{results: []howtoapply.Result{
		{Scanned: limit, Skipped: limit}, {Scanned: limit, Skipped: limit}, {Scanned: limit, Skipped: limit},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = runHowToApplyBackfillLoop(ctx, ticks.run, limit, time.Hour, 0, time.Hour) }()
	require.Eventually(t, func() bool { return ticks.count() == 1 }, time.Second, 5*time.Millisecond)
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, 1, ticks.count(), "a tick of skips waits the interval")
}

// Failed peels are model work too: a full tick of failures re-runs (the
// failed rows are cooled down, so the next tick reaches other rows).
func TestHowToApplyBackfillLoop_FullOfPeelsOrFailuresReRuns(t *testing.T) {
	const limit = 4
	ticks := &scriptedTicks{results: []howtoapply.Result{
		{Scanned: limit, Peeled: 2, Failed: 2}, {Scanned: limit, Peeled: 1, Skipped: 3},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = runHowToApplyBackfillLoop(ctx, ticks.run, limit, time.Hour, 0, time.Hour) }()
	require.Eventually(t, func() bool { return ticks.count() == 2 }, time.Second, 5*time.Millisecond)
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, 2, ticks.count())
}

// outageTicks: every tick finds the model endpoint unavailable.
func outageTicks(n int) []howtoapply.Result {
	out := make([]howtoapply.Result, n)
	for i := range out {
		out[i] = howtoapply.Result{Scanned: 2, Unavailable: 2, Outage: true}
	}
	return out
}

// Review M7: during an outage the loop backs off exponentially up to a cap
// instead of re-running, and returns to its interval once a tick works.
func TestHowToApplyBackfillLoop_BacksOffDuringAnOutage(t *testing.T) {
	const interval, maxBackoff = 10 * time.Millisecond, 80 * time.Millisecond
	ticks := &scriptedTicks{results: outageTicks(7)}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = runHowToApplyBackfillLoop(ctx, ticks.run, 10, interval, 0, maxBackoff) }()

	require.Eventually(t, func() bool { return ticks.count() >= 7 }, 5*time.Second, 2*time.Millisecond)
	ticks.mu.Lock()
	at := append([]time.Time(nil), ticks.at...)
	ticks.mu.Unlock()
	gaps := make([]time.Duration, 0, len(at)-1)
	for i := 1; i < len(at); i++ {
		gaps = append(gaps, at[i].Sub(at[i-1]))
	}
	// Expected waits: 20, 40, 80, 80, 80, 80 ms.
	require.GreaterOrEqual(t, gaps[0], 2*interval, "first outage tick already waits longer than the interval: %v", gaps)
	require.GreaterOrEqual(t, gaps[2], 2*gaps[0]-5*time.Millisecond, "waits grow: %v", gaps)
	for _, g := range gaps[3:] {
		require.GreaterOrEqual(t, g, maxBackoff-5*time.Millisecond, "waits stay at the cap: %v", gaps)
		require.Less(t, g, 4*maxBackoff, "waits are capped: %v", gaps)
	}
}

func TestBackfillBackoff(t *testing.T) {
	const interval, maxBackoff = time.Minute, 30 * time.Minute
	for streak, want := range map[int]time.Duration{0: interval, 1: 2 * time.Minute, 2: 4 * time.Minute, 4: 16 * time.Minute, 5: 30 * time.Minute, 60: 30 * time.Minute} {
		if got := backfillBackoff(interval, streak, maxBackoff); got != want {
			t.Fatalf("backfillBackoff(streak %d) = %v, want %v", streak, got, want)
		}
	}
}

// One unavailable row is not an outage: the loop keeps its normal interval
// (the row is set aside; other rows run).
func TestHowToApplyBackfillLoop_IsolatedUnavailableIsNotAnOutage(t *testing.T) {
	const interval = 30 * time.Millisecond
	results := make([]howtoapply.Result, 6)
	for i := range results {
		results[i] = howtoapply.Result{Scanned: 1, Unavailable: 1}
	}
	ticks := &scriptedTicks{results: results}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = runHowToApplyBackfillLoop(ctx, ticks.run, 10, interval, 0, time.Hour) }()
	require.Eventually(t, func() bool { return ticks.count() >= 5 }, 2*time.Second, 2*time.Millisecond,
		"no backoff: ticks keep the interval")
}

func TestOutageLogEscalatesAfterAnHour(t *testing.T) {
	start := time.Now()
	require.False(t, outageEscalated(start, start.Add(59*time.Minute)))
	require.True(t, outageEscalated(start, start.Add(61*time.Minute)))
}

// A "none" verdict is model work too: a tick full of rows the model found no
// instructions in re-runs at once (those rows left the backlog).
func TestHowToApplyBackfillLoop_NoneVerdictsReRun(t *testing.T) {
	const limit = 4
	ticks := &scriptedTicks{results: []howtoapply.Result{
		{Scanned: limit, Peeled: 1, None: 3}, {Scanned: 2, None: 2},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = runHowToApplyBackfillLoop(ctx, ticks.run, limit, time.Hour, 0, time.Hour) }()
	require.Eventually(t, func() bool { return ticks.count() == 2 }, time.Second, 5*time.Millisecond)
	time.Sleep(150 * time.Millisecond)
	require.Equal(t, 2, ticks.count(), "a partial tick waits the interval")
}

// With a runtime interval of 0 the loop is paused (no tick); setting it
// back resumes it without a restart, and the limit is re-read per tick.
func TestHowToApplyBackfillLoop_RuntimePauseAndResume(t *testing.T) {
	prev := pausedRecheck
	pausedRecheck = 5 * time.Millisecond
	t.Cleanup(func() { pausedRecheck = prev })
	var mu sync.Mutex
	interval := time.Duration(0)
	limit := 10
	get := func() (time.Duration, int) { mu.Lock(); defer mu.Unlock(); return interval, limit }
	ticks := &scriptedTicks{}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		_ = runHowToApplyBackfillLoopFn(ctx, ticks.run,
			func() int { _, l := get(); return l },
			func() time.Duration { i, _ := get(); return i }, 0, time.Hour)
	}()
	time.Sleep(60 * time.Millisecond)
	require.Zero(t, ticks.count(), "interval 0 pauses the loop")
	mu.Lock()
	interval = 10 * time.Millisecond
	mu.Unlock()
	require.Eventually(t, func() bool { return ticks.count() >= 2 }, 2*time.Second, 5*time.Millisecond)
}
