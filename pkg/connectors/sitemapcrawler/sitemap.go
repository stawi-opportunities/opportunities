// Package sitemapcrawler provides a connector that discovers job URLs from
// XML sitemaps and extracts structured JobPostings from each detail page
// (schema.org JSON-LD). It does NOT emit URL-only AI stubs.
package sitemapcrawler

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/spec/schemaorgjsonld"
	"github.com/stawi-opportunities/opportunities/pkg/content"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

// batchSize is how many sitemap URLs we attempt per Next() call. Each URL
// triggers one detail fetch for structured JSON-LD extraction.
const batchSize = 20

// jobPathPatterns are URL path fragments that indicate a job detail page.
var jobPathPatterns = []string{
	"/listing", "/listings/", "/job/", "/jobs/",
	"/position/", "/vacancy/", "/career/", "/posting/",
	"/opening/", "/adverts/", "/apply/",
}

// --------------------------------------------------------------------------
// XML types for sitemap parsing
// --------------------------------------------------------------------------

type sitemapIndex struct {
	XMLName  xml.Name  `xml:"sitemapindex"`
	Sitemaps []sitemap `xml:"sitemap"`
}

type sitemap struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod"`
}

type urlSet struct {
	XMLName xml.Name     `xml:"urlset"`
	URLs    []sitemapURL `xml:"url"`
}

type sitemapURL struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod"`
}

// --------------------------------------------------------------------------
// Connector
// --------------------------------------------------------------------------

// Connector discovers job URLs by crawling XML sitemaps.
type Connector struct {
	client     *httpx.Client
	sourceType domain.SourceType
	limiter    *httpx.HostLimiter
}

// Option configures a Connector.
type Option func(*Connector)

// WithHostLimiter paces every sitemap and detail fetch on the crawler's
// shared per-host limiter.
func WithHostLimiter(l *httpx.HostLimiter) Option {
	return func(c *Connector) { c.limiter = l }
}

// New creates a Connector with the default SourceSitemap type.
func New(client *httpx.Client, opts ...Option) *Connector {
	c := &Connector{client: client, sourceType: domain.SourceSitemap}
	for _, o := range opts {
		o(c)
	}
	return c
}

// NewTyped creates a Connector that reports the given SourceType.
func NewTyped(client *httpx.Client, st domain.SourceType, opts ...Option) *Connector {
	c := New(client, opts...)
	c.sourceType = st
	return c
}

// Type returns the SourceType this connector handles.
func (c *Connector) Type() domain.SourceType { return c.sourceType }

// Crawl begins a sitemap-based crawl of the given source.
// Uses source.LastSeenAt to skip sitemap entries that haven't changed since last crawl.
// Each discovered URL is fetched and mapped via schema.org JobPosting JSON-LD
// — URL-only stubs are never emitted.
func (c *Connector) Crawl(_ context.Context, source domain.Source) connectors.CrawlIterator {
	return &iterator{
		client:     c.client,
		limiter:    c.limiter,
		sourceType: c.sourceType,
		baseURL:    strings.TrimRight(source.BaseURL, "/"),
		batchSize:  batchSize,
		lastSeenAt: source.LastSeenAt,
	}
}

// cursor is the resume state persisted between crawl slices: how far into
// the discovered URL list the run got, and the last URL it finished (the
// list is re-read each slice and may have shifted).
type cursor struct {
	Pos  int    `json:"pos"`
	Last string `json:"last,omitempty"`
	// Since is the lastmod cutoff the run started with: every slice of the
	// run filters the sitemap the same way, so Pos and Last keep pointing
	// into the same list.
	Since *time.Time `json:"since,omitempty"`
}

// CrawlResume continues a run from the checkpoint of an earlier slice, so a
// sitemap larger than one slice is read to the end over several slices
// instead of re-reading its first pages every time. A nil or unreadable
// checkpoint starts from the top, as Crawl does.
func (c *Connector) CrawlResume(ctx context.Context, source domain.Source, cp *connectors.CheckpointState) connectors.CrawlIterator {
	it, _ := c.Crawl(ctx, source).(*iterator)
	if cp == nil || len(cp.Cursor) == 0 {
		return it
	}
	var cur cursor
	if err := json.Unmarshal(cp.Cursor, &cur); err != nil || cur.Pos < 0 {
		return it
	}
	it.resume = &cur
	// The run's own cutoff, not the source's current LastSeenAt (which a
	// finished slice may have moved): entries the first slice kept must not
	// be dropped as unchanged, nor unchanged ones fetched.
	it.lastSeenAt = cur.Since
	return it
}

// --------------------------------------------------------------------------
// Iterator
// --------------------------------------------------------------------------

type iterator struct {
	client   *httpx.Client
	limiter  *httpx.HostLimiter
	resume   *cursor // set by CrawlResume
	lastDone string  // last URL of the most recent batch
	// deadline is the slice deadline (SetDeadline); discovery stops there.
	deadline        time.Time
	fetchedSitemaps int
	// truncated: discovery stopped at a cap or the deadline.
	truncated bool
	// detailFetches / detailDisallowed count this slice's job-page fetches
	// and how many robots.txt refused.
	detailFetches, detailDisallowed int
	sourceType                      domain.SourceType
	baseURL                         string
	lastSeenAt                      *time.Time // skip sitemap entries older than this
	jobURLs                         []string   // all discovered job URLs
	pos                             int        // current position in jobURLs
	batchSize                       int
	raw                             []byte
	status                          int
	err                             error
	done                            bool
	jobs                            []domain.ExternalOpportunity
}

func (it *iterator) Next(ctx context.Context) bool {
	if it.err != nil || it.done {
		return false
	}

	// First call: discover all job URLs from sitemaps.
	if it.jobURLs == nil {
		if err := it.discover(ctx); err != nil {
			it.err = err
			return false
		}
		util.Log(ctx).
			WithField("url", it.baseURL).
			WithField("count", len(it.jobURLs)).
			Info("sitemapcrawler: discovered job URLs")
		if len(it.jobURLs) == 0 {
			it.done = true
			return false
		}
		it.pos = it.resumePos()
	}

	// Advance until we fill a non-empty structured batch or run out of URLs.
	// Pages without JobPosting JSON-LD are skipped (no AI stubs).
	for it.pos < len(it.jobURLs) {
		end := it.pos + it.batchSize
		if end > len(it.jobURLs) {
			end = len(it.jobURLs)
		}
		batch := it.jobURLs[it.pos:end]
		it.pos = end
		it.lastDone = batch[len(batch)-1]

		jobs := make([]domain.ExternalOpportunity, 0, len(batch))
		var lastStatus int
		var lastBody []byte
		structured, skipped, disallowed := 0, 0, 0
		for _, u := range batch {
			if err := it.limiter.Wait(ctx, u, 0); err != nil {
				it.err = err
				return false
			}
			opp, body, status, ok, ferr := fetchStructuredJob(httpx.WithHostLimit(ctx, it.limiter, 0), it.client, u, it.sourceType)
			lastStatus, lastBody = status, body
			it.detailFetches++
			if errors.Is(ferr, robots.ErrDisallowed) {
				disallowed++
				it.detailDisallowed++
			}
			if !ok || opp == nil {
				skipped++
				continue
			}
			jobs = append(jobs, *opp)
			structured++
		}
		it.raw = lastBody
		it.status = lastStatus
		if disallowed > 0 {
			util.Log(ctx).WithField("url", it.baseURL).WithField("disallowed", disallowed).
				Warn("sitemapcrawler: robots.txt disallows job pages; skipped")
		}
		if structured > 0 || skipped > 0 {
			util.Log(ctx).
				WithField("structured", structured).
				WithField("skipped_no_jsonld", skipped).
				Debug("sitemapcrawler: structured detail batch")
		}
		// An empty batch is still a page: returning it lets the crawl
		// handler checkpoint, renew its lease and honour the slice budget
		// instead of this call fetching batch after batch on its own.
		it.jobs = jobs
		return true
	}

	it.done = true
	// Every job page the run tried was closed by robots.txt: report it as
	// such (a waiting source), not as an empty but complete pass.
	if it.detailFetches > 0 && it.detailDisallowed == it.detailFetches {
		it.err = fmt.Errorf("sitemapcrawler: %s: every job page: %w", it.baseURL, robots.ErrDisallowed)
	}
	return false
}

// fetchStructuredJob GETs a detail URL and maps the first schema.org
// JobPosting. Returns ok=false when the page has no usable structured data.
func fetchStructuredJob(ctx context.Context, client *httpx.Client, pageURL string, srcType domain.SourceType) (*domain.ExternalOpportunity, []byte, int, bool, error) {
	if client == nil {
		return nil, nil, 0, false, nil
	}
	body, status, err := client.Get(ctx, pageURL, map[string]string{
		"Accept": "text/html,application/xhtml+xml",
	})
	if err != nil {
		return nil, body, status, false, err
	}
	if status != 200 || len(body) == 0 {
		return nil, body, status, false, nil
	}
	postings := schemaorgjsonld.ExtractJobPostings(body)
	if len(postings) == 0 {
		return nil, body, status, false, nil
	}
	opp, mapErr := schemaorgjsonld.MapJobPosting(postings[0])
	if mapErr != nil || opp == nil {
		return nil, body, status, false, nil
	}
	// Identity + apply URL defaults from the page we just fetched.
	opp.Source = srcType
	opp.SourceURL = pageURL
	if strings.TrimSpace(opp.ApplyURL) == "" {
		opp.ApplyURL = pageURL
	}
	if strings.TrimSpace(opp.ExternalID) == "" {
		opp.ExternalID = pageURL
	}
	// Title is required. IssuingEntity is filled by @graph resolution in
	// ExtractJobPostings; when still empty (sparse publishers) use a
	// placeholder so valid JobPostings are not dropped entirely.
	if strings.TrimSpace(opp.Title) == "" {
		return nil, body, status, false, nil
	}
	if strings.TrimSpace(opp.IssuingEntity) == "" {
		opp.IssuingEntity = "Unknown"
	}
	return opp, body, status, true, nil
}

func (it *iterator) Items() []domain.ExternalOpportunity { return it.jobs }
func (it *iterator) RawPayload() []byte                  { return it.raw }
func (it *iterator) HTTPStatus() int                     { return it.status }
func (it *iterator) Err() error                          { return it.err }

// Cursor is the resume point after the most recent batch (nil before the
// sitemap was read).
func (it *iterator) Cursor() json.RawMessage {
	if it.jobURLs == nil {
		return nil
	}
	b, err := json.Marshal(cursor{Pos: it.pos, Last: it.lastDone, Since: it.lastSeenAt})
	if err != nil {
		return nil
	}
	return b
}

// Checkpoint is the resume state the crawl handler persists after each
// batch; nil until the sitemap was read.
func (it *iterator) Checkpoint() *connectors.CheckpointState {
	cur := it.Cursor()
	if cur == nil {
		return nil
	}
	return &connectors.CheckpointState{Cursor: cur, PageIdx: it.pos / max(it.batchSize, 1), LastURL: it.lastDone}
}

var (
	_ connectors.ResumableConnector     = (*Connector)(nil)
	_ connectors.CheckpointableIterator = (*iterator)(nil)
	_ connectors.ExhaustibleIterator    = (*iterator)(nil)
)

// Exhausted reports that the batch just returned was the sitemap's last.
func (it *iterator) Exhausted() bool {
	return it.jobURLs != nil && it.pos >= len(it.jobURLs)
}

// resumePos is where a resumed run continues in the freshly read URL
// list: after the last URL it finished when that URL is still listed,
// else at the saved position (clamped to the list).
func (it *iterator) resumePos() int {
	if it.resume == nil {
		return 0
	}
	if it.resume.Last != "" {
		for i, u := range it.jobURLs {
			if u == it.resume.Last {
				return i + 1
			}
		}
	}
	return min(it.resume.Pos, len(it.jobURLs))
}

// Content returns nil — JobPosting fields are on each item.
func (it *iterator) Content() *content.Extracted { return nil }

// --------------------------------------------------------------------------
// Discovery logic
// --------------------------------------------------------------------------

// discover fetches robots.txt, extracts sitemap URLs, parses all sitemaps
// (including sitemap indexes), and collects job URLs.
func (it *iterator) discover(ctx context.Context) error {
	sitemapURLs, err := it.findSitemapURLs(ctx)
	if err != nil {
		return err
	}
	if len(sitemapURLs) == 0 {
		return nil
	}

	seen := make(map[string]struct{})
	var firstErr error
	it.fetchedSitemaps = 0
	for _, sURL := range sitemapURLs {
		if it.discoveryCut() {
			break
		}
		urls, err := it.parseSitemap(ctx, sURL, 0)
		if err != nil {
			if blocking(err) {
				return fmt.Errorf("sitemapcrawler: %s: %w", sURL, err)
			}
			if firstErr == nil {
				firstErr = err
			}
			util.Log(ctx).WithError(err).WithField("url", sURL).Warn("sitemapcrawler: parse sitemap failed")
			continue
		}
		for _, u := range urls {
			if _, ok := seen[u]; ok {
				continue
			}
			if isJobURL(u) {
				seen[u] = struct{}{}
				it.jobURLs = append(it.jobURLs, u)
				if len(it.jobURLs) >= maxJobURLs {
					it.truncated = true
					return nil
				}
			}
		}
	}
	// No URL at all and a sitemap failed: the board was not read, which
	// is an error (a silent empty pass would look like a complete crawl
	// and move the source's last_seen_at).
	if len(it.jobURLs) == 0 && firstErr != nil {
		return fmt.Errorf("sitemapcrawler: no job URLs read: %w", firstErr)
	}
	return nil
}

// blocking reports whether err closes the whole host (robots.txt, terms):
// discovery stops and the crawl reports it instead of an empty pass.
func blocking(err error) bool {
	return errors.Is(err, robots.ErrDisallowed) || errors.Is(err, robots.ErrUnreachable) ||
		errors.Is(err, crawlpolicy.ErrTermsForbidden)
}

const (
	// maxJobURLs caps one pass's URL list; a pass is resumed by the cursor
	// across slices, and the rest is read on the next pass.
	maxJobURLs = 50000
	// maxSitemapFetches caps the sitemap files one discovery reads.
	maxSitemapFetches = 500
)

// discoveryCut reports whether discovery must stop: the slice deadline
// passed (with some URLs already found, so the slice still makes
// progress) or the sitemap-file cap was reached.
func (it *iterator) discoveryCut() bool {
	if it.fetchedSitemaps >= maxSitemapFetches {
		it.truncated = true
		return true
	}
	if it.pastDeadline() && len(it.jobURLs) > 0 {
		it.truncated = true
		return true
	}
	return false
}

func (it *iterator) pastDeadline() bool {
	return !it.deadline.IsZero() && time.Now().After(it.deadline)
}

// SetDeadline is the crawl slice's deadline (connectors.DeadlineAware):
// discovery of a huge sitemap index stops there with what it found.
func (it *iterator) SetDeadline(t time.Time) { it.deadline = t }

// findSitemapURLs returns sitemap URLs from robots.txt, falling back to
// the conventional /sitemap.xml location.
func (it *iterator) findSitemapURLs(ctx context.Context) ([]string, error) {
	robotsURL := it.baseURL + "/robots.txt"
	if err := it.limiter.Wait(ctx, robotsURL, 0); err != nil {
		return nil, fmt.Errorf("wait for %s: %w", robotsURL, err)
	}
	raw, status, err := it.client.Get(httpx.WithHostLimit(ctx, it.limiter, 0), robotsURL, nil)
	if err != nil && blocking(err) {
		return nil, fmt.Errorf("sitemapcrawler: %w", err)
	}
	if err == nil && status == 200 {
		urls := parseSitemapDirectives(string(raw))
		if len(urls) > 0 {
			return urls, nil
		}
	}

	// Fallback: try the conventional sitemap location.
	return []string{it.baseURL + "/sitemap.xml"}, nil
}

// parseSitemapDirectives extracts Sitemap: URLs from a robots.txt body.
func parseSitemapDirectives(body string) []string {
	var urls []string
	scanner := bufio.NewScanner(strings.NewReader(body))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "sitemap:") {
			u := strings.TrimSpace(line[len("sitemap:"):])
			if u != "" {
				urls = append(urls, u)
			}
		}
	}
	return urls
}

// parseSitemap fetches a sitemap URL and returns all <loc> entries.
// If the response is a sitemapindex, it recursively fetches each sub-sitemap.
func (it *iterator) parseSitemap(ctx context.Context, sitemapURL string, depth int) ([]string, error) {
	if depth > 3 || it.discoveryCut() {
		return nil, nil
	}
	it.fetchedSitemaps++
	if err := it.limiter.Wait(ctx, sitemapURL, 0); err != nil {
		return nil, fmt.Errorf("wait for %s: %w", sitemapURL, err)
	}
	raw, status, err := it.client.Get(httpx.WithHostLimit(ctx, it.limiter, 0), sitemapURL, nil)
	it.raw = raw
	it.status = status
	if err != nil {
		return nil, fmt.Errorf("fetch sitemap %s: %w", sitemapURL, err)
	}
	if status != 200 {
		return nil, fmt.Errorf("sitemap %s returned status %d", sitemapURL, status)
	}
	if raw, err = gunzipSitemap(raw); err != nil {
		return nil, fmt.Errorf("gunzip sitemap %s: %w", sitemapURL, err)
	}

	// Try to parse as sitemapindex first.
	var idx sitemapIndex
	if err := xml.Unmarshal(raw, &idx); err == nil && len(idx.Sitemaps) > 0 {
		var allURLs []string
		for _, sm := range idx.Sitemaps {
			if len(allURLs) > 0 && it.pastDeadline() {
				it.truncated = true
				break
			}
			sub, err := it.parseSitemap(ctx, sm.Loc, depth+1)
			if err != nil {
				if blocking(err) {
					return allURLs, err
				}
				util.Log(ctx).WithError(err).WithField("url", sm.Loc).Warn("sitemapcrawler: sub-sitemap failed")
				continue
			}
			allURLs = append(allURLs, sub...)
		}
		return allURLs, nil
	}

	// Parse as a regular urlset.
	var us urlSet
	if err := xml.Unmarshal(raw, &us); err != nil {
		return nil, fmt.Errorf("unmarshal urlset from %s: %w", sitemapURL, err)
	}

	urls := make([]string, 0, len(us.URLs))
	for _, u := range us.URLs {
		if u.Loc == "" {
			continue
		}
		// Skip entries older than our last crawl (incremental refresh)
		if it.lastSeenAt != nil && u.LastMod != "" {
			if lastMod, err := time.Parse(time.RFC3339, u.LastMod); err == nil {
				if lastMod.Before(*it.lastSeenAt) {
					continue // unchanged since last crawl
				}
			}
			// A date-only lastmod (2026-04-16) means "some time that day":
			// compare it with the start of the last crawl's day, or an entry
			// changed later the same day would be skipped as unchanged.
			if lastMod, err := time.Parse("2006-01-02", u.LastMod); err == nil {
				if lastMod.Before(startOfDay(*it.lastSeenAt)) {
					continue
				}
			}
		}
		urls = append(urls, u.Loc)
	}
	return urls, nil
}

// isJobURL reports whether u looks like a job detail page URL.
func isJobURL(u string) bool {
	lower := strings.ToLower(u)
	for _, pattern := range jobPathPatterns {
		if strings.Contains(lower, pattern) {
			return true
		}
	}
	return false
}

// startOfDay is midnight UTC of t's day.
func startOfDay(t time.Time) time.Time {
	u := t.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC)
}

// maxSitemapBytes bounds a decompressed sitemap (the protocol caps one
// file at 50 MB).
const maxSitemapBytes = 64 * 1024 * 1024

// gunzipSitemap decompresses a .xml.gz sitemap served as a gzip file (not
// as Content-Encoding, which the HTTP client already undoes). Other bodies
// are returned unchanged.
func gunzipSitemap(raw []byte) ([]byte, error) {
	if len(raw) < 2 || raw[0] != 0x1f || raw[1] != 0x8b {
		return raw, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer func() { _ = zr.Close() }()
	return io.ReadAll(io.LimitReader(zr, maxSitemapBytes))
}
