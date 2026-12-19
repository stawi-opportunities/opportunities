// Package recipe defines AI-generated, deterministic extraction recipes and
// the engine that runs them. This file holds the data types and structural
// validation. Nothing here calls an LLM or a database.
package recipe

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/andybalholm/cascadia"
	"github.com/antchfx/xpath"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

// validFromSources are the data planes a FieldExtractor may read from, in the
// order callers typically list them (structured data first, selectors last).
var validFromSources = map[string]bool{
	"json_ld": true, "next_data": true, "microdata": true,
	"selector": true, "xpath": true, "meta": true, "record": true, "const": true, "page_url": true, "tenant": true,
}

// FieldExtractor describes how to pull ONE value from a page or record. From is
// tried in order; the first source that yields a non-empty value wins. The
// resolved value is then piped through Transform.
type FieldExtractor struct {
	From      []string `json:"from,omitempty"`
	JSONPath  string   `json:"json_path,omitempty"`
	Microdata string   `json:"microdata,omitempty"`
	Selector  string   `json:"selector,omitempty"`
	XPath     string   `json:"xpath,omitempty"`
	Attr      string   `json:"attr,omitempty"`
	Meta      string   `json:"meta,omitempty"`
	Const     string   `json:"const,omitempty"`
	// Prefix is prepended to a non-empty resolved value before transforms.
	// Builds a URL from an id/slug an API returns bare (e.g. apply_url from
	// "$.slug" + prefix "https://site/job/"), where no field carries the full URL.
	Prefix    string        `json:"prefix,omitempty"`
	Transform TransformList `json:"transform,omitempty"`
	Required  bool          `json:"required,omitempty"`
	// Label, when set, drops a leading "<Label>:" (any case, spaces
	// around the colon) from the resolved value, for boards that print
	// their fields as labelled lines ("Employer: KCB Bank"). Only that
	// label is removed: a value that does not start with it is kept whole.
	Label string `json:"label,omitempty"`
	// Join, when set, reads a "record" JSON path that resolves to a list
	// of plain values as one value joined by Join (Himalayas'
	// locationRestrictions: ["Kenya", "Uganda"] → "Kenya; Uganda"; a union
	// path $["duties","requirements"] joins two fields). Without it a
	// list resolves to nothing, as before. On an "xpath" source it joins
	// the text of every node the expression matches (a row's cells); on a
	// "json_ld" source it joins a union path's values as on "record"
	// (an address's locality, region and country: Aviation Job Search).
	Join string `json:"join,omitempty"`
}

// UnmarshalJSON accepts the canonical object form AND the bare-string shorthand
// LLMs sometimes emit where an extractor belongs (e.g. "pagination": {"next":
// "a.next"}). A bare string is read as a CSS-selector extractor — the most
// plausible meaning — and the pass-rate gate remains the quality arbiter.
// Any other non-object shape yields an empty extractor rather than a parse
// failure that burns the repair loop.
func (fx *FieldExtractor) UnmarshalJSON(b []byte) error {
	type plain FieldExtractor // no methods: avoids recursing into this func
	var p plain
	if err := json.Unmarshal(b, &p); err == nil {
		*fx = FieldExtractor(p)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil && s != "" {
		*fx = FieldExtractor{From: []string{"selector"}, Selector: s}
		return nil
	}
	*fx = FieldExtractor{}
	return nil
}

// TransformList is a []string that unmarshals tolerantly: LLMs sometimes emit a
// bare string instead of an array, or stuff objects/numbers into the list.
// Accept strings (bare or in an array), drop everything else — Normalize() and
// the pass-rate gate handle semantic correctness.
type TransformList []string

func (t *TransformList) UnmarshalJSON(b []byte) error {
	var one string
	if err := json.Unmarshal(b, &one); err == nil {
		*t = TransformList{one}
		return nil
	}
	var raw []json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		*t = nil // not a string or array (object/number/null) — drop, don't fail the recipe
		return nil
	}
	out := make(TransformList, 0, len(raw))
	for _, r := range raw {
		var s string
		if err := json.Unmarshal(r, &s); err == nil {
			out = append(out, s)
		}
	}
	*t = out
	return nil
}

// empty reports whether the extractor specifies no way to produce a value.
func (fx FieldExtractor) empty() bool {
	return len(fx.From) == 0 && fx.Const == ""
}

type KindRule struct {
	Mode  string         `json:"mode"`
	Fixed string         `json:"fixed,omitempty"`
	Path  FieldExtractor `json:"path,omitzero"`
}

type Pagination struct {
	Mode   string         `json:"mode"`
	Param  string         `json:"param,omitempty"`
	Cursor FieldExtractor `json:"cursor,omitzero"`
	Next   FieldExtractor `json:"next,omitzero"`
	// MaxPages caps one pass (unset: DefaultMaxPages; never more than
	// MaxPagesCeiling). Reaching it with pages left marks the crawl truncated.
	MaxPages int `json:"max_pages,omitempty"`
	// FirstPage is the page index used for the first request (default 1).
	// 0-based APIs (e.g. The Muse) set this to 0. Pointer so omitempty
	// still allows an explicit zero.
	FirstPage *int `json:"first_page,omitempty"`
	// Step, in page_param mode, multiplies the page index into the value
	// sent: an offset-paged API (Amazon Jobs' offset=0,100,200 with
	// result_limit=100) sets first_page 0 and step to its page size.
	// Unset (0 or 1): the page index itself.
	Step int `json:"step,omitempty"`
	// DelayMs paces a paginated api crawl (politeness). Deep APIs
	// (himalayas: 1700+ pages) rate-limit an undelayed loop; this sleeps
	// between pages. A 429 that outlives the HTTP client's retries ends the
	// slice with ErrRateLimited; the run resumes from that page later.
	DelayMs int `json:"delay_ms,omitempty"`
}

type ListRule struct {
	Mode     string            `json:"mode"`
	Endpoint string            `json:"endpoint,omitempty"`
	Method   string            `json:"method,omitempty"`
	Params   map[string]string `json:"params,omitempty"`
	// Headers are custom request headers applied to every fetch (list + detail
	// pages). Needed by APIs that gate on an auth/JWT/app-id header (e.g.
	// ethiojobs' x-custom-header). Sent verbatim; the production HTTP fetcher
	// forwards them, test fetchers ignore them. A value "{{secret:<name>}}"
	// names a credential the crawler holds in its own configuration (the
	// USAJOBS key); the HTTP client fills it in for that credential's host
	// only (httpx credentials.go), so the recipe never holds the secret.
	Headers      map[string]string `json:"headers,omitempty"`
	ItemsPath    string            `json:"items_path,omitempty"`
	ItemSelector string            `json:"item_selector,omitempty"`
	Link         FieldExtractor    `json:"link,omitzero"`
	// LinkPattern is the REUSABLE link-discovery primitive: a substring
	// every job-detail URL contains (e.g. "/listings/", "/job/", "/jobs/").
	// When set, the engine harvests every same-host anchor whose resolved
	// href contains it — no per-site CSS card selectors. The URL path that
	// defines "a job" is a far more stable contract than presentation
	// classes (data-cy, tailwind), so this is preferred over
	// ItemSelector+Link for HTML boards.
	LinkPattern string `json:"link_pattern,omitempty"`
	// Window marks a listing endpoint that returns a window of the newest
	// postings (RemoteOK's latest ~100, Jobicy's count=50), not every live
	// listing: a pass over it never vouches for the whole board, so it is
	// never reconciled. Known window feeds are treated so whatever a
	// stored recipe says (Executor.windowFeed).
	Window bool `json:"window,omitempty"`
	// LocationFilter bounds how many listings a global board brings in.
	// "africa": every listing located in an African country (by their location
	// or anchor country), or remote roles open to Africa ("Remote",
	// "Anywhere", "Worldwide", "Remote - EMEA", "Remote, Africa"); a role
	// tied to another country or region ("Remote, US", "Remote - Europe")
	// or with no usable location is kept only within the share of other
	// countries' jobs the catalogue is open to (crawl.worldwide_share,
	// pkg/opening; 100 keeps them all). Empty: keep everything.
	LocationFilter string `json:"location_filter,omitempty"`
	// SitemapPattern (sitemap mode, optional) is a substring a nested
	// sitemap's URL must contain to be read: a WordPress index lists page,
	// post and taxonomy sitemaps beside the job ones, and the job
	// sitemaps split into job_listing-sitemap2.xml and so on past 1,000
	// entries, so pointing at the index with "job_listing-sitemap" reads
	// every job sitemap and nothing else.
	SitemapPattern string `json:"sitemap_pattern,omitempty"`
	// LinkFilter pre-filters a sitemap's job URLs before their pages are
	// fetched. "africa": only URLs whose path names an African country or
	// town (locale.NamesAfricanPlace), and the open share of the others,
	// are read; for global boards that put
	// the place in the URL slug (Accor, Standard Chartered), where reading
	// every page to keep a few dozen would cost thousands of requests. The
	// pages read still go through LocationFilter. A pass reads every URL
	// the filter keeps, so it stays complete for the listings the source
	// holds. Sitemap mode only.
	LinkFilter string `json:"link_filter,omitempty"`
	// LocationKeepUnknown lists tenants (or "*" for the source) of African
	// employers whose listings the location filter keeps when their
	// location is not recognised at all (a small town, "Countries of
	// Operations", none): such an employer hires where it operates.
	LocationKeepUnknown []string `json:"location_keep_unknown,omitempty"`
	// LocationFilterSkip lists tenants the location filter does not apply
	// to: boards crawled before the filter was added, whose listings
	// elsewhere are already live and stay crawled (Africa first, not
	// only). The filter bounds what boards added for Africa bring in.
	LocationFilterSkip []string `json:"location_filter_skip,omitempty"`
	// DetailPattern (optional, a Go regular expression) matches the URL of
	// a job-detail page. A page that gives no usable listing is reported
	// to the crawl only when it matches; one that does not (a category or
	// pagination page the link pattern also picked up) is skipped. Unset:
	// the link pattern followed by more path, with no query string.
	DetailPattern string `json:"detail_pattern,omitempty"`
	// Tenants collapses a multi-tenant ATS platform (Greenhouse, Lever)
	// into ONE source: list every board token here and put "{tenant}" in
	// the api endpoint. The engine crawls each tenant in one pass
	// (skipping dead boards), so 36 Greenhouse boards become a single
	// source row whose tenant list is data, not code. api mode only.
	Tenants []string `json:"tenants,omitempty"`
	// Encoding names how an api response wraps its JSON document ("":
	// plain JSON). PayloadZlibByteObject: the bytes of a zlib stream keyed
	// by index under "_data_". api mode only.
	Encoding string `json:"encoding,omitempty"`
	// CollapseReposts keeps one listing per advert on a page: a board that
	// republishes the same advert as a new post (a new URL each time) lists
	// it once, under its oldest copy on the page, so a repost seen with the
	// original does not become a second listing. Copies are the same
	// advert when employer, title and description all match; a new batch
	// under a generic title is kept.
	CollapseReposts bool `json:"collapse_reposts,omitempty"`
	// Body is the JSON request body of an api listing read by POST
	// (Method "POST"): a GraphQL query, or a search filter the board's own
	// page posts. "{page}" in it is replaced with the page number in
	// page_param mode (pagination.param is then unused). Only read-only
	// queries belong here; the HTTP client retries a POST like a GET.
	Body string `json:"body,omitempty"`
	// CompleteResponse marks an unpaginated api endpoint whose one
	// response lists every posting the board holds (Ajira's getVacancies),
	// so a pass over it is complete and may reconcile. An empty response
	// observes nothing and never reconciles, and a response that carries
	// errors (a GraphQL "errors" list beside partial data) is truncated.
	CompleteResponse bool `json:"complete_response,omitempty"`
	// ExcludeRecords maps a record JSON path to a regular expression: an
	// api record whose value at any of the paths matches is not a listing
	// (a portal's own test postings). api mode only.
	ExcludeRecords map[string]string `json:"exclude_records,omitempty"`
	// InlineItems reads each list.item_selector match on the listing page
	// as one listing, built from that element alone (a table row): for
	// boards whose listing has no per-advert page to fetch. Each item's
	// apply_url must be distinct, since it identifies the listing.
	InlineItems bool       `json:"inline_items,omitempty"`
	Pagination  Pagination `json:"pagination"`
}

type DetailRule struct {
	// RecordSource enum (api|json_ld|next_data|microdata|html) is validated by
	// the executor (Plan 2), not by Validate().
	RecordSource string `json:"record_source"`

	Title         FieldExtractor `json:"title"`
	Description   FieldExtractor `json:"description"`
	IssuingEntity FieldExtractor `json:"issuing_entity"`
	ApplyURL      FieldExtractor `json:"apply_url"`
	LocationText  FieldExtractor `json:"location_text,omitzero"`
	AnchorCountry FieldExtractor `json:"anchor_country"`
	Remote        FieldExtractor `json:"remote,omitzero"`
	PostedAt      FieldExtractor `json:"posted_at,omitzero"`
	Deadline      FieldExtractor `json:"deadline,omitzero"`
	AmountMin     FieldExtractor `json:"amount_min,omitzero"`
	AmountMax     FieldExtractor `json:"amount_max,omitzero"`
	Currency      FieldExtractor `json:"currency,omitzero"`
	Categories    FieldExtractor `json:"categories,omitzero"`

	CompanyLogoURL FieldExtractor `json:"company_logo_url,omitzero"`
	CompanyProfile FieldExtractor `json:"company_profile,omitzero"`

	Attributes map[string]FieldExtractor `json:"attributes,omitempty"`
}

type Recipe struct {
	Version      int       `json:"version"`
	GeneratedAt  time.Time `json:"generated_at"`
	Model        string    `json:"model,omitempty"`
	SampleURLs   []string  `json:"sample_urls,omitempty"`
	SampleHashes []string  `json:"sample_hashes,omitempty"`
	PassRate     float64   `json:"pass_rate,omitempty"`

	Acquisition string     `json:"acquisition"`
	Kind        KindRule   `json:"kind"`
	List        ListRule   `json:"list"`
	Detail      DetailRule `json:"detail"`
}

var validAcquisition = map[string]bool{"api": true, "structured_data": true, "selectors": true}
var validListMode = map[string]bool{"api": true, "sitemap": true, "structured_data": true, "selector": true}
var validPaginationMode = map[string]bool{"none": true, "page_param": true, "cursor": true, "next_link": true}
var validKindMode = map[string]bool{"source_default": true, "fixed": true, "by_path": true}

// requiredEnvelopeFields are the fields EVERY opportunity kind requires
// (title/description/apply_url). issuing_entity is not among them: jobs
// may name no employer (a classifieds board's house-help ads), and the
// kinds that do require one fail the per-sample Verify in ValidateRecipe.
// anchor_country is NOT here: the job kind does not require it, and many
// structured feeds (Greenhouse, Lever) carry free-text location that the
// downstream normalizer geocodes into a country — so demanding a
// country extractor at recipe time is stricter than runtime Verify.
// anchor_country is still validated when present (the optional check list).
func (d DetailRule) requiredEnvelopeFields() map[string]FieldExtractor {
	return map[string]FieldExtractor{
		"title":       d.Title,
		"description": d.Description,
		"apply_url":   d.ApplyURL,
	}
}

// Normalize absorbs harmless LLM-output noise before Validate: an omitted
// pagination mode means "none", transforms that don't exist in the registry
// are dropped (small models hallucinate names like "contains"; extraction
// without them still runs, and the pass-rate gate remains the real quality
// arbiter), and common From-source aliases are coerced onto the canonical
// names ("html"→selector, "og:title"→meta). This keeps the bounded repair
// loop for genuine structural errors instead of burning attempts on
// cosmetic ones.
func (r *Recipe) Normalize() {
	if r.List.Pagination.Mode == "" {
		r.List.Pagination.Mode = "none"
	}
	clean := func(fx *FieldExtractor) {
		// Coerce From aliases the LLMs reliably produce despite the prompt
		// whitelisting canonical names. Unknown sources are dropped (the
		// remaining sources still run; required-field emptiness is caught
		// by Validate / the pass-rate gate).
		if len(fx.From) > 0 {
			kept := fx.From[:0]
			for _, src := range fx.From {
				switch {
				case validFromSources[src]:
					kept = append(kept, src)
				case src == "html" || src == "css" || src == "dom":
					kept = append(kept, "selector")
				case strings.HasPrefix(src, "og:") || strings.HasPrefix(src, "twitter:"):
					if fx.Meta == "" {
						fx.Meta = src
					}
					kept = append(kept, "meta")
				case src == "json" || src == "jsonld" || src == "json-ld":
					kept = append(kept, "json_ld")
				case src == "url":
					kept = append(kept, "page_url")
				}
			}
			fx.From = kept
		}
		if len(fx.Transform) == 0 {
			return
		}
		kept := fx.Transform[:0]
		for _, tn := range fx.Transform {
			if transformExists(tn) {
				kept = append(kept, tn)
			}
		}
		fx.Transform = kept
	}
	clean(&r.List.Link)
	clean(&r.List.Pagination.Cursor)
	clean(&r.List.Pagination.Next)
	for _, fx := range []*FieldExtractor{
		&r.Detail.Title, &r.Detail.Description, &r.Detail.IssuingEntity,
		&r.Detail.ApplyURL, &r.Detail.LocationText, &r.Detail.AnchorCountry,
		&r.Detail.Remote, &r.Detail.PostedAt, &r.Detail.Deadline,
		&r.Detail.AmountMin, &r.Detail.AmountMax, &r.Detail.Currency,
		&r.Detail.Categories, &r.Detail.CompanyLogoURL, &r.Detail.CompanyProfile,
	} {
		clean(fx)
	}
	for name, fx := range r.Detail.Attributes {
		clean(&fx)
		r.Detail.Attributes[name] = fx
	}
}

// Validate checks a recipe's structural integrity: enum fields, that every
// required envelope field has an extractor, and that every FieldExtractor uses
// known From sources, known transforms, and parseable selectors. It does NOT
// run the recipe. Returns a joined error describing every problem found.
func (r *Recipe) Validate() error {
	var errs []error

	if !validAcquisition[r.Acquisition] {
		errs = append(errs, fmt.Errorf("acquisition %q is not one of api/structured_data/selectors", r.Acquisition))
	}
	if !validListMode[r.List.Mode] {
		errs = append(errs, fmt.Errorf("list.mode %q is invalid", r.List.Mode))
	}
	if f := r.List.LinkFilter; f != "" && (f != LocationFilterAfrica || r.List.Mode != "sitemap") {
		errs = append(errs, fmt.Errorf("list.link_filter %q: only %q, in sitemap mode", f, LocationFilterAfrica))
	}
	if f := r.List.LocationFilter; f != "" && f != LocationFilterAfrica {
		errs = append(errs, fmt.Errorf("list.location_filter %q is not one of: %s", f, LocationFilterAfrica))
	}
	if d := time.Duration(r.List.Pagination.DelayMs) * time.Millisecond; d > robots.MaxCrawlDelay {
		// The run lease only has robots.MaxCrawlDelay of slack for a page
		// waiting on its host; a longer wait would lose the lease mid-slice.
		errs = append(errs, fmt.Errorf("list.pagination.delay_ms %d is over the %s the crawler can wait between requests", r.List.Pagination.DelayMs, robots.MaxCrawlDelay))
	}
	if enc := r.List.Encoding; enc != "" && (!validPayloadEncodings[enc] || r.Acquisition != "api") {
		errs = append(errs, fmt.Errorf("list.encoding %q: only %q, in api acquisition", enc, PayloadZlibByteObject))
	}
	errs = append(errs, r.List.validateRequestShape(r.Acquisition)...)
	if r.List.DetailPattern != "" {
		if _, err := regexp.Compile(r.List.DetailPattern); err != nil {
			errs = append(errs, fmt.Errorf("list.detail_pattern: %w", err))
		}
	}
	if !validPaginationMode[r.List.Pagination.Mode] {
		errs = append(errs, fmt.Errorf("list.pagination.mode %q is invalid", r.List.Pagination.Mode))
	}
	if st := r.List.Pagination.Step; st < 0 || (st > 1 && r.List.Pagination.Mode != "page_param") {
		errs = append(errs, fmt.Errorf("list.pagination.step %d: a positive page size, in page_param mode only", st))
	}
	if !validKindMode[r.Kind.Mode] {
		errs = append(errs, fmt.Errorf("kind.mode %q is invalid", r.Kind.Mode))
	}
	if r.Kind.Mode == "fixed" && r.Kind.Fixed == "" {
		errs = append(errs, errors.New("kind.mode=fixed requires kind.fixed"))
	}

	for name, fx := range r.Detail.requiredEnvelopeFields() {
		if fx.empty() {
			errs = append(errs, fmt.Errorf("detail.%s: required envelope field has no extractor", name))
		}
	}

	check := func(label string, fx FieldExtractor) {
		if fx.empty() {
			return
		}
		for _, src := range fx.From {
			if !validFromSources[src] {
				errs = append(errs, fmt.Errorf("%s: unknown From source %q", label, src))
			}
		}
		for _, tn := range fx.Transform {
			if !transformExists(tn) {
				errs = append(errs, fmt.Errorf("%s: unknown transform %q", label, tn))
			}
		}
		if fx.Selector != "" {
			if _, err := cascadia.Compile(fx.Selector); err != nil {
				errs = append(errs, fmt.Errorf("%s: invalid selector %q: %w", label, fx.Selector, err))
			}
		}
		if fx.XPath != "" {
			if _, err := xpath.Compile(fx.XPath); err != nil {
				errs = append(errs, fmt.Errorf("%s: invalid xpath %q: %w", label, fx.XPath, err))
			}
		}
	}

	seenHeaders := map[string]bool{}
	for h, v := range r.List.Headers {
		if n := strings.ToLower(strings.TrimSpace(h)); seenHeaders[n] {
			errs = append(errs, fmt.Errorf("list.headers: %q is set twice (header names are case-insensitive)", h))
		} else {
			seenHeaders[n] = true
		}
		// The crawler identifies itself; a recipe cannot disguise it.
		if n := strings.ToLower(strings.TrimSpace(h)); n == "user-agent" || strings.HasPrefix(n, "sec-") {
			errs = append(errs, fmt.Errorf("list.headers: %q may not be set by a recipe (the crawler's identity is fixed)", h))
		}
		// A credential is named, never held: "{{secret:<known name>}}"
		// exactly, resolved by the HTTP client for its own host only.
		if _, _, err := httpx.SecretRef(v); err != nil {
			errs = append(errs, fmt.Errorf("list.headers[%q]: %w", h, err))
		}
	}

	check("list.link", r.List.Link)
	check("list.pagination.cursor", r.List.Pagination.Cursor)
	check("list.pagination.next", r.List.Pagination.Next)
	check("kind.path", r.Kind.Path)
	for name, fx := range r.Detail.requiredEnvelopeFields() {
		check("detail."+name, fx)
	}
	check("detail.anchor_country", r.Detail.AnchorCountry)
	check("detail.location_text", r.Detail.LocationText)
	check("detail.remote", r.Detail.Remote)
	check("detail.posted_at", r.Detail.PostedAt)
	check("detail.deadline", r.Detail.Deadline)
	check("detail.amount_min", r.Detail.AmountMin)
	check("detail.amount_max", r.Detail.AmountMax)
	check("detail.currency", r.Detail.Currency)
	check("detail.categories", r.Detail.Categories)
	check("detail.company_logo_url", r.Detail.CompanyLogoURL)
	check("detail.company_profile", r.Detail.CompanyProfile)
	for k, fx := range r.Detail.Attributes {
		check("detail.attributes."+k, fx)
	}

	return errors.Join(errs...)
}

// validateRequestShape checks the list rule's POST body, completeness,
// record exclusion and inline-item settings against the acquisition and
// pagination they need.
func (l ListRule) validateRequestShape(acquisition string) []error {
	var errs []error
	if l.Body != "" {
		switch {
		case acquisition != "api":
			errs = append(errs, errors.New("list.body: only in api acquisition"))
		case !strings.EqualFold(l.Method, http.MethodPost):
			errs = append(errs, fmt.Errorf("list.body needs list.method POST, not %q", l.Method))
		case len(l.Tenants) > 0:
			errs = append(errs, errors.New("list.body: not with list.tenants"))
		case l.Pagination.Mode == "cursor":
			errs = append(errs, errors.New("list.body: cursor pagination is not supported"))
		case l.Pagination.Mode == "page_param" && !strings.Contains(l.Body, bodyPagePlaceholder):
			errs = append(errs, fmt.Errorf("list.body: page_param pagination needs %s in the body", bodyPagePlaceholder))
		case l.Pagination.Mode == "page_param" && !json.Valid([]byte(strings.ReplaceAll(l.Body, bodyPagePlaceholder, "1"))),
			l.Pagination.Mode != "page_param" && !json.Valid([]byte(l.Body)):
			errs = append(errs, errors.New("list.body is not valid JSON"))
		}
	}
	if l.CompleteResponse && (acquisition != "api" || l.Pagination.Mode != "none" || len(l.Tenants) > 0 || l.Window) {
		errs = append(errs, errors.New("list.complete_response: only for one unpaginated api endpoint that is not a window feed"))
	}
	if len(l.ExcludeRecords) > 0 && acquisition != "api" {
		errs = append(errs, errors.New("list.exclude_records: only in api acquisition"))
	}
	for path, expr := range l.ExcludeRecords {
		if strings.TrimSpace(path) == "" {
			errs = append(errs, errors.New("list.exclude_records: empty path"))
		}
		if _, err := regexp.Compile(expr); err != nil {
			errs = append(errs, fmt.Errorf("list.exclude_records[%q]: %w", path, err))
		}
	}
	if l.InlineItems {
		switch {
		case l.Mode != "selector" || acquisition != "selectors":
			errs = append(errs, errors.New("list.inline_items: only in selector mode"))
		case l.ItemSelector == "":
			errs = append(errs, errors.New("list.inline_items needs list.item_selector"))
		case l.LinkPattern != "":
			errs = append(errs, errors.New("list.inline_items: not with list.link_pattern"))
		}
		if l.ItemSelector != "" {
			if _, err := cascadia.Compile(l.ItemSelector); err != nil {
				errs = append(errs, fmt.Errorf("list.item_selector: %w", err))
			}
		}
	}
	return errs
}

// bodyPagePlaceholder in list.body is replaced with the page number.
const bodyPagePlaceholder = "{page}"
