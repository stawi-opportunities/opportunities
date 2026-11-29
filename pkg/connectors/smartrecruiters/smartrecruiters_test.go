package smartrecruiters

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// fakePostings mimics GET /v1/companies/{id}/postings: offset/limit paging,
// at most 100 per page (the live API clamps a larger limit to 100), and
// totalFound.
func fakePostings(t *testing.T, total int, calls *atomic.Int32) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		require.Equal(t, "/v1/companies/acme/postings", req.URL.Path)
		offset, _ := strconv.Atoi(req.URL.Query().Get("offset"))
		limit, _ := strconv.Atoi(req.URL.Query().Get("limit"))
		if limit <= 0 || limit > 100 {
			limit = 100
		}
		var content []map[string]any
		for i := offset; i < min(offset+limit, total); i++ {
			content = append(content, map[string]any{"id": fmt.Sprintf("p%d", i), "name": fmt.Sprintf("Job %d", i),
				"location": map[string]any{"city": "Nairobi", "country": "ke"}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"offset": offset, "limit": limit, "totalFound": total, "content": content})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func source(base string) domain.Source {
	s := domain.Source{Type: domain.SourceSmartRecruitersAPI, BaseURL: base + "/v1/companies/acme"}
	s.ID = "sr-1"
	return s
}

func drain(t *testing.T, it connectors.CrawlIterator) []domain.ExternalOpportunity {
	t.Helper()
	var all []domain.ExternalOpportunity
	for it.Next(context.Background()) {
		all = append(all, it.Items()...)
	}
	require.NoError(t, it.Err())
	return all
}

// The connector fetched only the first page of /postings (100 of them), so a
// company with 250 openings lost 150. It now pages by offset to totalFound.
func TestCrawl_PagesThroughEveryPosting(t *testing.T) {
	var calls atomic.Int32
	srv := fakePostings(t, 250, &calls)
	c := New(httpx.NewClient(5*time.Second, "test"))

	all := drain(t, c.Crawl(context.Background(), source(srv.URL)))

	require.Len(t, all, 250)
	assert.Equal(t, "p0", all[0].ExternalID)
	assert.Equal(t, "p249", all[249].ExternalID)
	assert.EqualValues(t, 3, calls.Load(), "100 per page, stops at totalFound")
}

func TestCrawl_EmptyBoardIsOneRequest(t *testing.T) {
	var calls atomic.Int32
	srv := fakePostings(t, 0, &calls)
	c := New(httpx.NewClient(5*time.Second, "test"))
	require.Empty(t, drain(t, c.Crawl(context.Background(), source(srv.URL))))
	assert.EqualValues(t, 1, calls.Load())
}

// Paging is checkpointed, so a bounded slice resumes at the next offset.
func TestCrawl_ResumesFromCheckpoint(t *testing.T) {
	var calls atomic.Int32
	srv := fakePostings(t, 250, &calls)
	c := New(httpx.NewClient(5*time.Second, "test"))

	it := c.Crawl(context.Background(), source(srv.URL))
	require.True(t, it.Next(context.Background()))
	require.False(t, connectors.Exhausted(it))
	cp := it.(connectors.CheckpointableIterator).Checkpoint()
	require.NotNil(t, cp)

	rest := drain(t, c.CrawlResume(context.Background(), source(srv.URL), cp))
	require.Len(t, rest, 150)
	assert.Equal(t, "p100", rest[0].ExternalID)
}

func TestCrawl_LastPageIsExhausted(t *testing.T) {
	var calls atomic.Int32
	srv := fakePostings(t, 150, &calls)
	c := New(httpx.NewClient(5*time.Second, "test"))
	it := c.Crawl(context.Background(), source(srv.URL))
	var exhausted []bool
	for it.Next(context.Background()) {
		exhausted = append(exhausted, connectors.Exhausted(it))
	}
	require.NoError(t, it.Err())
	assert.Equal(t, []bool{false, true}, exhausted)
}

// Paging is polite: page requests wait on the shared per-host limiter.
func TestCrawl_PagesWaitOnTheHostLimiter(t *testing.T) {
	var calls atomic.Int32
	srv := fakePostings(t, 300, &calls)
	const interval = 80 * time.Millisecond
	c := New(httpx.NewClient(5*time.Second, "test"), WithHostLimiter(httpx.NewHostLimiter(interval)))
	start := time.Now()
	require.Len(t, drain(t, c.Crawl(context.Background(), source(srv.URL))), 300)
	assert.EqualValues(t, 3, calls.Load())
	assert.GreaterOrEqual(t, time.Since(start), 2*interval-10*time.Millisecond, "3 requests to one host span at least 2 intervals")
}
