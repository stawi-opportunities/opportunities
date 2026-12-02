package sourcediscovery

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// DefaultCCIndexServer is the Common Crawl URL index server.
const DefaultCCIndexServer = "https://index.commoncrawl.org"

// CCIndex queries the Common Crawl URL index (CDX API) politely: one request
// at a time, at least MinInterval apart, retrying the 5xx and 429 answers
// the index server gives under load with a growing backoff. Common Crawl's
// robots.txt asks crawlers not to crawl the index, but says that does not
// mean you should not talk to the CDX API; this is that API, paced.
type CCIndex struct {
	// Fetcher reads index pages with no retries of its own (NewHTTPFetcher
	// over a client without retries): CCIndex paces and retries itself.
	Fetcher Fetcher
	// Server is the index server (DefaultCCIndexServer).
	Server string
	// MinInterval spaces requests to the index server (default 3s).
	MinInterval time.Duration
	// Attempts is how often one page is asked for (default 5).
	Attempts int
	// Backoff is the wait before the first retry, doubled each time
	// (default 10s).
	Backoff time.Duration
	// MaxPages caps the index pages read for one query (default 10; each
	// page is about 15,000 URLs).
	MaxPages int

	sleep func(ctx context.Context, d time.Duration) error
	mu    sync.Mutex
	last  time.Time
	api   string // resolved cdx-api of the latest index
}

// errBadRequest is the index's answer to a page past the last.
var errBadRequest = errors.New("HTTP 400")

// ErrCCUnavailable marks an index page the server would not serve after
// every attempt.
var ErrCCUnavailable = errors.New("common crawl index unavailable")

func (c *CCIndex) defaults() {
	if c.Server == "" {
		c.Server = DefaultCCIndexServer
	}
	if c.MinInterval <= 0 {
		c.MinInterval = 3 * time.Second
	}
	if c.Attempts <= 0 {
		c.Attempts = 5
	}
	if c.Backoff <= 0 {
		c.Backoff = 10 * time.Second
	}
	if c.MaxPages <= 0 {
		c.MaxPages = 10
	}
	if c.sleep == nil {
		c.sleep = sleepCtx
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// IndexID names the index queries read ("CC-MAIN-2026-47"), resolving the
// latest one on first use.
func (c *CCIndex) IndexID(ctx context.Context) (string, error) {
	api, err := c.indexAPI(ctx)
	if err != nil {
		return "", err
	}
	u, err := url.Parse(api)
	if err != nil {
		return "", fmt.Errorf("common crawl: index api %q: %w", api, err)
	}
	id := u.Path
	if len(id) > 0 && id[0] == '/' {
		id = id[1:]
	}
	return strings.TrimSuffix(id, "-index"), nil
}

func (c *CCIndex) indexAPI(ctx context.Context) (string, error) {
	c.defaults()
	c.mu.Lock()
	api := c.api
	c.mu.Unlock()
	if api != "" {
		return api, nil
	}
	body, err := c.get(ctx, c.Server+"/collinfo.json")
	if err != nil {
		return "", fmt.Errorf("common crawl: collinfo: %w", err)
	}
	var cols []struct {
		API string `json:"cdx-api"`
	}
	if err := json.Unmarshal(body, &cols); err != nil || len(cols) == 0 || cols[0].API == "" {
		return "", fmt.Errorf("common crawl: collinfo lists no index")
	}
	c.mu.Lock()
	c.api = cols[0].API
	c.mu.Unlock()
	return cols[0].API, nil
}

// QueryOpts narrows an index query.
type QueryOpts struct {
	// Filters are CDX filter expressions ("~url:.*/careers.*").
	Filters []string
	// RandomPages, when set and the query spans more pages, reads that many
	// pages picked at random instead of the first MaxPages: a ccTLD spans
	// hundreds of pages, and successive runs then cover all of it.
	RandomPages int
}

// URLs returns the distinct URLs the latest index holds for a CDX url
// pattern ("apply.workable.com/*", "*.breezy.hr"), reading at most MaxPages
// index pages. A page the server will not serve ends the scan with the URLs
// read so far and ErrCCUnavailable.
func (c *CCIndex) URLs(ctx context.Context, pattern string) ([]string, error) {
	return c.Query(ctx, pattern, QueryOpts{})
}

// Query is URLs with filters and page sampling.
func (c *CCIndex) Query(ctx context.Context, pattern string, opts QueryOpts) ([]string, error) {
	api, err := c.indexAPI(ctx)
	if err != nil {
		return nil, err
	}
	q := url.Values{"url": {pattern}, "output": {"json"}, "fl": {"url"}}
	for _, f := range opts.Filters {
		q.Add("filter", f)
	}
	total := 0
	if body, err := c.get(ctx, api+"?"+q.Encode()+"&showNumPages=true"); err == nil {
		var n struct {
			Pages int `json:"pages"`
		}
		if json.Unmarshal(body, &n) == nil {
			total = n.Pages
		}
	} else if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	pages := make([]int, 0, c.MaxPages)
	switch {
	case total == 0:
		// Unknown page count: read from the first until a page is empty.
		for p := range c.MaxPages {
			pages = append(pages, p)
		}
	case opts.RandomPages > 0 && total > opts.RandomPages:
		pages = rand.Perm(total)[:opts.RandomPages]
	default:
		for p := range min(total, c.MaxPages) {
			pages = append(pages, p)
		}
	}

	seen := map[string]struct{}{}
	var out []string
	for _, p := range pages {
		body, err := c.get(ctx, api+"?"+q.Encode()+"&page="+strconv.Itoa(p))
		if p > 0 && errors.Is(err, errBadRequest) {
			// Past the last page the index answers 400.
			break
		}
		if err != nil {
			return out, fmt.Errorf("common crawl: %s page %d: %w", pattern, p, err)
		}
		sc := bufio.NewScanner(bytes.NewReader(body))
		sc.Buffer(make([]byte, 64*1024), 1024*1024)
		lines := 0
		for sc.Scan() {
			var row struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(sc.Bytes(), &row) != nil || row.URL == "" {
				continue
			}
			lines++
			if _, dup := seen[row.URL]; !dup {
				seen[row.URL] = struct{}{}
				out = append(out, row.URL)
			}
		}
		if lines == 0 && total == 0 {
			break
		}
	}
	return out, nil
}

// get reads one index URL, paced and retried.
// maxRetryAfter caps the wait a Retry-After header can ask for.
const maxRetryAfter = 10 * time.Minute

func (c *CCIndex) get(ctx context.Context, u string) ([]byte, error) {
	c.defaults()
	wait := c.Backoff
	var lastStatus int
	var lastErr error
	for attempt := range c.Attempts {
		if attempt > 0 {
			if err := c.sleep(ctx, wait); err != nil {
				return nil, err
			}
			wait *= 2
		}
		if err := c.pace(ctx); err != nil {
			return nil, err
		}
		body, status, err := c.Fetcher.Get(ctx, u, nil)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// A 429/503 that names its wait is honoured (capped), in place of
		// the doubling backoff when it asks for longer.
		var ra *RetryAfterError
		if errors.As(err, &ra) {
			err = nil
			if w := min(ra.Wait, maxRetryAfter); w > wait {
				wait = w
			}
		}
		recordCCRequest(status, err)
		switch {
		case err == nil && status == http.StatusOK:
			return body, nil
		case err == nil && status == http.StatusNotFound:
			// The index has no URL for the pattern (or no such page).
			return nil, nil
		case err == nil && status == http.StatusBadRequest:
			return nil, errBadRequest
		case err == nil && status != http.StatusTooManyRequests && status < 500:
			return nil, fmt.Errorf("HTTP %d", status)
		}
		lastStatus, lastErr = status, err
	}
	if lastErr != nil {
		return nil, fmt.Errorf("%w: %w", ErrCCUnavailable, lastErr)
	}
	return nil, fmt.Errorf("%w: HTTP %d", ErrCCUnavailable, lastStatus)
}

// pace holds a request until MinInterval has passed since the last one.
func (c *CCIndex) pace(ctx context.Context) error {
	c.mu.Lock()
	next := c.last.Add(c.MinInterval)
	now := time.Now()
	if next.Before(now) {
		next = now
	}
	c.last = next
	c.mu.Unlock()
	return c.sleep(ctx, time.Until(next))
}
