package recipe

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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

func (s *stampServer) minGap() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	gap := time.Duration(1<<62 - 1)
	for i := 1; i < len(s.times); i++ {
		gap = min(gap, s.times[i].Sub(s.times[i-1]))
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
	e := NewExecutor(htmlRecipe(Pagination{Mode: "next_link", Next: nextLink}), httptestFetcher{client: srv.Client()},
		WithHostLimiter(NewHostLimiter(interval)))
	_, err := drain(t, e, src)
	require.NoError(t, err)
	require.Len(t, stamps.times, 6)
	assert.GreaterOrEqual(t, stamps.minGap(), interval-5*time.Millisecond)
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
	shared := NewHostLimiter(interval)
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
	assert.GreaterOrEqual(t, stamps.minGap(), interval-5*time.Millisecond)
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
// details outlast the slice returns what it has and repeats the same page in
// the next slice (done=false, same position), instead of overrunning.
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
	assert.Equal(t, start.page, next.page)
	assert.Equal(t, start.url, next.url)
	assert.Equal(t, start.fp, next.fp, "the next slice repeats this page")
}
