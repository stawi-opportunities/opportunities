// Package sitemapcrawler provides a connector that discovers job URLs from
// XML sitemaps and extracts structured JobPostings from each detail page
// (schema.org JSON-LD). It does NOT emit URL-only AI stubs.
package sitemapcrawler

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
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
//
// The board is read leaf sitemap by leaf sitemap: the index files are
// listed first (robots.txt Sitemap: lines, sitemap indexes), then each
// Next reads at most one leaf urlset and fetches one batch of its job
// pages. Every slice therefore does bounded work and checkpoints often, and
// a later slice resumes at the leaf and position it stopped at, so the tail
// of a large index is reached over successive slices.
//
// Entries whose lastmod is before source.LastSeenAt are skipped
// (incremental refresh); such a pass is not complete for reconcile.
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

// cursor is the resume state persisted between crawl slices.
type cursor struct {
	// Leaf is the index of the leaf sitemap being read; Pos the position
	// in its (filtered) URL list, Last the last URL finished there (the
	// list is re-read each slice and may have shifted).
	Leaf int `json:"leaf,omitempty"`
	// Parents is the chain of nested sitemap indexes (outermost first)
	// expanded to reach LeafURL; a resumed slice re-expands it.
	Parents []string `json:"parents,omitempty"`
	// LeafURL is the leaf being read: a later slice finds it by URL in
	// the re-read index (Leaf is only a fallback hint).
	LeafURL string `json:"leaf_url,omitempty"`
	Pos     int    `json:"pos"`
	Last    string `json:"last,omitempty"`
	// Prefix fingerprints, level by level along Parents, the entries
	// listed before LeafURL; Ahead holds a short hash of each of them
	// (AheadN entries, omitted above maxAhead). A resumed slice checks the
	// entries now listed ahead of LeafURL against them: one it has not
	// seen there was inserted or moved ahead of the cursor and would be
	// skipped silently, so it truncates the pass. An entry that left the
	// prefix was read already and changes nothing.
	Prefix string   `json:"prefix,omitempty"`
	Ahead  []string `json:"ahead,omitempty"`
	AheadN int      `json:"ahead_n,omitempty"`
	// AheadExpanded: an entry ahead of LeafURL is a nested index this run
	// expanded in an earlier slice. A resumed slice re-expands only the
	// chain to LeafURL, so a change inside that index (a child inserted
	// or moved there) cannot be seen: the pass is truncated.
	AheadExpanded bool `json:"ahead_expanded,omitempty"`
	// Since is the lastmod cutoff the run started with: every slice of the
	// run filters the sitemap the same way.
	Since *time.Time `json:"since,omitempty"`
	// Trunc carries why an earlier slice of the run did not observe the
	// whole board; Filtered that the lastmod cutoff skipped entries.
	Trunc    string `json:"trunc,omitempty"`
	Filtered bool   `json:"filtered,omitempty"`
	// Seen counts job URLs the run read so far; Failed that a leaf failed.
	Seen   int  `json:"seen,omitempty"`
	Failed bool `json:"failed,omitempty"`
}

// Truncation reasons (connectors.Completeness).
const (
	TruncatedSitemapFetch = "sitemap_fetch"
	TruncatedDetailFetch  = "detail_fetch"
	TruncatedSitemapCap   = "sitemap_cap"
	// TruncatedSitemapChanged: the leaf a resumed run was reading is no
	// longer in the index.
	TruncatedSitemapChanged = "sitemap_changed"
)

// CrawlResume continues a run from the checkpoint of an earlier slice. A
// nil or unreadable checkpoint starts from the top, as Crawl does.
func (c *Connector) CrawlResume(ctx context.Context, source domain.Source, cp *connectors.CheckpointState) connectors.CrawlIterator {
	it, _ := c.Crawl(ctx, source).(*iterator)
	if cp == nil || len(cp.Cursor) == 0 {
		return it
	}
	var cur cursor
	if err := json.Unmarshal(cp.Cursor, &cur); err != nil || cur.Pos < 0 || cur.Leaf < 0 {
		return it
	}
	it.resume = &cur
	it.leaf = cur.Leaf
	it.trunc, it.filtered, it.seen, it.leafFailed = cur.Trunc, cur.Filtered, cur.Seen, cur.Failed
	// The run's own cutoff, not the source's current LastSeenAt.
	it.lastSeenAt = cur.Since
	return it
}

// --------------------------------------------------------------------------
// Iterator
// --------------------------------------------------------------------------

type iterator struct {
	client     *httpx.Client
	limiter    *httpx.HostLimiter
	sourceType domain.SourceType
	baseURL    string
	batchSize  int
	lastSeenAt *time.Time // skip sitemap entries older than this
	resume     *cursor    // set by CrawlResume

	leaves []string // leaf sitemap URLs, listed once per slice
	listed bool
	leaf   int      // current leaf
	urls   []string // job URLs of the current leaf (nil: not read yet)
	pos    int      // position in urls
	last   string   // last URL finished
	// parentOf maps a leaf expanded from a nested index to that index;
	// kidsOf the reverse, in index order. top is the leaf list as the
	// roots gave it, before any nested index was expanded.
	parentOf map[string]string
	kidsOf   map[string][]string
	top      []string
	// leafCache holds a root urlset already fetched while listing.
	leafCache map[string][]byte

	trunc      string // first truncation reason of the run
	filtered   bool   // the lastmod cutoff skipped entries
	seen       int    // job URLs read by the run
	leafFailed bool   // a leaf sitemap could not be read

	// detailFetches / detailDisallowed count this slice's job-page fetches
	// and how many robots.txt refused.
	detailFetches, detailDisallowed int

	raw    []byte
	status int
	err    error
	done   bool
	jobs   []domain.ExternalOpportunity
}

const (
	// maxLeaves caps the leaf sitemaps one pass reads.
	maxLeaves = 2000
)

func (it *iterator) markTruncated(reason string) {
	if it.trunc == "" {
		it.trunc = reason
	}
}

// Next reads (at most) one leaf sitemap and fetches one batch of its job
// pages. An empty batch is still returned as a page so the crawl handler
// checkpoints, renews its lease and honours the slice budget.
func (it *iterator) Next(ctx context.Context) bool {
	if it.err != nil || it.done {
		it.jobs = nil
		return false
	}
	if !it.listed {
		if err := it.listLeaves(ctx); err != nil {
			it.err = err
			return false
		}
		it.listed = true
		it.top = slices.Clone(it.leaves)
		it.relocate(ctx)
	}
	for it.urls == nil || it.pos >= len(it.urls) {
		if it.urls != nil { // current leaf finished
			it.leaf++
			it.urls, it.pos = nil, 0
		}
		if it.leaf >= len(it.leaves) {
			return it.finish()
		}
		urls, err := it.readLeaf(ctx, it.leaves[it.leaf])
		if err != nil {
			// robots.txt that cannot be read closes the whole host. A leaf
			// that robots.txt or terms close is one part of the board:
			// skipped, and the pass is truncated (not the board closed).
			// A host rate-limiting the crawler (HTTP 429, robots.txt
			// included) ends the slice for a back-off: the leaf is read
			// when the run resumes, not skipped.
			if errors.Is(err, robots.ErrUnreachable) || errors.Is(err, crawlpolicy.ErrRateLimited) {
				it.err = fmt.Errorf("sitemapcrawler: %s: %w", it.leaves[it.leaf], err)
				return false
			}
			it.leafFailed = true
			it.markTruncated(TruncatedSitemapFetch)
			util.Log(ctx).WithError(err).WithField("url", it.leaves[it.leaf]).Warn("sitemapcrawler: leaf sitemap failed")
			urls = []string{}
		}
		it.urls = urls
		it.pos = it.resumePos(urls)
		it.seen += len(urls) - it.pos
	}

	start, prevLast := it.pos, it.last
	end := min(it.pos+it.batchSize, len(it.urls))
	batch := it.urls[it.pos:end]
	it.pos = end
	it.last = batch[len(batch)-1]

	jobs := make([]domain.ExternalOpportunity, 0, len(batch))
	disallowed := 0
	for _, u := range batch {
		if err := it.limiter.Wait(ctx, u, 0); err != nil {
			it.err = err
			return false
		}
		opp, body, status, ok, ferr := fetchStructuredJob(httpx.WithHostLimit(ctx, it.limiter, 0), it.client, u, it.sourceType)
		it.raw, it.status = body, status
		it.detailFetches++
		if errors.Is(ferr, crawlpolicy.ErrRateLimited) {
			// Rate-limited: stop so the run resumes at this batch after its
			// back-off (the batch's earlier pages are read again).
			it.pos, it.last = start, prevLast
			it.err = fmt.Errorf("sitemapcrawler: %s: %w", u, ferr)
			return false
		}
		switch {
		case errors.Is(ferr, robots.ErrDisallowed):
			disallowed++
			it.detailDisallowed++
			it.markTruncated(TruncatedDetailFetch)
		case ferr != nil:
			it.markTruncated(TruncatedDetailFetch)
		case !ok && !detailGone(status):
			// A 401/403/429/5xx, or a 200 without a usable JobPosting,
			// says nothing about whether the posting is still live: the
			// pass cannot claim it saw the full board.
			it.markTruncated(TruncatedDetailFetch)
		}
		if ok && opp != nil {
			jobs = append(jobs, *opp)
		}
	}
	if disallowed > 0 {
		util.Log(ctx).WithField("url", it.baseURL).WithField("disallowed", disallowed).
			Warn("sitemapcrawler: robots.txt disallows job pages; skipped")
	}
	it.jobs = jobs
	if it.leaf >= len(it.leaves)-1 && it.pos >= len(it.urls) {
		// The pass's last batch: settle the outcome now, since the crawl
		// handler completes the run without another Next.
		it.end()
	}
	return true
}

// finish ends the pass with no batch to return.
func (it *iterator) finish() bool {
	it.end()
	it.jobs = nil
	return false
}

// end marks the pass over and reports an unread board as an error rather
// than an empty, apparently complete pass.
func (it *iterator) end() {
	it.done = true
	switch {
	case it.detailFetches > 0 && it.detailDisallowed == it.detailFetches:
		// Every job page tried was closed by robots.txt: a waiting source.
		it.err = fmt.Errorf("sitemapcrawler: %s: every job page: %w", it.baseURL, robots.ErrDisallowed)
	case it.seen == 0 && it.leafFailed:
		it.err = fmt.Errorf("sitemapcrawler: %s: no job URLs read: a sitemap could not be fetched", it.baseURL)
	}
}

// relocate finds a resumed run's leaf in the freshly listed index by URL.
// When the leaf has gone from the index, the pass continues at the saved
// position but is truncated: what it would have read there is unknown.
func (it *iterator) relocate(ctx context.Context) {
	r := it.resume
	if r == nil || r.LeafURL == "" {
		return
	}
	// A leaf below nested indexes: re-expand the chain that led to it.
	for _, parent := range r.Parents {
		i := slices.Index(it.leaves, parent)
		if i < 0 {
			break
		}
		raw, err := it.fetchSitemap(ctx, parent)
		var idx sitemapIndex
		if err != nil || xml.Unmarshal(raw, &idx) != nil || len(idx.Sitemaps) == 0 {
			break
		}
		it.leaf = i
		it.expand(idx)
		// The index itself has no URLs: drop it so it is not read again.
		it.leaves = slices.Delete(it.leaves, i, i+1)
	}
	if i := slices.Index(it.leaves, r.LeafURL); i >= 0 {
		it.leaf, r.Leaf = i, i
		// A leaf inserted or moved ahead of the cursor is never read by
		// this pass. A cursor saved before prefixes existed cannot rule
		// that out either.
		if !it.prefixUnchanged(r) {
			it.markTruncated(TruncatedSitemapChanged)
		}
		return
	}
	it.markTruncated(TruncatedSitemapChanged)
	it.leaf = min(r.Leaf, len(it.leaves))
	it.resume = nil // the saved position belonged to the vanished leaf
}

// resumePos is where a resumed run continues in a leaf it was reading:
// after the last URL it finished when still listed, else at the saved
// position (clamped). Only the leaf the cursor names resumes mid-way.
func (it *iterator) resumePos(urls []string) int {
	r := it.resume
	if r == nil || r.Leaf != it.leaf {
		return 0
	}
	it.resume = nil
	if r.Last != "" {
		for i, u := range urls {
			if u == r.Last {
				return i + 1
			}
		}
		// The last URL finished is gone from the leaf: the position may
		// skip or repeat URLs.
		it.markTruncated(TruncatedSitemapChanged)
	}
	return min(r.Pos, len(urls))
}

// listLeaves reads robots.txt and the root sitemaps to list the leaf
// sitemaps, in order. Only the roots are fetched here: the children of a
// root index are taken as leaves (a child that turns out to be an index
// itself is expanded when it is read, see readLeaf). Only robots.txt (when
// it cannot be read) and the roots can close the host: the crawl ends when
// every root is disallowed or forbidden; a closed root among others, or
// anything below a root, is skipped and truncates the pass.
func (it *iterator) listLeaves(ctx context.Context) error {
	roots, err := it.findSitemapURLs(ctx)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	var closedErr error
	closedRoots := 0
	for _, r := range roots {
		if seen[r] {
			continue
		}
		seen[r] = true
		raw, err := it.fetchSitemap(ctx, r)
		if err != nil {
			if errors.Is(err, robots.ErrUnreachable) || errors.Is(err, crawlpolicy.ErrRateLimited) {
				return fmt.Errorf("sitemapcrawler: %w", err)
			}
			if blocking(err) {
				// One closed root among several is skipped: the host is
				// closed only when every root is.
				closedRoots++
				if closedErr == nil {
					closedErr = err
				}
				it.markTruncated(TruncatedSitemapFetch)
				continue
			}
			it.leafFailed = true
			it.markTruncated(TruncatedSitemapFetch)
			util.Log(ctx).WithError(err).WithField("url", r).Warn("sitemapcrawler: root sitemap failed")
			continue
		}
		var idx sitemapIndex
		if xml.Unmarshal(raw, &idx) == nil && len(idx.Sitemaps) > 0 {
			for _, sm := range idx.Sitemaps {
				loc := strings.TrimSpace(sm.Loc)
				if loc == "" || seen[loc] {
					continue
				}
				if len(it.leaves) >= maxLeaves {
					it.markTruncated(TruncatedSitemapCap)
					break
				}
				seen[loc] = true
				it.leaves = append(it.leaves, loc)
			}
			continue
		}
		it.leaves = append(it.leaves, r)
		if it.leafCache == nil {
			it.leafCache = map[string][]byte{}
		}
		it.leafCache[r] = raw
	}
	if closedRoots > 0 && closedRoots == len(seen) {
		return fmt.Errorf("sitemapcrawler: every root sitemap: %w", closedErr)
	}
	return nil
}

// fetchSitemap GETs one sitemap file, paced, gunzipping .xml.gz bodies.
func (it *iterator) fetchSitemap(ctx context.Context, u string) ([]byte, error) {
	if err := it.limiter.Wait(ctx, u, 0); err != nil {
		return nil, fmt.Errorf("wait for %s: %w", u, err)
	}
	raw, status, err := it.client.Get(httpx.WithHostLimit(ctx, it.limiter, 0), u, nil)
	it.raw, it.status = raw, status
	if err != nil {
		return nil, fmt.Errorf("fetch sitemap %s: %w", u, err)
	}
	if status != 200 {
		return nil, fmt.Errorf("sitemap %s returned status %d", u, status)
	}
	if raw, err = gunzipSitemap(raw); err != nil {
		return nil, fmt.Errorf("gunzip sitemap %s: %w", u, err)
	}
	return raw, nil
}

// readLeaf returns the job URLs of one leaf urlset, after the lastmod
// cutoff. A leaf that is itself a sitemap index has its children inserted
// after it (and no URLs of its own).
func (it *iterator) readLeaf(ctx context.Context, u string) ([]string, error) {
	raw, ok := it.leafCache[u]
	if !ok {
		var err error
		if raw, err = it.fetchSitemap(ctx, u); err != nil {
			return nil, err
		}
	}
	var idx sitemapIndex
	if xml.Unmarshal(raw, &idx) == nil && len(idx.Sitemaps) > 0 {
		it.expand(idx)
		return []string{}, nil
	}
	var us urlSet
	if err := xml.Unmarshal(raw, &us); err != nil {
		return nil, fmt.Errorf("unmarshal urlset from %s: %w", u, err)
	}
	out := make([]string, 0, len(us.URLs))
	dup := map[string]bool{}
	for _, e := range us.URLs {
		loc := strings.TrimSpace(e.Loc)
		if loc == "" || dup[loc] || !isJobURL(loc) {
			continue
		}
		if it.unchanged(e.LastMod) {
			it.filtered = true
			continue
		}
		dup[loc] = true
		out = append(out, loc)
	}
	return out, nil
}

// expand inserts a nested index's children after the current leaf.
func (it *iterator) expand(idx sitemapIndex) {
	known := map[string]bool{}
	for _, l := range it.leaves {
		known[l] = true
	}
	var kids []string
	for _, sm := range idx.Sitemaps {
		loc := strings.TrimSpace(sm.Loc)
		if loc != "" && !known[loc] && len(it.leaves)+len(kids) < maxLeaves {
			known[loc] = true
			kids = append(kids, loc)
		}
	}
	if len(it.leaves)+len(kids) >= maxLeaves {
		it.markTruncated(TruncatedSitemapCap)
	}
	if it.parentOf == nil {
		it.parentOf, it.kidsOf = map[string]string{}, map[string][]string{}
	}
	it.kidsOf[it.leaves[it.leaf]] = slices.Clone(kids)
	for _, k := range kids {
		it.parentOf[k] = it.leaves[it.leaf]
	}
	rest := append(kids, it.leaves[it.leaf+1:]...)
	it.leaves = append(it.leaves[:it.leaf+1], rest...)
}

// parentChain is the nested index chain (outermost first) that was
// expanded to reach leaf; empty for a leaf listed by a root.
func (it *iterator) parentChain(leaf string) []string {
	var chain []string
	for p, ok := it.parentOf[leaf]; ok && len(chain) < 8; p, ok = it.parentOf[p] {
		chain = append([]string{p}, chain...)
	}
	return chain
}

// maxAhead caps the per-entry hashes a cursor carries; a longer prefix is
// checked by its fingerprint alone.
const maxAhead = 512

// prefix lists what was listed ahead of leaf: at each level of its parent
// chain (the roots' list, then each nested index's children), the entries
// before the next link, and fingerprints them. Expanding an earlier
// sibling index changes neither, so a resumed slice that re-expands only
// the chain computes the same values when the index is unchanged. ok is
// false when leaf cannot be traced to the roots' list.
func (it *iterator) prefix(leaf string) (ahead []string, sum string, ok bool) {
	h := sha256.New()
	list := it.top
	for _, node := range append(it.parentChain(leaf), leaf) {
		i := slices.Index(list, node)
		if i < 0 {
			return nil, "", false
		}
		for _, u := range list[:i] {
			ahead = append(ahead, u)
			_, _ = io.WriteString(h, u)
			_, _ = h.Write([]byte{'\n'})
		}
		_, _ = h.Write([]byte{0})
		list = it.kidsOf[node]
	}
	return ahead, hex.EncodeToString(h.Sum(nil)[:16]), true
}

// shortHash is the per-entry hash a cursor keeps for the prefix check.
func shortHash(u string) string {
	sum := sha256.Sum256([]byte(u))
	return hex.EncodeToString(sum[:6])
}

// prefixUnchanged reports whether nothing new is listed ahead of the
// resumed leaf: every entry ahead of it now was ahead of it when the
// cursor was saved, so this pass read it already.
func (it *iterator) prefixUnchanged(r *cursor) bool {
	ahead, sum, ok := it.prefix(r.LeafURL)
	switch {
	case !ok || r.Prefix == "":
		return false // untraceable, or a cursor saved without a prefix
	case r.AheadExpanded:
		return false // a nested index ahead was not re-read
	case sum == r.Prefix:
		return true
	case r.AheadN > maxAhead || len(r.Ahead) != r.AheadN:
		return false // too long to check entry by entry
	}
	read := make(map[string]bool, len(r.Ahead))
	for _, h := range r.Ahead {
		read[h] = true
	}
	for _, u := range ahead {
		if !read[shortHash(u)] {
			return false
		}
	}
	return true
}

// unchanged reports whether a lastmod is before the run's cutoff. A
// date-only lastmod (2026-04-16) means "some time that day": it compares
// with the start of the cutoff's day.
func (it *iterator) unchanged(lastMod string) bool {
	if it.lastSeenAt == nil || lastMod == "" {
		return false
	}
	if t, err := time.Parse(time.RFC3339, lastMod); err == nil {
		return t.Before(*it.lastSeenAt)
	}
	if t, err := time.Parse("2006-01-02", lastMod); err == nil {
		return t.Before(startOfDay(*it.lastSeenAt))
	}
	return false
}

// detailGone reports whether a detail status proves the posting was taken
// down (404/410). Every other unproductive outcome leaves the pass
// truncated so reconcile never closes listings on a partial view.
func detailGone(status int) bool {
	return status == http.StatusNotFound || status == http.StatusGone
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

// Content returns nil — JobPosting fields are on each item.
func (it *iterator) Content() *content.Extracted { return nil }

// Cursor is the resume point after the most recent batch (nil before the
// sitemaps were listed).
func (it *iterator) Cursor() json.RawMessage {
	if !it.listed {
		return nil
	}
	leafURL := ""
	if it.leaf < len(it.leaves) {
		leafURL = it.leaves[it.leaf]
	}
	cur := cursor{
		Leaf: it.leaf, LeafURL: leafURL, Parents: it.parentChain(leafURL),
		Pos: it.pos, Last: it.last, Since: it.lastSeenAt,
		Trunc: it.trunc, Filtered: it.filtered, Seen: it.seen, Failed: it.leafFailed,
	}
	if ahead, sum, ok := it.prefix(leafURL); ok {
		cur.Prefix, cur.AheadN = sum, len(ahead)
		for _, u := range ahead {
			if _, expanded := it.kidsOf[u]; expanded {
				cur.AheadExpanded = true
				break
			}
		}
		if len(ahead) <= maxAhead {
			cur.Ahead = make([]string, len(ahead))
			for i, u := range ahead {
				cur.Ahead[i] = shortHash(u)
			}
		}
	}
	b, err := json.Marshal(cur)
	if err != nil {
		return nil
	}
	return b
}

// Checkpoint is the resume state the crawl handler persists after each
// batch; nil until the sitemaps were listed.
func (it *iterator) Checkpoint() *connectors.CheckpointState {
	cur := it.Cursor()
	if cur == nil {
		return nil
	}
	return &connectors.CheckpointState{Cursor: cur, PageIdx: it.leaf, LastURL: it.last}
}

// Exhausted reports that the batch just returned was the pass's last.
func (it *iterator) Exhausted() bool {
	return it.done && it.err == nil
}

// Completeness reports whether the run observed the whole board: it
// reached the end with no truncation and no lastmod filtering (an
// incremental pass did not look at unchanged listings, so it must not
// drive takedowns). connectors.Incremental names a pass whose only gap is
// the lastmod cutoff.
func (it *iterator) Completeness() (bool, string) {
	switch {
	case !it.done || it.err != nil:
		return false, connectors.NotReported
	case it.trunc != "":
		return false, it.trunc
	case it.filtered:
		return false, connectors.Incremental
	}
	return true, ""
}

// Filtered reports whether the run skipped entries unchanged since the
// last crawl (connectors.IncrementalReporter).
func (it *iterator) Filtered() bool { return it.filtered }

var (
	_ connectors.IncrementalReporter    = (*iterator)(nil)
	_ connectors.ResumableConnector     = (*Connector)(nil)
	_ connectors.CheckpointableIterator = (*iterator)(nil)
	_ connectors.ExhaustibleIterator    = (*iterator)(nil)
	_ connectors.CompletenessReporter   = (*iterator)(nil)
)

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
		if urls := parseSitemapDirectives(string(raw)); len(urls) > 0 {
			return urls, nil
		}
	}
	return []string{it.baseURL + "/sitemap.xml"}, nil
}

// blocking reports whether err closes the whole host (robots.txt, terms):
// the crawl reports it instead of an empty pass.
func blocking(err error) bool {
	return errors.Is(err, robots.ErrDisallowed) || errors.Is(err, robots.ErrUnreachable) ||
		errors.Is(err, crawlpolicy.ErrTermsForbidden)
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
