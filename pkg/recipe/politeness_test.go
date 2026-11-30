package recipe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// stampServer records when each request arrived.
type stampServer struct {
	mu    sync.Mutex
	times []time.Time
}

func (s *stampServer) stamp() {
	s.mu.Lock()
	s.times = append(s.times, time.Now())
	s.mu.Unlock()
}

// slotRounding absorbs rate.Every storing the interval as a float rate
// (slots land 59.999999ms apart for 60ms); it is not wake-up jitter.
const slotRounding = time.Microsecond

// observedLimiter is a host limiter that records the scheduled time of every
// slot it grants (ordered, since a token bucket hands slots out in order).
func observedLimiter(interval time.Duration) (*HostLimiter, *stampServer) {
	grants := &stampServer{}
	lim := NewHostLimiter(interval)
	lim.OnGrant(func(_ string, at time.Time) {
		grants.mu.Lock()
		grants.times = append(grants.times, at)
		grants.mu.Unlock()
	})
	return lim, grants
}

func (s *stampServer) minGap() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	ts := slices.Clone(s.times)
	slices.SortFunc(ts, func(a, b time.Time) int { return a.Compare(b) })
	gap := time.Duration(1<<62 - 1)
	for i := 1; i < len(ts); i++ {
		gap = min(gap, ts[i].Sub(ts[i-1]))
	}
	return gap
}

// Every fetch of a recipe crawl (listing and detail pages) goes through the
// per-host limiter: requests to one host are spaced by its interval.
func TestPoliteness_DetailAndListingFetchesAreSpacedPerHost(t *testing.T) {
	stamps := &stampServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) {
		stamps.stamp()
		_, _ = fmt.Fprint(w, listing([]string{"/d/1", "/d/2", "/d/3"}, "/p2"))
	})
	mux.HandleFunc("/p2", func(w http.ResponseWriter, _ *http.Request) {
		stamps.stamp()
		_, _ = fmt.Fprint(w, listing([]string{"/d/4"}, ""))
	})
	mux.HandleFunc("/d/", func(w http.ResponseWriter, _ *http.Request) { stamps.stamp(); _, _ = fmt.Fprint(w, ldDetail) })
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	const interval = 60 * time.Millisecond
	src := jobSource()
	src.BaseURL = srv.URL + "/p1"
	lim, grants := observedLimiter(interval)
	e := NewExecutor(htmlRecipe(Pagination{Mode: "next_link", Next: nextLink}), httptestFetcher{client: srv.Client()},
		WithHostLimiter(lim))
	_, err := drain(t, e, src)
	require.NoError(t, err)
	require.Len(t, stamps.times, 6)
	// Every fetch took a limiter slot, and the slots are spaced by the
	// interval. Slot times, not request arrival times: when a woken
	// goroutine's request reaches the server is up to the runtime.
	require.Len(t, grants.times, 6)
	assert.GreaterOrEqual(t, grants.minGap(), interval-slotRounding)
}

// The limiter is shared: two sources on one host do not double its rate.
func TestPoliteness_LimiterIsSharedAcrossSources(t *testing.T) {
	stamps := &stampServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		stamps.stamp()
		_, _ = fmt.Fprintf(w, `{"jobs":[%s]}`, apiJob(1))
	}))
	t.Cleanup(srv.Close)

	const interval = 50 * time.Millisecond
	shared, grants := observedLimiter(interval)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			src := jobSource()
			src.BaseURL = srv.URL
			e := NewExecutor(apiRecipe(Pagination{Mode: "none"}), httptestFetcher{client: srv.Client()}, WithHostLimiter(shared))
			for j := 0; j < 3; j++ {
				_, _, _, _, _, err := e.Page(context.Background(), src, PageState{})
				assert.NoError(t, err)
			}
		}()
	}
	wg.Wait()
	require.Len(t, stamps.times, 6)
	require.Len(t, grants.times, 6)
	assert.GreaterOrEqual(t, grants.minGap(), interval-slotRounding)
}

// A recipe's own delay_ms is honoured when it is slower than the default.
func TestPoliteness_RecipeDelayIsAFloor(t *testing.T) {
	assert.Equal(t, 300*time.Millisecond, minInterval(Pagination{DelayMs: 300}, 100*time.Millisecond))
	assert.Equal(t, 100*time.Millisecond, minInterval(Pagination{DelayMs: 20}, 100*time.Millisecond))
}

// A detail page answering 429 (after the client's retries) ends the slice
// with ErrRateLimited, like a listing 429; the crawl does not move on to
// the next detail page or listing.
func TestPoliteness_DetailRateLimitEndsTheSlice(t *testing.T) {
	t.Run("html listing", func(t *testing.T) {
		var after429 int
		var mu sync.Mutex
		mux := http.NewServeMux()
		mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, listing([]string{"/d/1", "/d/limited", "/d/3"}, "/p2"))
		})
		mux.HandleFunc("/d/limited", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })
		mux.HandleFunc("/d/", func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == "/d/3" {
				mu.Lock()
				after429++
				mu.Unlock()
			}
			_, _ = fmt.Fprint(w, ldDetail)
		})
		_, err := runHTML(t, mux, Pagination{Mode: "next_link", Next: nextLink})
		require.ErrorIs(t, err, ErrRateLimited)
		assert.Zero(t, after429, "no further detail page is fetched after a 429")
	})
	t.Run("sitemap", func(t *testing.T) {
		var base string
		mux := http.NewServeMux()
		mux.HandleFunc("/sitemap.xml", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprintf(w, "<urlset><url><loc>%s/job/1</loc></url><url><loc>%s/job/2</loc></url></urlset>", base, base)
		})
		mux.HandleFunc("/job/1", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })
		mux.HandleFunc("/job/2", func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, ldDetail) })
		srv := httptest.NewServer(mux)
		t.Cleanup(srv.Close)
		base = srv.URL
		e := NewExecutor(sitemapRecipe(0), httptestFetcher{client: srv.Client()})
		_, err := drain(t, e, domain.Source{BaseURL: base, Kinds: []string{"job"}})
		require.ErrorIs(t, err, ErrRateLimited)
	})
}

// The slice deadline is checked between detail fetches: a listing page whose
// details outlast the slice returns what it has, and the next slice resumes
// this page after the details already processed (done=false).
func TestPoliteness_SliceDeadlineStopsBetweenDetailFetches(t *testing.T) {
	var fetched int
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, listing([]string{"/d/1", "/d/2", "/d/3", "/d/4"}, "/p2"))
	})
	mux.HandleFunc("/d/", func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		fetched++
		mu.Unlock()
		_, _ = fmt.Fprint(w, ldDetail)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	src := jobSource()
	src.BaseURL = srv.URL + "/p1"
	e := NewExecutor(htmlRecipe(Pagination{Mode: "next_link", Next: nextLink}), httptestFetcher{client: srv.Client()},
		WithDeadline(time.Now().Add(-time.Second)))

	start := PageState{fp: "prev"}
	items, _, _, next, done, err := e.Page(context.Background(), src, start)
	require.NoError(t, err)
	assert.False(t, done)
	assert.Len(t, items, 1, "stops after the first detail fetch once the deadline passed")
	assert.Equal(t, 1, fetched)
	assert.Equal(t, 1, next.page, "still on this listing page")
	assert.Equal(t, src.BaseURL, next.url)
	assert.Equal(t, start.fp, next.fp, "repeat detection still compares with the previous page")
	assert.Equal(t, 1, next.detail, "resumes after the first detail")
	assert.NotEmpty(t, next.detailFP)
}

// H2 repro: every slice's deadline has already passed when it reaches the
// detail fetches. Before the fix each slice re-fetched /d/1 and resumed at the
// same position, so /d/2 was never fetched and the run looped forever. The
// cut position is now part of the resume state: each slice fetches the next
// detail page, and the listing completes.
func TestPoliteness_DeadlineCutPagesProgressAcrossSlices(t *testing.T) {
	var mu sync.Mutex
	fetched := map[string]int{}
	mux := http.NewServeMux()
	mux.HandleFunc("/p1", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, listing([]string{"/d/1", "/d/2", "/d/3"}, ""))
	})
	mux.HandleFunc("/d/", func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		fetched[req.URL.Path]++
		mu.Unlock()
		_, _ = fmt.Fprint(w, ldDetail)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	src := jobSource()
	src.BaseURL = srv.URL + "/p1"

	st, done := PageState{}, false
	var all int
	for slice := 0; slice < 10 && !done; slice++ {
		// A fresh executor per slice, resumed from the persisted state, as
		// the crawl handler does.
		raw, err := MarshalState(st)
		require.NoError(t, err)
		resumed, err := UnmarshalState(raw)
		require.NoError(t, err)
		e := NewExecutor(htmlRecipe(Pagination{Mode: "next_link", Next: nextLink}), httptestFetcher{client: srv.Client()},
			WithDeadline(time.Now().Add(-time.Second)))
		var items []domain.ExternalOpportunity
		items, _, _, st, done, err = e.Page(context.Background(), src, resumed)
		require.NoError(t, err)
		all += len(items)
	}
	require.True(t, done, "the listing completes")
	assert.Equal(t, map[string]int{"/d/1": 1, "/d/2": 1, "/d/3": 1}, fetched, "each detail page fetched exactly once")
	assert.Equal(t, 3, all)
}

func TestPoliteness_DeadlineCutSitemapBatchProgresses(t *testing.T) {
	var mu sync.Mutex
	fetched := map[string]int{}
	srv, base := sitemapServer(t, 3, nil)
	_ = base
	src := domain.Source{BaseURL: base, Kinds: []string{"job"}}
	counting := countingFetcher{inner: httptestFetcher{client: srv.Client()}, mu: &mu, seen: fetched}

	st, done := PageState{}, false
	for slice := 0; slice < 10 && !done; slice++ {
		e := NewExecutor(sitemapRecipe(0), counting, WithDeadline(time.Now().Add(-time.Second)))
		var err error
		_, _, _, st, done, err = e.Page(context.Background(), src, st)
		require.NoError(t, err)
	}
	require.True(t, done)
	for i := 1; i <= 3; i++ {
		assert.Equal(t, 1, fetched[fmt.Sprintf("%s/job/%d", base, i)], "job %d", i)
	}
}

type countingFetcher struct {
	inner Fetcher
	mu    *sync.Mutex
	seen  map[string]int
}

func (c countingFetcher) Get(ctx context.Context, u string) ([]byte, int, error) {
	c.mu.Lock()
	c.seen[u]++
	c.mu.Unlock()
	return c.inner.Get(ctx, u)
}
