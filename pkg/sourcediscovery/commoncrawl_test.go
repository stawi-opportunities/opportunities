package sourcediscovery

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// ccServer is a fake index server: collinfo, page counts and pages, with a
// scripted number of 503s before each URL answers.
type ccServer struct {
	mu       sync.Mutex
	pages    [][]string
	failures map[string]int // query → 503s still to serve
	served   []string
}

func (s *ccServer) handler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		key := r.URL.RequestURI()
		s.served = append(s.served, key)
		if n := s.failures[r.URL.Query().Get("page")+r.URL.Query().Get("showNumPages")]; n > 0 {
			s.failures[r.URL.Query().Get("page")+r.URL.Query().Get("showNumPages")] = n - 1
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		switch {
		case r.URL.Path == "/collinfo.json":
			_, _ = fmt.Fprintf(w, `[{"id":"CC-MAIN-2026-47","cdx-api":"http://%s/CC-MAIN-2026-47-index"}]`, r.Host)
		case r.URL.Query().Get("showNumPages") == "true":
			_, _ = fmt.Fprintf(w, `{"pages": %d, "pageSize": 1, "blocks": %d}`, len(s.pages), len(s.pages))
		default:
			var p int
			_, _ = fmt.Sscanf(r.URL.Query().Get("page"), "%d", &p)
			if p >= len(s.pages) {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for _, u := range s.pages[p] {
				_, _ = fmt.Fprintf(w, "{\"url\": %q}\n", u)
			}
			_, _ = fmt.Fprintln(w, "not json")
		}
	})
}

func newTestIndex(t *testing.T, s *ccServer) (*CCIndex, *[]time.Duration) {
	t.Helper()
	srv := httptest.NewServer(s.handler(t))
	t.Cleanup(srv.Close)
	var mu sync.Mutex
	var slept []time.Duration
	idx := &CCIndex{
		Fetcher:     NewHTTPFetcher(srv.Client(), "opportunities-bot/2.0"),
		Server:      srv.URL,
		MinInterval: 2 * time.Second,
		Attempts:    3,
		Backoff:     10 * time.Second,
	}
	idx.sleep = func(ctx context.Context, d time.Duration) error {
		mu.Lock()
		slept = append(slept, d)
		mu.Unlock()
		return ctx.Err()
	}
	return idx, &slept
}

func TestCCIndexReadsEveryPageOnce(t *testing.T) {
	s := &ccServer{pages: [][]string{
		{"https://apply.workable.com/acme/", "https://apply.workable.com/acme/j/1"},
		{"https://apply.workable.com/acme/", "https://apply.workable.com/beta/"},
	}}
	idx, _ := newTestIndex(t, s)

	id, err := idx.IndexID(context.Background())
	require.NoError(t, err)
	require.Equal(t, "CC-MAIN-2026-47", id)

	urls, err := idx.URLs(context.Background(), "apply.workable.com/*")
	require.NoError(t, err)
	require.Equal(t, []string{"https://apply.workable.com/acme/", "https://apply.workable.com/acme/j/1", "https://apply.workable.com/beta/"}, urls)
}

func TestCCIndexRetriesOverloadWithGrowingBackoff(t *testing.T) {
	s := &ccServer{
		pages:    [][]string{{"https://acme.breezy.hr/"}},
		failures: map[string]int{"0": 2}, // page 0 fails twice, then answers
	}
	idx, slept := newTestIndex(t, s)
	urls, err := idx.URLs(context.Background(), "*.breezy.hr")
	require.NoError(t, err)
	require.Equal(t, []string{"https://acme.breezy.hr/"}, urls)

	var backoffs []time.Duration
	for _, d := range *slept {
		if d >= 10*time.Second {
			backoffs = append(backoffs, d)
		}
	}
	require.Equal(t, []time.Duration{10 * time.Second, 20 * time.Second}, backoffs, "backoff doubles between attempts")
}

func TestCCIndexGivesUpAfterTheLastAttempt(t *testing.T) {
	s := &ccServer{
		pages:    [][]string{{"https://a.breezy.hr/"}, {"https://b.breezy.hr/"}},
		failures: map[string]int{"1": 99},
	}
	idx, _ := newTestIndex(t, s)
	urls, err := idx.URLs(context.Background(), "*.breezy.hr")
	require.ErrorIs(t, err, ErrCCUnavailable)
	require.Equal(t, []string{"https://a.breezy.hr/"}, urls, "the pages read before the failure are kept")
}

// Requests are spaced MinInterval apart. The fake sleep does not advance
// the clock, so each request's slot lies one interval past the previous
// one: the waits grow by MinInterval.
func TestCCIndexPacesRequests(t *testing.T) {
	s := &ccServer{pages: [][]string{{"https://a.breezy.hr/"}, {"https://b.breezy.hr/"}}}
	idx, slept := newTestIndex(t, s)
	_, err := idx.URLs(context.Background(), "*.breezy.hr")
	require.NoError(t, err)
	// collinfo, showNumPages, page 0, page 1.
	require.Len(t, *slept, 4)
	for i := 1; i < 4; i++ {
		want := time.Duration(i) * 2 * time.Second
		require.InDelta(t, want.Seconds(), (*slept)[i].Seconds(), 0.5, "request %d waits for its slot", i)
	}
}

func TestCCIndexHonoursCancellation(t *testing.T) {
	s := &ccServer{pages: [][]string{{"https://a.breezy.hr/"}}}
	idx, _ := newTestIndex(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := idx.URLs(ctx, "*.breezy.hr")
	require.ErrorIs(t, err, context.Canceled)
}
