// Package sourcediscovery finds new crawl sources automatically and proposes
// them for operator review: tenants of multi-tenant ATS platforms whose jobs
// are in Africa (Common Crawl URL index, then a sample of each board's jobs)
// and African employer career sites whose job pages carry schema.org
// JobPosting JSON-LD. Every proposal is checked against the crawl opt-out
// list (robots.txt and site terms do not gate it), and is inserted PAUSED with
// discovery_review=pending: nothing it finds is crawled until an operator
// approves it in the admin crawl screens.
package sourcediscovery

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
	"github.com/stawi-opportunities/opportunities/pkg/market"
)

// Fetcher reads public URLs. *httpx.Client satisfies it (the opt-out list,
// robots.txt Crawl-delay and retries included); NewHTTPFetcher adapts a plain
// client for the Common Crawl index, which paces and retries itself.
type Fetcher interface {
	Get(ctx context.Context, url string, headers map[string]string) ([]byte, int, error)
	Post(ctx context.Context, url string, body []byte, headers map[string]string) ([]byte, int, error)
}

// maxBody caps one response read by NewHTTPFetcher (an index page is a few
// megabytes).
const maxBody = 32 << 20

// NewHTTPFetcher is a Fetcher over c that sends userAgent and does no
// retries, robots checks or pacing of its own.
func NewHTTPFetcher(c *http.Client, userAgent string) Fetcher {
	return httpFetcher{c: c, ua: userAgent}
}

type httpFetcher struct {
	c  *http.Client
	ua string
}

func (f httpFetcher) Get(ctx context.Context, url string, headers map[string]string) ([]byte, int, error) {
	return f.do(ctx, http.MethodGet, url, nil, headers)
}

func (f httpFetcher) Post(ctx context.Context, url string, body []byte, headers map[string]string) ([]byte, int, error) {
	return f.do(ctx, http.MethodPost, url, body, headers)
}

func (f httpFetcher) do(ctx context.Context, method, url string, body []byte, headers map[string]string) ([]byte, int, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, rd)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", f.ua)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := f.c.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read %s: %w", url, err)
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
		if wait, ok := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
			return b, resp.StatusCode, &RetryAfterError{Status: resp.StatusCode, Wait: wait}
		}
	}
	return b, resp.StatusCode, nil
}

// RetryAfterError is a 429 or 503 answer that said how long to wait.
type RetryAfterError struct {
	Status int
	Wait   time.Duration
}

func (e *RetryAfterError) Error() string {
	return fmt.Sprintf("HTTP %d, retry after %s", e.Status, e.Wait)
}

// parseRetryAfter reads a Retry-After header: seconds or an HTTP date.
func parseRetryAfter(v string, now time.Time) (time.Duration, bool) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, false
	}
	if secs, err := strconv.Atoi(v); err == nil {
		return max(time.Duration(secs)*time.Second, 0), true
	}
	if t, err := http.ParseTime(v); err == nil {
		return max(t.Sub(now), 0), true
	}
	return 0, false
}

// Job is one listing read while sampling a candidate source.
type Job struct {
	Title string
	// Country is the listing's country as the board states it: an ISO code
	// or a name. Location is its free-text location.
	Country  string
	Location string
	URL      string
}

// CountryCode resolves the job's country: the stated country first, then
// the location text. "" when neither names one.
func (j Job) CountryCode() string {
	if c := locale.CountryCode(j.Country); c != "" {
		return c
	}
	if c := locale.InferCountry(j.Country); c != "" {
		return c
	}
	return locale.InferCountry(j.Location)
}

// Sample is what reading a candidate's jobs showed.
type Sample struct {
	Jobs int
	// African counts the jobs located in an African country, by ISO code.
	African   int
	Countries map[string]int
	Titles    []string
	URLs      []string
}

// maxSampleTitles caps the titles and URLs kept as evidence.
const maxSampleTitles = 5

// Summarize counts the jobs located in African countries. Remote roles
// open to Africa are not counted: a board qualifies by hiring in Africa.
// Titles and URLs of African jobs come first in the evidence.
func Summarize(jobs []Job) Sample {
	s := Sample{Jobs: len(jobs), Countries: map[string]int{}}
	var other []Job
	for _, j := range jobs {
		c := j.CountryCode()
		if c == "" || !locale.IsAfrican(c) {
			other = append(other, j)
			continue
		}
		s.African++
		s.Countries[c]++
		s.addExample(j)
	}
	for _, j := range other {
		s.addExample(j)
	}
	return s
}

func (s *Sample) addExample(j Job) {
	if t := strings.TrimSpace(j.Title); t != "" && len(s.Titles) < maxSampleTitles {
		s.Titles = append(s.Titles, t)
	}
	if u := strings.TrimSpace(j.URL); u != "" && len(s.URLs) < maxSampleTitles {
		s.URLs = append(s.URLs, u)
	}
}

// Share is the fraction of sampled jobs in Africa.
func (s Sample) Share() float64 {
	if s.Jobs == 0 {
		return 0
	}
	return float64(s.African) / float64(s.Jobs)
}

// EastAfrican counts the sampled jobs in the priority region.
func (s Sample) EastAfrican() int {
	n := 0
	for c, k := range s.Countries {
		if market.IsEastAfrica(c) {
			n += k
		}
	}
	return n
}

// MainCountry is the country holding at least 60% of the African jobs, or
// "" when they spread over several.
func (s Sample) MainCountry() string {
	cs := s.SortedCountries()
	if len(cs) > 0 && float64(s.Countries[cs[0]]) >= 0.6*float64(s.African) {
		return cs[0]
	}
	return ""
}

// SortedCountries lists the countries most jobs first, East Africa first on
// a tie, then alphabetically.
func (s Sample) SortedCountries() []string {
	cs := make([]string, 0, len(s.Countries))
	for c := range s.Countries {
		cs = append(cs, c)
	}
	sort.Slice(cs, func(i, j int) bool {
		a, b := cs[i], cs[j]
		if s.Countries[a] != s.Countries[b] {
			return s.Countries[a] > s.Countries[b]
		}
		if ea, eb := market.IsEastAfrica(a), market.IsEastAfrica(b); ea != eb {
			return ea
		}
		return a < b
	})
	return cs
}

// eastAfricaFirst orders candidates East Africa first, then by African jobs.
func eastAfricaFirst(cs []Candidate) {
	slices.SortStableFunc(cs, func(a, b Candidate) int {
		if ea, eb := a.Sample.EastAfrican() > 0, b.Sample.EastAfrican() > 0; ea != eb {
			if ea {
				return -1
			}
			return 1
		}
		return b.Sample.African - a.Sample.African
	})
}
