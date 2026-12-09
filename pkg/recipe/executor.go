package recipe

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PaesslerAG/jsonpath"
	"github.com/PuerkitoBio/goquery"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// Page caps. A recipe without max_pages crawls up to DefaultMaxPages; no
// recipe crawls more than MaxPagesCeiling pages in one pass. Reaching either
// cap with pages left marks the crawl truncated.
const (
	DefaultMaxPages = 200
	MaxPagesCeiling = 2000
)

// Truncation reasons: why a crawl did not observe the whole board. The empty
// reason means complete (pagination ended naturally, nothing was skipped).
const (
	TruncatedMaxPages     = "max_pages"
	TruncatedTenantFailed = "tenant_failed"
	// TruncatedTenantsChanged: the tenant list changed between slices of a
	// multi-tenant crawl.
	TruncatedTenantsChanged = "tenants_changed"
	TruncatedDetailFetch    = "detail_fetch_failed"
	TruncatedCrossHostNext  = "cross_host_next"
	TruncatedNextURL        = "next_url_invalid"
	TruncatedUnpaginated    = "unpaginated_listing"
	TruncatedSitemapFetch   = "sitemap_fetch_failed"
	// TruncatedPageClosed: a page after the first is closed to the crawler
	// by robots.txt or the site's terms; the pass stops there.
	TruncatedPageClosed = "page_closed"
	// TruncatedSitemapChanged: a resumed sitemap pass could not find the
	// last URL it finished and fell back to a position.
	TruncatedSitemapChanged = "sitemap_changed"
	// TruncatedAmbiguousEnd: the crawl stopped on an empty page past the
	// first, or on a repeat of the previous page; a block or challenge page
	// looks the same, so the pass is not vouched for as complete.
	TruncatedAmbiguousEnd = "ambiguous_end"
	// TruncatedFeedWindow: the listing endpoint returns a window of the
	// newest postings, not the whole board (list.window, or a known
	// window feed).
	TruncatedFeedWindow = "feed_window"
	// TruncatedResponseErrors: a complete_response endpoint answered with
	// errors beside its data (a GraphQL "errors" list), so the records it
	// gave may be partial.
	TruncatedResponseErrors = "response_errors"
	// TruncatedInlineUnusable: a listing row (list.inline_items) gave no
	// listing, and having no page of its own it cannot be reported for
	// the reconcile to match, so the pass does not vouch for the board.
	TruncatedInlineUnusable = "inline_item_unusable"
	// TruncatedDetailUnusable is no longer set by the executor: a detail
	// page that answered 2xx but yielded no usable listing is reported by
	// UnusablePages instead, and the crawl records it for the reconcile.
	// Kept for crawl runs recorded with it.
	TruncatedDetailUnusable = "detail_unusable"
)

// ErrRateLimited is returned when a page answered 429 after the HTTP client's
// own retries: the slice ends with an error and the run is retried later from
// this page, instead of the crawl ending as if the board were done.
// It wraps crawlpolicy.ErrRateLimited, so the crawl backs off rather than
// failing.
var ErrRateLimited = fmt.Errorf("recipe: rate limited: %w", crawlpolicy.ErrRateLimited)

// ErrAuthorizationPending is an api page refused because the key or appname
// the recipe sends is not (yet) authorised: a 401, or a 403 whose body says
// so (authorizationPending). It is a state of the source, not a fault of
// the recipe; the crawler rechecks later. Any other 403 (a WAF or block
// page) is an ordinary failure.
var ErrAuthorizationPending = errors.New("recipe: api authorisation pending")

// authorizationMarkers are phrases API providers use in a 403 body when the
// credential is the problem. ReliefWeb answers an unapproved appname with
// "You are not using an approved appname".
var authorizationMarkers = []string{
	"approved appname", "appname", "api key", "api_key", "apikey", "access key",
	"invalid key", "invalid token", "access token",
}

// authorizationPending reports whether an api response refuses the
// recipe's credential (see ErrAuthorizationPending).
func authorizationPending(status int, body []byte) bool {
	switch status {
	case http.StatusUnauthorized:
		return true
	case http.StatusForbidden:
		b := strings.ToLower(string(body[:min(len(body), 4096)]))
		for _, m := range authorizationMarkers {
			if strings.Contains(b, m) {
				return true
			}
		}
	}
	return false
}

// effectiveMaxPages applies the default and the safety ceiling to a
// recipe's max_pages.
func effectiveMaxPages(p Pagination) int {
	n := p.MaxPages
	if n <= 0 {
		n = DefaultMaxPages
	}
	return min(n, MaxPagesCeiling)
}

// pageFingerprint identifies a page by the records (or detail URLs) on it, so
// an endpoint that ignores the page parameter is detected on its first repeat.
// tenantsFingerprint identifies a multi-tenant recipe's tenant list.
func tenantsFingerprint(tenants []string) string {
	return pageFingerprint(append([]string{"tenants"}, tenants...))
}

func pageFingerprint(keys []string) string {
	if len(keys) == 0 {
		return ""
	}
	h := sha256.New()
	for _, k := range keys {
		h.Write([]byte(k))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func itemsFingerprint(items []domain.ExternalOpportunity) string {
	keys := make([]string, 0, len(items))
	for _, it := range items {
		keys = append(keys, it.ExternalID+"|"+it.ApplyURL+"|"+it.Title)
	}
	return pageFingerprint(keys)
}

// Executor runs a recipe deterministically — no LLM. It is constructed per
// source with that source's active recipe and a Fetcher for HTTP.
type Executor struct {
	recipe  *Recipe
	fetcher Fetcher

	// sitemap list-mode caches the enumerated job URLs so the sitemap
	// (and its index) is fetched once per crawl, not once per page.
	sitemapURLs   []string
	sitemapLoaded bool

	// limiter spaces requests per host; deadline is the slice's end.
	limiter  *HostLimiter
	deadline time.Time

	// truncated is the first reason this crawl stopped short of the whole
	// board ("" while complete). Seeded from the resume state, so a skip in
	// an earlier slice carries through to the run's end.
	truncated string

	// unusable lists the detail pages of the page just returned that
	// answered 2xx but gave nothing usable (UnusablePages).
	unusable []connectors.UnusablePage
	// detailRE is the compiled list.detail_pattern (nil: none set).
	detailRE      *regexp.Regexp
	detailREReady bool
	// exclude is the compiled list.exclude_records.
	exclude      []recordExclusion
	excludeReady bool
	// pageRecords is how many records the last api page held before
	// list.exclude_records: a page whose records were all excluded is
	// not the end of the board.
	pageRecords int
}

// recordExclusion is one list.exclude_records rule: a record whose value
// at path matches re is not a listing.
type recordExclusion struct {
	path string
	re   *regexp.Regexp
}

// excluded reports whether an api record matches one of the recipe's
// list.exclude_records rules.
func (e *Executor) excluded(rec map[string]any) bool {
	if !e.excludeReady {
		e.excludeReady = true
		for path, expr := range e.recipe.List.ExcludeRecords {
			if re, err := regexp.Compile(expr); err == nil { // Validate rejects a bad pattern
				e.exclude = append(e.exclude, recordExclusion{path: path, re: re})
			}
		}
	}
	for _, x := range e.exclude {
		if v := jsonPathScalar(x.path, rec); v != "" && x.re.MatchString(v) {
			return true
		}
	}
	return false
}

// UnusablePages names the detail pages of the page Page just returned that
// answered 2xx but gave nothing usable (a challenge page, a layout the
// recipe no longer matches). They are not a reason to truncate the pass:
// the crawl records every one, and the reconcile keeps a held listing it
// matches. A page is marked NotDetail only when the recipe sets
// list.detail_pattern and the URL does not match it.
func (e *Executor) UnusablePages() []connectors.UnusablePage { return e.unusable }

// noteUnusable reports a 2xx detail page that gave nothing usable.
func (e *Executor) noteUnusable(pageURL string) {
	telemetry.RecordCrawlSilentLoss("detail_unusable")
	e.unusable = append(e.unusable, connectors.UnusablePage{URL: pageURL, NotDetail: e.notDetail(pageURL)})
}

// notDetail reports whether the recipe's explicit list.detail_pattern
// rules pageURL out as a job-detail page. Without a pattern nothing is
// ruled out: a detail URL may carry a query (/jobs?id=123) or tracking
// parameters, so no shape is guessed.
func (e *Executor) notDetail(pageURL string) bool {
	if !e.detailREReady {
		e.detailREReady = true
		if p := e.recipe.List.DetailPattern; p != "" {
			e.detailRE, _ = regexp.Compile(p) // Validate rejects a bad pattern
		}
	}
	return e.detailRE != nil && !e.detailRE.MatchString(pageURL)
}

// Truncation reports why the crawl so far did not observe the whole board,
// or "" when it is complete. Meaningful once the last page reported done.
func (e *Executor) Truncation() string { return e.truncated }

func (e *Executor) markTruncated(reason string) {
	if e.truncated == "" {
		e.truncated = reason
		telemetry.RecordCrawlSilentLoss("truncated_" + reason)
	}
}

// NewExecutor builds an Executor for a recipe + fetcher.
func NewExecutor(r *Recipe, f Fetcher, opts ...Option) *Executor {
	e := &Executor{recipe: r, fetcher: f}
	for _, o := range opts {
		o(e)
	}
	if e.limiter == nil {
		// No shared limiter: still honour the recipe's own delay_ms.
		e.limiter = NewHostLimiter(0)
	}
	return e
}

// fetch GETs url, applying the recipe's custom list.headers when the fetcher
// supports them (HeaderedFetcher). Used for every list + detail fetch so an
// API or site that gates on an auth/JWT/app-id header (e.g. ethiojobs'
// x-custom-header) works through the recipe. Falls back to plain Get.
//
// Every fetch first waits on the per-host limiter (politeness).
func (e *Executor) fetch(ctx context.Context, url string) ([]byte, int, error) {
	iv := minInterval(e.recipe.List.Pagination, 0)
	if err := e.limiter.Wait(ctx, url, iv); err != nil {
		return nil, 0, err
	}
	// The HTTP client's retries of this request wait on the limiter too.
	ctx = httpx.WithHostLimit(ctx, e.limiter, iv)
	if h := e.recipe.List.Headers; len(h) > 0 {
		if hf, ok := e.fetcher.(HeaderedFetcher); ok {
			return hf.GetH(ctx, url, h)
		}
	}
	return e.fetcher.Get(ctx, url)
}

// fetchAPI reads one api listing page: a GET, or a POST of body when the
// recipe sets list.body. Paced like every other fetch.
func (e *Executor) fetchAPI(ctx context.Context, url string, body []byte) ([]byte, int, error) {
	if body == nil {
		return e.fetch(ctx, url)
	}
	pf, ok := e.fetcher.(PostFetcher)
	if !ok {
		return nil, 0, fmt.Errorf("recipe: list.body needs a fetcher that can POST (%T cannot)", e.fetcher)
	}
	iv := minInterval(e.recipe.List.Pagination, 0)
	if err := e.limiter.Wait(ctx, url, iv); err != nil {
		return nil, 0, err
	}
	ctx = httpx.WithHostLimit(ctx, e.limiter, iv)
	headers := map[string]string{"Content-Type": "application/json"}
	for k, v := range e.recipe.List.Headers {
		if strings.EqualFold(k, "Content-Type") {
			delete(headers, "Content-Type") // the recipe's own spelling wins
		}
		headers[k] = v
	}
	return pf.PostH(ctx, url, body, headers)
}

// apiBody is the POST body for api page, or nil when the listing is read
// by GET (no list.body).
func (e *Executor) apiBody(page int) []byte {
	if e.recipe.List.Body == "" {
		return nil
	}
	if e.recipe.List.Pagination.Mode != "page_param" {
		return []byte(e.recipe.List.Body)
	}
	return []byte(strings.ReplaceAll(e.recipe.List.Body, bodyPagePlaceholder, pageValue(e.recipe.List.Pagination, page)))
}

// apiPage fetches one api-mode page from pageURL, parses the records under
// List.ItemsPath, and builds an opportunity per record. It returns the page's
// items, the raw body, the HTTP status, the root JSON (for cursor pagination),
// and any error.
func (e *Executor) apiPage(ctx context.Context, src domain.Source, pageURL, tenant string, body []byte) (items []domain.ExternalOpportunity, raw []byte, status int, root any, err error) {
	e.pageRecords = 0
	raw, status, err = e.fetchAPI(ctx, pageURL, body)
	if errors.Is(err, httpx.ErrCredentialMissing) {
		// The recipe names an API key the crawler is not configured with
		// (nothing was requested): the source waits for it like a key the
		// provider has not approved yet.
		return nil, raw, status, nil, fmt.Errorf("%w: %w", ErrAuthorizationPending, err)
	}
	if err != nil {
		return nil, raw, status, nil, err
	}
	if authorizationPending(status, raw) {
		return nil, raw, status, nil, fmt.Errorf("%w: api page %s returned status %d", ErrAuthorizationPending, pageURL, status)
	}
	if status < 200 || status >= 300 {
		return nil, raw, status, nil, fmt.Errorf("api page %s returned status %d", pageURL, status)
	}
	doc, err := decodePayload(e.recipe.List.Encoding, raw)
	if err != nil {
		return nil, raw, status, nil, fmt.Errorf("api page %s: %w", pageURL, err)
	}
	if err = json.Unmarshal(doc, &root); err != nil {
		return nil, raw, status, nil, fmt.Errorf("api page %s: invalid JSON: %w", pageURL, err)
	}
	recs, err := extractAPIRecords(root, e.recipe.List.ItemsPath)
	if err != nil {
		return nil, raw, status, root, fmt.Errorf("api page %s: items_path %q: %w", pageURL, e.recipe.List.ItemsPath, err)
	}
	if e.recipe.List.CompleteResponse && responseErrors(root) {
		e.markTruncated(TruncatedResponseErrors)
	}
	e.pageRecords = len(recs)
	if recs == nil {
		return nil, raw, status, root, nil
	}
	for _, rv := range recs {
		rec, ok := rv.(map[string]any)
		if !ok || e.excluded(rec) {
			continue
		}
		pc, perr := NewPageContext(pageURL, "", rec)
		if perr != nil {
			return nil, raw, status, root, perr
		}
		pc.Tenant = tenant // current board token, for {"from":["tenant"]}
		opp, berr := buildOpportunity(pc, src, e.recipe)
		if berr != nil {
			return nil, raw, status, root, berr
		}
		items = append(items, opp)
	}
	return items, raw, status, root, nil
}

// responseErrors reports whether an api response carries a non-empty
// top-level "errors" list (GraphQL's partial-failure shape).
func responseErrors(root any) bool {
	m, ok := root.(map[string]any)
	if !ok {
		return false
	}
	errs, ok := m["errors"].([]any)
	return ok && len(errs) > 0
}

// extractAPIRecords resolves list.items_path against a JSON root. Special-case
// "$" / "" for a root JSON array (RemoteOK-style feeds) so stock recipes need
// no site-specific Go code for that shape.
func extractAPIRecords(root any, itemsPath string) ([]any, error) {
	path := strings.TrimSpace(itemsPath)
	if path == "" || path == "$" {
		switch v := root.(type) {
		case []any:
			return v, nil
		case []map[string]any:
			out := make([]any, len(v))
			for i := range v {
				out[i] = v[i]
			}
			return out, nil
		}
	}
	if path == "" {
		path = "$"
	}
	recsVal, err := jsonpath.Get(path, root)
	if err != nil {
		return nil, err
	}
	recs, ok := recsVal.([]any)
	if !ok {
		return nil, nil
	}
	return recs, nil
}

// htmlPageResult is one listing page and the detail pages fetched from it.
type htmlPageResult struct {
	items  []domain.ExternalOpportunity
	raw    []byte
	status int
	listPC *PageContext
	// fp fingerprints the listing's detail URLs ("" when it has none).
	fp string
	// repeated: fp equals the previous page's (the site ignores the page
	// parameter); no detail page was fetched.
	repeated bool
	// cut: the slice deadline passed between detail fetches; items holds
	// what was fetched and the next slice resumes at detail cutAt.
	cut   bool
	cutAt int
}

// isRateLimited reports a 429, whether the fetcher returned it as an error
// (after its own retries) or as a plain status.
//
// A robots.txt the host answers with 429 counts too (the fetch fails with
// crawlpolicy.ErrRateLimited before the page is asked for).
func isRateLimited(status int, err error) bool {
	return status == 429 || errors.Is(err, crawlpolicy.ErrRateLimited)
}

// htmlPage fetches one listing page, enumerates detail URLs via the recipe's
// ItemSelector + Link, fetches each same-host detail page, and builds an
// opportunity from it. Cross-host detail links are skipped (SSRF guard).
// A 429 on the listing or a detail page ends the page with ErrRateLimited.
//
// resumeAt/resumeFP resume a page an earlier slice cut short: when the
// listing still has fingerprint resumeFP, its first resumeAt same-host detail
// pages are skipped (already processed).
func (e *Executor) htmlPage(ctx context.Context, src domain.Source, listURL, prevFP string, resumeAt int, resumeFP string) (htmlPageResult, error) {
	var r htmlPageResult
	var err error
	r.raw, r.status, err = e.fetch(ctx, listURL)
	if isRateLimited(r.status, err) {
		return r, fmt.Errorf("%w: listing %s", ErrRateLimited, listURL)
	}
	if err != nil {
		return r, err
	}
	if r.status < 200 || r.status >= 300 {
		return r, fmt.Errorf("listing %s returned status %d", listURL, r.status)
	}
	if r.listPC, err = NewPageContext(listURL, string(r.raw), nil); err != nil {
		return r, err
	}
	if e.recipe.List.InlineItems {
		r.items, r.fp = e.inlineItems(src, r.listPC, listURL)
		if r.fp != "" && r.fp == prevFP {
			r.items, r.repeated = nil, true
		}
		return r, nil
	}

	detailURLs := e.collectDetailURLs(r.listPC, listURL)
	r.fp = pageFingerprint(detailURLs)
	if r.fp != "" && r.fp == prevFP {
		r.repeated = true
		return r, nil
	}
	if resumeFP != r.fp {
		resumeAt = 0 // the listing changed: start it over
	}
	skipped, attempted, index := 0, 0, 0
	for _, du := range detailURLs {
		if !sameHost(src.BaseURL, du) {
			continue
		}
		index++
		if index <= resumeAt {
			continue // processed by an earlier slice
		}
		if attempted > 0 && e.pastDeadline() {
			r.cut, r.cutAt = true, index-1
			break
		}
		attempted++
		body, st, ferr := e.fetch(ctx, du)
		if isRateLimited(st, ferr) {
			return r, fmt.Errorf("%w: detail %s", ErrRateLimited, du)
		}
		if ferr != nil || st < 200 || st >= 300 {
			skipped++
			telemetry.RecordCrawlSilentLoss("detail_fetch_skip")
			continue // skip a detail page we can't fetch; keep crawling
		}
		opp, ok := e.detailItem(src, du, body)
		if !ok {
			e.noteUnusable(du)
			continue
		}
		r.items = append(r.items, opp)
	}
	if skipped > 0 {
		e.markTruncated(TruncatedDetailFetch)
		// A listing whose detail pages are unreachable yields fewer jobs
		// while reporting success — make the degradation visible.
		util.Log(ctx).WithField("listing", listURL).
			WithField("skipped", skipped).
			WithField("fetched", len(r.items)).
			Warn("recipe: detail pages skipped (fetch error or non-2xx)")
	}
	return r, nil
}

// inlineItems reads every list.item_selector match on the listing page as
// one listing (list.inline_items), built from the element alone. A table
// row is parsed inside a table, or the HTML parser would drop its cells.
// An element that gives no title, no apply URL of its own (it would fall
// back to the listing page's) or the apply URL of an earlier one is not a
// listing of its own and truncates the pass: the rows cannot all be told
// apart. fp fingerprints the listings' apply URLs.
func (e *Executor) inlineItems(src domain.Source, listPC *PageContext, listURL string) (items []domain.ExternalOpportunity, fp string) {
	if listPC.HTML == nil {
		return nil, ""
	}
	seen := map[string]bool{}
	var keys []string
	listPC.HTML.Find(e.recipe.List.ItemSelector).Each(func(_ int, item *goquery.Selection) {
		outer, err := goquery.OuterHtml(item)
		if err != nil {
			return
		}
		if goquery.NodeName(item) == "tr" {
			outer = "<table><tbody>" + outer + "</tbody></table>"
		}
		pc, err := NewPageContext(listURL, outer, nil)
		if err != nil {
			return
		}
		opp, err := buildOpportunity(pc, src, e.recipe)
		if err != nil || strings.TrimSpace(opp.Title) == "" {
			e.markTruncated(TruncatedInlineUnusable)
			return
		}
		if seen[opp.ApplyURL] || opp.ApplyURL == listURL {
			e.markTruncated(TruncatedInlineUnusable)
			return
		}
		seen[opp.ApplyURL] = true
		keys = append(keys, opp.ApplyURL)
		items = append(items, opp)
	})
	return items, pageFingerprint(keys)
}

// detailItem builds the listing on a fetched detail page. ok is false when
// the page yields nothing usable: it does not parse, the recipe cannot
// build from it, or the result has no title (what a challenge or
// interstitial page gives). The caller truncates the pass.
func (e *Executor) detailItem(src domain.Source, pageURL string, body []byte) (domain.ExternalOpportunity, bool) {
	pc, err := NewPageContext(pageURL, string(body), nil)
	if err != nil {
		return domain.ExternalOpportunity{}, false
	}
	opp, err := buildOpportunity(pc, src, e.recipe)
	if err != nil || strings.TrimSpace(opp.Title) == "" {
		return domain.ExternalOpportunity{}, false
	}
	return opp, true
}

// collectDetailURLs returns the job-detail URLs on a listing page. The
// preferred path is list.link_pattern: harvest every anchor
// whose resolved href contains the pattern. The selector fallback evaluates
// the Link extractor inside each ItemSelector match.
func (e *Executor) collectDetailURLs(listPC *PageContext, listURL string) []string {
	if listPC.HTML == nil {
		return nil
	}

	// link_pattern: any anchor under the job URL path. No per-site CSS —
	// the URL contract ("/listings/", "/job/", …) is the stable signal.
	if pat := e.recipe.List.LinkPattern; pat != "" {
		var urls []string
		seen := map[string]bool{}
		listPC.HTML.Find("a[href]").Each(func(_ int, a *goquery.Selection) {
			href, _ := a.Attr("href")
			abs, err := resolveURL(listURL, href)
			if err != nil {
				return
			}
			u := abs.String()
			if strings.Contains(u, pat) && !seen[u] {
				seen[u] = true
				urls = append(urls, u)
			}
		})
		return urls
	}

	if e.recipe.List.ItemSelector == "" {
		return nil
	}
	var urls []string
	listPC.HTML.Find(e.recipe.List.ItemSelector).Each(func(_ int, item *goquery.Selection) {
		outer, oerr := goquery.OuterHtml(item)
		if oerr != nil {
			return
		}
		itemPC, perr := NewPageContext(listURL, outer, nil)
		if perr != nil {
			return
		}
		// Resolve every link against the listing URL so a relative href
		// ("/job/123") becomes absolute regardless of whether the recipe
		// author remembered the absolute_url transform — otherwise the
		// downstream same-host check drops it and the board silently
		// yields zero detail URLs.
		if link, _ := Evaluate(e.recipe.List.Link, itemPC); link != "" {
			if abs, err := resolveURL(listURL, link); err == nil {
				urls = append(urls, abs.String())
			}
		}
	})
	return urls
}

// sameHost reports whether target shares base's host AND uses an http(s)
// scheme (SSRF guard). A target that fails to parse, has a non-http scheme, or
// a base without a host, is treated as not-same-host.
func sameHost(base, target string) bool {
	b, err := url.Parse(base)
	if err != nil || b.Host == "" {
		return false
	}
	t, err := url.Parse(target)
	if err != nil {
		return false
	}
	if t.Scheme != "http" && t.Scheme != "https" {
		return false
	}
	return strings.EqualFold(b.Host, t.Host)
}

// PageState carries pagination position between Page calls. The zero value
// means "start at the beginning".
type PageState struct {
	url    string
	page   int
	cursor string
	// truncated carries the crawl's truncation reason across pages and
	// slices; fp is the previous page's fingerprint (repeat detection).
	truncated string
	fp        string
	// detail is how many detail pages of this listing page (or sitemap
	// batch) earlier slices already processed, when the slice deadline cut
	// the page short; detailFP fingerprints that listing page, so a changed
	// listing restarts at its first detail.
	detail   int
	detailFP string
}

// Page fetches and extracts ONE page (one api response, or one listing page
// plus its detail pages) and computes the next PageState. done is true when
// there are no more pages. This is the unit the CrawlIterator adapter drives.
//
// Whether the crawl observed the whole board is reported by Truncation once a
// page returned done.
func (e *Executor) Page(ctx context.Context, src domain.Source, st PageState) (items []domain.ExternalOpportunity, raw []byte, status int, next PageState, done bool, err error) {
	if e.truncated == "" {
		e.truncated = st.truncated
	}
	e.unusable = nil
	if e.windowFeed(src) {
		e.markTruncated(TruncatedFeedWindow)
	}
	switch {
	case e.recipe.Acquisition == "api":
		items, raw, status, next, done, err = e.apiPaged(ctx, src, st)
	case e.recipe.List.Mode == "sitemap":
		items, raw, status, next, done, err = e.sitemapPaged(ctx, src, st)
	default:
		items, raw, status, next, done, err = e.htmlPaged(ctx, src, st)
	}
	next.truncated = e.truncated
	if e.recipe.List.LocationFilter != "" && len(items) > 0 {
		tenant := ""
		if tenants := e.recipe.List.Tenants; len(tenants) > 0 {
			// One page is one tenant: the page this call read.
			if i := max(st.page, 1) - 1; i < len(tenants) {
				tenant = tenants[i]
			}
		}
		kept := items[:0]
		for _, it := range items {
			if e.recipe.keepForMarket(it, tenant) {
				kept = append(kept, it)
			}
		}
		items = kept
	}
	if e.recipe.List.CollapseReposts {
		items = collapseReposts(items)
	}
	return items, raw, status, next, done, err
}

// windowFeedHosts are listing hosts known to return only the newest
// postings (checked 2026-11-30): RemoteOK's API (remoteok.com, also served
// as remoteok.io) answers the latest 100 (three days' worth), Jobicy's at
// most count=50 (about an hour), and the ReliefWeb recipes read the
// newest published postings. A stored recipe for one of them (generated or edited, whatever
// its pagination rule) is never complete.
var windowFeedHosts = []string{
	"remoteok.com",
	"remoteok.io",
	"himalayas.app",
	"jobicy.com",
	"api.reliefweb.int",
}

// windowFeed reports whether this crawl's listing endpoint is a window of
// the newest postings (Recipe.WindowFeed).
func (e *Executor) windowFeed(src domain.Source) bool { return e.recipe.WindowFeed(src.BaseURL) }

// WindowFeed reports whether the recipe's listing endpoint returns a window
// of the newest postings rather than the whole board: list.window is set,
// or the endpoint (resolved against the source's base URL) or the source
// itself is on a known window-feed host or one of its subdomains. A nil
// recipe is classified by the base URL alone.
func (r *Recipe) WindowFeed(baseURL string) bool {
	if r != nil && r.List.Window {
		return true
	}
	if windowFeedHost(baseURL) {
		return true
	}
	if r == nil || r.List.Endpoint == "" {
		return false
	}
	if u, err := resolveURL(withScheme(baseURL), r.List.Endpoint); err == nil {
		return windowFeedHost(u.String())
	}
	return windowFeedHost(r.List.Endpoint)
}

// IsWindowSource classifies a stored source: its base URL and its stored
// recipe JSON (empty or unreadable: the base URL alone).
func IsWindowSource(baseURL, recipeJSON string) bool {
	var r *Recipe
	if s := strings.TrimSpace(recipeJSON); s != "" && s != "{}" && s != "null" {
		var parsed Recipe
		if json.Unmarshal([]byte(s), &parsed) == nil {
			r = &parsed
		}
	}
	return r.WindowFeed(baseURL)
}

// withScheme accepts a base URL stored without a scheme ("remoteok.com").
func withScheme(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw != "" && !strings.Contains(raw, "://") {
		return "https://" + raw
	}
	return raw
}

// windowFeedHost reports whether raw's host is a known window-feed host or
// a subdomain of one (a trailing dot ignored).
func windowFeedHost(raw string) bool {
	u, err := url.Parse(withScheme(raw))
	if err != nil {
		return false
	}
	h := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	for _, d := range windowFeedHosts {
		if h == d || strings.HasSuffix(h, "."+d) {
			return true
		}
	}
	return false
}

// sitemapBatch is how many detail pages one sitemap page fetches+extracts.
const sitemapBatch = 25

// sitemapPaged crawls a board whose sitemap enumerates every job URL —
// the most complete + efficient method when available (no listing
// pagination, no JS). It loads all job URLs from list.endpoint (a
// sitemap or sitemap-index URL; auto-discovered from robots.txt when
// empty), filtered by list.link_pattern, then extracts them in batches
// across pages, capped by list.pagination.max_pages.
func (e *Executor) sitemapPaged(ctx context.Context, src domain.Source, st PageState) ([]domain.ExternalOpportunity, []byte, int, PageState, bool, error) {
	if !e.sitemapLoaded {
		urls, err := e.loadSitemapURLs(ctx, src)
		if err != nil {
			return nil, nil, 0, PageState{}, true, err
		}
		e.sitemapURLs = urls
		e.sitemapLoaded = true
	}
	// The position is the absolute index into the URL list (page*batch +
	// detail). A later slice re-reads the sitemap, which may have gained
	// URLs at the top (newest first), so it resumes after the last URL it
	// finished (st.url) when that URL is still listed, and falls back to
	// the index otherwise.
	start := st.page*sitemapBatch + st.detail
	if st.url != "" {
		if idx := indexOf(e.sitemapURLs, st.url); idx >= 0 {
			start = idx + 1
		} else {
			// The last URL finished is gone from the sitemap: the saved
			// position may now skip or repeat URLs, so the pass cannot
			// vouch for the whole board.
			e.markTruncated(TruncatedSitemapChanged)
		}
	}
	at := func(pos int) PageState {
		ps := PageState{page: pos / sitemapBatch, detail: pos % sitemapBatch}
		if pos > 0 && pos <= len(e.sitemapURLs) {
			ps.url = e.sitemapURLs[pos-1]
		}
		return ps
	}
	if start >= len(e.sitemapURLs) {
		return nil, nil, 200, PageState{}, true, nil
	}
	end := min(start+sitemapBatch, len(e.sitemapURLs))

	var items []domain.ExternalOpportunity
	for k, u := range e.sitemapURLs[start:end] {
		if k > 0 && e.pastDeadline() {
			// The slice is over: deliver what we have; the next slice
			// resumes after the last URL fetched.
			return items, nil, 200, at(start + k), false, nil
		}
		body, status, ferr := e.fetch(ctx, u)
		if isRateLimited(status, ferr) {
			return items, nil, status, at(start + k), false, fmt.Errorf("%w: %s", ErrRateLimited, u)
		}
		if ferr != nil || status < 200 || status >= 300 {
			e.markTruncated(TruncatedDetailFetch)
			continue
		}
		opp, ok := e.detailItem(src, u, body)
		if !ok {
			// A 2xx page with no usable listing (a challenge page, a
			// changed layout): reported for the reconcile to match.
			e.noteUnusable(u)
			continue
		}
		items = append(items, opp)
	}
	maxPages := e.recipe.List.Pagination.MaxPages
	if maxPages <= 0 {
		maxPages = MaxPagesCeiling
	}
	maxPages = min(maxPages, MaxPagesCeiling)
	next := at(end)
	if end >= len(e.sitemapURLs) {
		return items, nil, 200, next, true, nil
	}
	if end >= maxPages*sitemapBatch {
		e.markTruncated(TruncatedMaxPages)
		return items, nil, 200, next, true, nil
	}
	return items, nil, 200, next, false, nil
}

func indexOf(xs []string, s string) int {
	for i, x := range xs {
		if x == s {
			return i
		}
	}
	return -1
}

// loadSitemapURLs fetches the sitemap (or sitemap index, recursing one
// level into sub-sitemaps) and returns the same-host job-detail URLs
// matching list.link_pattern. list.endpoint is the sitemap URL; when
// empty it is auto-discovered from robots.txt, then /sitemap.xml.
func (e *Executor) loadSitemapURLs(ctx context.Context, src domain.Source) ([]string, error) {
	roots := e.sitemapRoots(ctx, src)
	pat := e.recipe.List.LinkPattern
	seen := map[string]bool{}
	var out []string
	filteredOut := 0 // job URLs list.link_filter left out
	add := func(u string) {
		if u == "" || seen[u] || !sameHost(src.BaseURL, u) {
			return
		}
		if pat != "" && !strings.Contains(u, pat) {
			return
		}
		if !e.recipe.linkKept(u) {
			filteredOut++
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	// One level of sitemap-index recursion: a <loc> that is itself a
	// sitemap (.xml/.xml.gz, or contains "sitemap") is fetched and its
	// <loc>s collected; everything else is a candidate job URL.
	var firstErr error
	// failed records a sitemap fetch failure. An unreadable robots.txt ends
	// the crawl; the host is closed only when every root sitemap is
	// disallowed or forbidden; a closed root among others, or a closed
	// sub-sitemap, is skipped and only truncates the pass.
	closedRoots := 0
	var closedErr error
	failed := func(err error, root bool) error {
		// A host rate-limiting the crawler (robots.txt or a sitemap
		// answering 429) ends the slice for a back-off; the pass resumes
		// later rather than going on without those sitemaps.
		if isRateLimited(0, err) {
			return fmt.Errorf("%w: %w", ErrRateLimited, err)
		}
		e.markTruncated(TruncatedSitemapFetch)
		if firstErr == nil {
			firstErr = err
		}
		if errors.Is(err, robots.ErrUnreachable) {
			return err
		}
		if root && hostClosed(err) {
			closedRoots++
			if closedErr == nil {
				closedErr = err
			}
		}
		return nil
	}
	for _, root := range roots {
		locs, err := e.fetchLocs(ctx, root)
		if err != nil {
			if herr := failed(err, true); herr != nil {
				return nil, herr
			}
		}
		for _, loc := range locs {
			if isSitemapURL(loc) {
				if sp := e.recipe.List.SitemapPattern; sp != "" && !strings.Contains(loc, sp) {
					continue // another kind of sitemap (pages, posts, taxonomies)
				}
				subs, err := e.fetchLocs(ctx, loc)
				if err != nil {
					if herr := failed(err, false); herr != nil {
						return nil, herr
					}
				}
				for _, sub := range subs {
					add(sub)
				}
				continue
			}
			add(loc)
		}
	}
	// The host is closed only when every root is.
	if closedRoots > 0 && closedRoots == len(roots) {
		return nil, fmt.Errorf("sitemap: every root sitemap: %w", closedErr)
	}
	if len(out) == 0 && filteredOut > 0 && firstErr == nil {
		// Every sitemap was read and listed jobs, none of them in the
		// market: an empty pass, not a failure. It observes nothing, so
		// it never reconciles (jobqueue.ErrNothingObserved); the source's
		// listings age out by their deadline or MaxAge.
		return nil, nil
	}
	if len(out) == 0 {
		if firstErr != nil {
			return nil, fmt.Errorf("sitemap: no job URLs matching %q under %v: %w", pat, roots, firstErr)
		}
		return nil, fmt.Errorf("sitemap: no job URLs matching %q under %v", pat, roots)
	}
	return out, nil
}

// pageClosed reports whether err is one page closed to the crawler by
// robots.txt or the site's terms (not an unreadable robots.txt).
func pageClosed(err error) bool {
	return errors.Is(err, robots.ErrDisallowed) || errors.Is(err, crawlpolicy.ErrTermsForbidden)
}

// hostClosed reports whether err closes the whole host to the crawler:
// robots.txt disallows or cannot be read, or the site's terms forbid it.
func hostClosed(err error) bool {
	return errors.Is(err, robots.ErrDisallowed) || errors.Is(err, robots.ErrUnreachable) ||
		errors.Is(err, crawlpolicy.ErrTermsForbidden)
}

func (e *Executor) sitemapRoots(ctx context.Context, src domain.Source) []string {
	if e.recipe.List.Endpoint != "" {
		if u, err := resolveURL(src.BaseURL, e.recipe.List.Endpoint); err == nil {
			return []string{u.String()}
		}
	}
	// Discover from robots.txt.
	var roots []string
	if u, err := resolveURL(src.BaseURL, "/robots.txt"); err == nil {
		if body, status, ferr := e.fetch(ctx, u.String()); ferr == nil && status == 200 {
			for _, line := range strings.Split(string(body), "\n") {
				if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "sitemap:") {
					roots = append(roots, strings.TrimSpace(line[strings.Index(line, ":")+1:]))
				}
			}
		}
	}
	if len(roots) == 0 {
		if u, err := resolveURL(src.BaseURL, "/sitemap.xml"); err == nil {
			roots = []string{u.String()}
		}
	}
	return roots
}

// fetchLocs fetches a sitemap (gunzipping .gz) and returns its <loc>
// values, or why it could not be fetched.
func (e *Executor) fetchLocs(ctx context.Context, sitemapURL string) ([]string, error) {
	body, status, err := e.fetch(ctx, sitemapURL)
	if err != nil {
		return nil, fmt.Errorf("sitemap %s: %w", sitemapURL, err)
	}
	if status != 200 || len(body) == 0 {
		return nil, fmt.Errorf("sitemap %s: status %d", sitemapURL, status)
	}
	if strings.HasSuffix(sitemapURL, ".gz") {
		if zr, zerr := gzip.NewReader(bytes.NewReader(body)); zerr == nil {
			if un, rerr := io.ReadAll(io.LimitReader(zr, 64*1024*1024)); rerr == nil {
				body = un
			}
			_ = zr.Close()
		}
	}
	var out []string
	for _, m := range locRe.FindAllStringSubmatch(string(body), -1) {
		out = append(out, strings.TrimSpace(html.UnescapeString(m[1])))
	}
	if len(out) == 0 && rssRe.Match(body) {
		// Some career sites serve their sitemap as an RSS feed of every
		// open job (Nedbank's SuccessFactors /sitemap.xml): each item's
		// <link> is a job page.
		for _, item := range itemRe.FindAllSubmatch(body, -1) {
			if m := linkRe.FindSubmatch(item[1]); m != nil {
				out = append(out, strings.TrimSpace(html.UnescapeString(string(m[1]))))
			}
		}
	}
	return out, nil
}

var (
	locRe  = regexp.MustCompile(`(?s)<loc>\s*(.*?)\s*</loc>`)
	rssRe  = regexp.MustCompile(`(?i)<rss[\s>]`)
	itemRe = regexp.MustCompile(`(?s)<item>(.*?)</item>`)
	linkRe = regexp.MustCompile(`(?s)<link>\s*(.*?)\s*</link>`)
)

func isSitemapURL(u string) bool {
	l := strings.ToLower(u)
	return strings.HasSuffix(l, ".xml") || strings.HasSuffix(l, ".xml.gz") || strings.Contains(l, "sitemap")
}

// ListProbe executes ONLY the recipe's list rule against the live source
// and reports how many items/detail links it finds — no detail-page
// fetches, no field extraction. This is the activation gate's defense
// against hallucinated list selectors: detail validation alone can score
// 1.00 while item_selector matches nothing (both first production
// recipes shipped that way and would have zero-yielded their boards).
func (e *Executor) ListProbe(ctx context.Context, src domain.Source) (int, error) {
	if e.recipe.Acquisition == "api" {
		// Probe the first tenant the crawl may read for a multi-tenant
		// source, else the single endpoint.
		pageURL, tenant := "", ""
		if t := e.recipe.List.Tenants; len(t) > 0 {
			for _, cand := range t {
				u := strings.ReplaceAll(e.recipe.List.Endpoint, "{tenant}", cand)
				if r, uerr := resolveURL(src.BaseURL, u); uerr == nil {
					u = r.String()
				}
				if !crawlpolicy.TermsForbidden(u) {
					pageURL, tenant = u, cand
					break
				}
			}
			if pageURL == "" {
				return 0, fmt.Errorf("recipe: every tenant: %w", crawlpolicy.ErrTermsForbidden)
			}
		} else {
			var err error
			if pageURL, err = e.apiURL(src, 1, ""); err != nil {
				return 0, err
			}
		}
		var body []byte
		if tenant == "" {
			body = e.apiBody(paginationFirstPage(e.recipe.List.Pagination))
		}
		items, _, _, _, err := e.apiPage(ctx, src, pageURL, tenant, body)
		if err != nil {
			return 0, err
		}
		return len(items), nil
	}
	if e.recipe.List.InlineItems {
		// The listing's rows are the listings: count those it gives.
		listURL, err := e.htmlListURL(src, 1)
		if err != nil {
			return 0, err
		}
		res, err := e.htmlPage(ctx, src, listURL, "", 0, "")
		return len(res.items), err
	}
	urls, err := e.ListDetailURLs(ctx, src)
	return len(urls), err
}

// resetSitemapCache lets a verifier re-run ListDetailURLs and a crawl on
// the same Executor without the first call's cache masking the second.
func (e *Executor) resetSitemapCache() { e.sitemapLoaded, e.sitemapURLs = false, nil }

// ListDetailURLs runs the recipe's list rule against the live listing
// (HTML mode) and returns the same-host detail URLs it finds — the real
// job pages, derived from the recipe itself. Verification and sample
// selection use this instead of generic link discovery, so the pages
// validated are exactly the ones the recipe will crawl (not advice or
// category pages a pattern matcher might surface).
func (e *Executor) ListDetailURLs(ctx context.Context, src domain.Source) ([]string, error) {
	if e.recipe.List.Mode == "sitemap" {
		return e.loadSitemapURLs(ctx, src)
	}
	listURL, err := e.htmlListURL(src, 1)
	if err != nil {
		return nil, err
	}
	raw, status, err := e.fetch(ctx, listURL)
	if err != nil {
		return nil, err
	}
	if status < 200 || status >= 300 {
		return nil, fmt.Errorf("listing %s returned status %d", listURL, status)
	}
	pc, err := NewPageContext(listURL, string(raw), nil)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, u := range e.collectDetailURLs(pc, listURL) {
		if sameHost(src.BaseURL, u) {
			out = append(out, u)
		}
	}
	return out, nil
}

func (e *Executor) apiPaged(ctx context.Context, src domain.Source, st PageState) ([]domain.ExternalOpportunity, []byte, int, PageState, bool, error) {
	p := e.recipe.List.Pagination
	// Zero PageState means "start": use FirstPage (default 1; 0 for 0-based APIs).
	pg := st.page
	if pg == 0 && st.cursor == "" && st.url == "" {
		pg = paginationFirstPage(p)
	}

	// Multi-tenant: one page == one tenant. Crawl every board token in
	// turn, skipping dead ones (a 404 board doesn't fail the whole
	// platform source), until the tenant list is exhausted.
	if tenants := e.recipe.List.Tenants; len(tenants) > 0 {
		// The state names the tenant by its index: a list changed between
		// slices (a stock recipe refreshed mid-run, tenants added or
		// reordered) may skip or repeat tenants, so the pass cannot vouch
		// for every board. A resumed state from before the fingerprint
		// existed cannot tell either.
		tfp := tenantsFingerprint(tenants)
		if st.page > 1 && st.fp != tfp {
			e.markTruncated(TruncatedTenantsChanged)
		}
		if pg > len(tenants) {
			return nil, nil, 200, PageState{}, true, nil
		}
		tenant := tenants[pg-1]
		pageURL := strings.ReplaceAll(e.recipe.List.Endpoint, "{tenant}", tenant)
		if u, uerr := resolveURL(src.BaseURL, pageURL); uerr == nil {
			pageURL = u.String()
		}
		done := pg >= len(tenants)
		if crawlpolicy.TermsForbidden(pageURL) {
			// A board whose employer's terms forbid collection is left
			// out by policy, not failed: the pass still covers every
			// board it may crawl, so it is not truncated, and listings
			// earlier crawls took from that board age out.
			util.Log(ctx).WithField("tenant", tenant).
				Info("recipe.api: tenant terms forbid collection; skipping")
			return nil, nil, 0, PageState{page: pg + 1, fp: tfp}, done, nil
		}
		items, raw, status, _, perr := e.apiPage(ctx, src, pageURL, tenant, nil)
		if perr != nil {
			util.Log(ctx).WithError(perr).WithField("tenant", tenant).
				Warn("recipe.api: tenant failed; skipping")
			e.markTruncated(TruncatedTenantFailed)
			return nil, raw, status, PageState{page: pg + 1, fp: tfp}, done, nil
		}
		return items, raw, status, PageState{page: pg + 1, fp: tfp}, done, nil
	}

	// Politeness: every fetch waits on the per-host limiter (delay_ms is
	// its floor for this recipe).
	first := paginationFirstPage(p)

	pageURL, err := e.apiURL(src, pg, st.cursor)
	if err != nil {
		return nil, nil, 0, PageState{}, true, err
	}
	items, raw, status, root, err := e.apiPage(ctx, src, pageURL, "", e.apiBody(pg))
	if err != nil && pg > first && pageClosed(err) {
		// A later page robots.txt or terms close ends the pass there: the
		// pass is truncated, the source is not closed.
		e.markTruncated(TruncatedPageClosed)
		return nil, raw, status, PageState{}, true, nil
	}
	if err != nil {
		// A 429 that survived the HTTP client's retries: end the slice with
		// an error so the run is retried later from this page. Ending
		// "done" would make the partial crawl look complete.
		if isRateLimited(status, err) {
			return nil, raw, status, PageState{}, false, fmt.Errorf("%w: %w", ErrRateLimited, err)
		}
		return nil, raw, status, PageState{}, true, err
	}

	maxPages := effectiveMaxPages(p)
	switch p.Mode {
	case "page_param":
		fp := itemsFingerprint(items)
		if fp == "" && e.pageRecords > 0 {
			// Every record was excluded: the page itself identifies it.
			fp = pageFingerprint([]string{"records", string(raw)})
		}
		repeated := fp != "" && fp == st.fp
		if e.pageRecords == 0 || repeated {
			// An empty page, or the previous page again (the endpoint
			// ignores the page parameter): the crawl ends here. Past the
			// first page that is ambiguous (a block or challenge page
			// looks the same), so it does not count as complete.
			if pg > first || repeated {
				e.markTruncated(TruncatedAmbiguousEnd)
			}
			return items, raw, status, PageState{}, true, nil
		}
		if pg >= maxPages {
			e.markTruncated(TruncatedMaxPages)
			return items, raw, status, PageState{}, true, nil
		}
		return items, raw, status, PageState{page: pg + 1, fp: fp}, false, nil
	case "cursor":
		cur := ""
		if !p.Cursor.empty() && root != nil {
			cur = jsonPathScalar(p.Cursor.JSONPath, root)
		}
		// The board ended: no cursor, no progress (it didn't advance), or an
		// empty page. An empty page past the first, or a cursor that did not
		// advance, is ambiguous (a block or challenge page looks the same),
		// so it does not count as complete.
		if cur == "" || cur == st.cursor || e.pageRecords == 0 {
			if (e.pageRecords == 0 && pg > first) || (cur != "" && cur == st.cursor) {
				e.markTruncated(TruncatedAmbiguousEnd)
			}
			return items, raw, status, PageState{}, true, nil
		}
		if pg >= maxPages {
			e.markTruncated(TruncatedMaxPages)
			return items, raw, status, PageState{}, true, nil
		}
		return items, raw, status, PageState{page: pg + 1, cursor: cur}, false, nil
	default:
		// One response with no pagination rule. Feed-style APIs answer with
		// a window of the newest postings (Jobicy's count=50, RemoteOK), not
		// the whole board, so a listing missing from it may still be live:
		// the pass is not vouched for as complete and never reconciles,
		// unless the recipe says the endpoint lists every posting
		// (list.complete_response).
		if !e.recipe.List.CompleteResponse {
			e.markTruncated(TruncatedUnpaginated)
		}
		return items, raw, status, PageState{}, true, nil
	}
}

func (e *Executor) htmlPaged(ctx context.Context, src domain.Source, st PageState) ([]domain.ExternalOpportunity, []byte, int, PageState, bool, error) {
	pg := st.page
	if pg == 0 {
		pg = 1
	}
	listURL := st.url
	if listURL == "" {
		var err error
		if listURL, err = e.htmlListURL(src, pg); err != nil {
			return nil, nil, 0, PageState{}, true, err
		}
	}
	res, err := e.htmlPage(ctx, src, listURL, st.fp, st.detail, st.detailFP)
	items, raw, status, listPC, fp := res.items, res.raw, res.status, res.listPC, res.fp
	if err != nil && pg > 1 && pageClosed(err) {
		e.markTruncated(TruncatedPageClosed)
		return nil, raw, status, PageState{}, true, nil
	}
	if err != nil {
		if errors.Is(err, crawlpolicy.ErrRateLimited) {
			return nil, raw, status, PageState{}, false, err
		}
		return nil, raw, status, PageState{}, true, err
	}
	if res.cut {
		// The slice deadline passed mid-page: the next slice re-reads this
		// listing and resumes at the first detail not yet processed.
		cut := st
		cut.url, cut.page, cut.detail, cut.detailFP = listURL, pg, res.cutAt, res.fp
		return items, raw, status, cut, false, nil
	}
	if res.repeated {
		// The listing repeats the previous page: the crawl ends, and
		// whether that was the whole board is ambiguous.
		e.markTruncated(TruncatedAmbiguousEnd)
		return nil, raw, status, PageState{}, true, nil
	}

	p := e.recipe.List.Pagination
	maxPages := effectiveMaxPages(p)
	switch p.Mode {
	case "next_link":
		nextURL := ""
		if listPC != nil && !p.Next.empty() {
			nextURL, _ = Evaluate(p.Next, listPC)
		}
		switch {
		case nextURL == "" && fp == "" && pg > 1:
			// Past page 1, a page with neither job links nor a next link
			// is ambiguous (a block or challenge page looks the same).
			e.markTruncated(TruncatedAmbiguousEnd)
			return items, raw, status, PageState{}, true, nil
		case nextURL == "":
			return items, raw, status, PageState{}, true, nil
		case !sameHost(src.BaseURL, nextURL):
			e.markTruncated(TruncatedCrossHostNext)
			return items, raw, status, PageState{}, true, nil
		case pg >= maxPages:
			e.markTruncated(TruncatedMaxPages)
			return items, raw, status, PageState{}, true, nil
		}
		return items, raw, status, PageState{url: nextURL, page: pg + 1, fp: fp}, false, nil
	case "page_param":
		if fp == "" {
			// No job links on this page: the crawl ends. Past page 1 that
			// is ambiguous (a block or challenge page looks the same).
			if pg > 1 {
				e.markTruncated(TruncatedAmbiguousEnd)
			}
			return items, raw, status, PageState{}, true, nil
		}
		if pg >= maxPages {
			e.markTruncated(TruncatedMaxPages)
			return items, raw, status, PageState{}, true, nil
		}
		nextURL, err := e.htmlListURL(src, pg+1)
		if err != nil {
			e.markTruncated(TruncatedNextURL)
			return items, raw, status, PageState{}, true, nil
		}
		return items, raw, status, PageState{url: nextURL, page: pg + 1, fp: fp}, false, nil
	default:
		// One listing page with no pagination rule: the board may well
		// have more pages than this one.
		e.markTruncated(TruncatedUnpaginated)
		return items, raw, status, PageState{}, true, nil
	}
}

// pageValue is what page_param sends for a page index: the index, or the
// index times Pagination.Step for an offset-paged API.
func pageValue(p Pagination, page int) string {
	if p.Step > 1 {
		return strconv.Itoa(page * p.Step)
	}
	return strconv.Itoa(page)
}

func paginationFirstPage(p Pagination) int {
	if p.FirstPage != nil {
		return *p.FirstPage
	}
	return 1
}

// apiURL builds the endpoint URL for an api page, applying static params plus
// the page_param/cursor for pagination.
func (e *Executor) apiURL(src domain.Source, page int, cursor string) (string, error) {
	u, err := resolveURL(src.BaseURL, e.recipe.List.Endpoint)
	if err != nil {
		return "", err
	}
	q := u.Query()
	for k, v := range e.recipe.List.Params {
		q.Set(k, v)
	}
	p := e.recipe.List.Pagination
	if p.Mode == "page_param" && p.Param != "" {
		q.Set(p.Param, pageValue(p, page))
	}
	if p.Mode == "cursor" && p.Param != "" && cursor != "" {
		q.Set(p.Param, cursor)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// htmlListURL builds the listing URL for an html page. For page_param it sets
// the page query param on the base URL; otherwise it uses the base URL as-is.
func (e *Executor) htmlListURL(src domain.Source, page int) (string, error) {
	u, err := resolveURL(src.BaseURL, e.recipe.List.Endpoint)
	if err != nil {
		return "", err
	}
	p := e.recipe.List.Pagination
	if p.Mode == "page_param" && p.Param != "" {
		q := u.Query()
		q.Set(p.Param, pageValue(p, page))
		u.RawQuery = q.Encode()
	}
	return u.String(), nil
}

// resolveURL joins a possibly-relative ref against base. An empty ref yields base.
func resolveURL(base, ref string) (*url.URL, error) {
	b, err := url.Parse(base)
	if err != nil {
		return nil, err
	}
	if ref == "" {
		return b, nil
	}
	r, err := url.Parse(ref)
	if err != nil {
		return nil, err
	}
	return b.ResolveReference(r), nil
}
