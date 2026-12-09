package optout

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
)

type fakeLister struct {
	mu    sync.Mutex
	rows  []Entry
	err   error
	calls atomic.Int32
	gate  chan struct{}
}

func (f *fakeLister) List(ctx context.Context) ([]Entry, error) {
	f.calls.Add(1)
	if f.gate != nil {
		select {
		case <-f.gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Entry(nil), f.rows...), f.err
}

func (f *fakeLister) set(rows []Entry, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows, f.err = rows, err
}

func entry(kind crawlpolicy.OptOutKind, value string) Entry {
	return Entry{Kind: string(kind), Value: value}
}

func TestNewEntry(t *testing.T) {
	at := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name, kind, value, reason string
		wantValue                 string
		wantErr                   bool
	}{
		{"domain normalised", "domain", "https://WWW.Example.org/jobs", "email from the site owner", "example.org", false},
		{"brand", "brand", "Jobberman", "takedown notice", "jobberman", false},
		{"url prefix", "url_prefix", "https://boards.greenhouse.io/Acme/", "email", "boards.greenhouse.io/acme", false},
		{"reason required", "domain", "example.org", "  ", "", true},
		{"unknown kind", "robots", "example.org", "x", "", true},
		{"bad domain", "domain", "nodot", "x", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, err := NewEntry(tc.kind, tc.value, tc.reason, at, "op1")
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantValue, e.Value)
			assert.Equal(t, at, e.RequestedAt)
			assert.Equal(t, "op1", e.AddedBy)
		})
	}
	e, err := NewEntry("domain", "example.org", "x", time.Time{}, "op1")
	require.NoError(t, err)
	assert.False(t, e.RequestedAt.IsZero(), "an unset request date is now")
}

// The provider reads the list once, serves it from memory until it is older
// than the interval, then re-reads it: an added site is refused within one
// interval, with no restart.
func TestProvider_RefreshesLazily(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	repo := &fakeLister{}
	p := NewProvider(repo, time.Minute)
	p.now = func() time.Time { return now }

	list, err := p.OptOutList(ctx)
	require.NoError(t, err)
	assert.Zero(t, list.Len())
	assert.EqualValues(t, 1, repo.calls.Load())

	repo.set([]Entry{entry(crawlpolicy.OptOutDomain, "example.org")}, nil)
	_, err = p.OptOutList(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 1, repo.calls.Load(), "fresh: served from memory")

	now = now.Add(61 * time.Second)
	require.ErrorIs(t, crawlpolicy.CheckOptOut(ctx, p, "https://jobs.example.org/1"), crawlpolicy.ErrOptedOut)
	assert.EqualValues(t, 2, repo.calls.Load())
}

// A failed refresh keeps the previous list; with no list ever read, the
// error is returned (nothing is fetched unchecked).
func TestProvider_ReadFailures(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	repo := &fakeLister{err: errors.New("db down")}
	p := NewProvider(repo, time.Minute)
	p.now = func() time.Time { return now }

	_, err := p.OptOutList(ctx)
	require.Error(t, err)
	err = crawlpolicy.CheckOptOut(ctx, p, "https://example.net/")
	require.Error(t, err)
	require.NotErrorIs(t, err, crawlpolicy.ErrOptedOut)

	repo.set([]Entry{entry(crawlpolicy.OptOutBrand, "jobberman")}, nil)
	now = now.Add(failBackoff)
	_, err = p.OptOutList(ctx)
	require.NoError(t, err)

	repo.set(nil, errors.New("db down again"))
	now = now.Add(2 * time.Minute)
	list, err := p.OptOutList(ctx)
	require.NoError(t, err, "the previous list is kept")
	_, ok := list.Match("https://www.jobberman.com.gh/")
	assert.True(t, ok)
}

// When the list is stale, one caller refreshes while the others keep the
// previous list (the hot path never queues on the database).
func TestProvider_OneRefresherAtATime(t *testing.T) {
	ctx := context.Background()
	repo := &fakeLister{}
	p := NewProvider(repo, time.Minute)
	clock := atomic.Pointer[time.Time]{}
	start := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	clock.Store(&start)
	p.now = func() time.Time { return *clock.Load() }
	_, err := p.OptOutList(ctx)
	require.NoError(t, err)

	later := start.Add(2 * time.Minute)
	clock.Store(&later)
	repo.gate = make(chan struct{})
	refreshing := make(chan struct{})
	go func() {
		defer close(refreshing)
		_, _ = p.OptOutList(ctx)
	}()
	require.Eventually(t, func() bool { return repo.calls.Load() == 2 }, time.Second, time.Millisecond)
	for range 5 {
		_, err := p.OptOutList(ctx)
		require.NoError(t, err)
	}
	assert.EqualValues(t, 2, repo.calls.Load(), "the other callers did not query")
	close(repo.gate)
	<-refreshing
}

// A failed first load is answered from memory for a short while, so a
// database outage at start-up is not queried by every caller in turn.
func TestProvider_FailedFirstLoadBacksOff(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	repo := &fakeLister{err: errors.New("db down")}
	p := NewProvider(repo, time.Minute)
	p.now = func() time.Time { return now }
	for range 3 {
		_, err := p.OptOutList(ctx)
		require.Error(t, err)
	}
	assert.EqualValues(t, 1, repo.calls.Load())
	now = now.Add(failBackoff + time.Millisecond)
	repo.set(nil, nil)
	_, err := p.OptOutList(ctx)
	require.NoError(t, err)
	assert.EqualValues(t, 2, repo.calls.Load())
}
