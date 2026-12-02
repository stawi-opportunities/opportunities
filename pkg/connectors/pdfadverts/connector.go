// Package pdfadverts crawls publishers that advertise posts only in PDF
// documents (government vacancy circulars, hospital and county board
// adverts). One document usually lists many posts.
//
// A pass reads the publisher's index page (and any pages between it and
// the documents, see Profile.Discover), then one advert PDF per page of
// the run: download it, extract its text in pdftext's resource-limited
// child process, split it into posts with the publisher's profile, and
// emit one listing per open post. Scanned documents (no text layer) are
// skipped and counted: there is no OCR in the crawler.
//
// The index lists the newest documents only, so a pass is a window, never
// a full view of the publisher: it always reports itself truncated
// (feed_window) and is never reconciled. Listings end at their closing
// date, and posts already closed are not emitted.
package pdfadverts

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/content"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/pdftext"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// TruncatedFeedWindow is the completeness reason of every pass: the index
// lists only the newest documents.
const TruncatedFeedWindow = "feed_window"

// Document outcomes (metric labels).
const (
	DocParsed      = "parsed"
	DocScanned     = "scanned"
	DocTooLarge    = "too_large"
	DocMalformed   = "malformed"
	DocNotPDF      = "not_pdf"
	DocFetchFailed = "fetch_failed"
	DocClosed      = "closed" // robots.txt or terms refused it
	DocNoPosts     = "no_posts"
	// DocIndexEmpty counts a pass whose index yielded no document: the
	// publisher has nothing up, or a hop (a link pattern, a scope tied to
	// a page builder's element id) no longer matches its page.
	DocIndexEmpty = "index_empty"
)

// PostEmitted is the post outcome of an emitted post; the others are the
// Problem* values.
const PostEmitted = "emitted"

// Fetcher is the HTTP surface the connector needs (httpx.Client).
type Fetcher interface {
	Get(ctx context.Context, url string, headers map[string]string) ([]byte, int, error)
}

// Extractor turns PDF bytes into page texts (pdftext.Extract).
type Extractor func(ctx context.Context, data []byte, lim pdftext.Limits) ([]string, error)

// Connector crawls the pdf_adverts sources.
type Connector struct {
	client   Fetcher
	limiter  *httpx.HostLimiter
	profiles Profiles
	extract  Extractor
	now      func() time.Time
}

// Option configures a Connector.
type Option func(*Connector)

// WithHostLimiter paces every request on the crawler's per-host limiter.
func WithHostLimiter(l *httpx.HostLimiter) Option { return func(c *Connector) { c.limiter = l } }

// WithProfiles replaces the bundled profiles (tests).
func WithProfiles(p Profiles) Option { return func(c *Connector) { c.profiles = p } }

// WithClock replaces the clock closing dates are judged by (tests).
func WithClock(now func() time.Time) Option { return func(c *Connector) { c.now = now } }

// New returns the connector. client must be the crawler's shared client
// (honest User-Agent, robots.txt and the terms deny list on every fetch).
// The bundled profiles are validated here: a broken profile fails startup.
func New(client Fetcher, opts ...Option) (*Connector, error) {
	c := &Connector{client: client, extract: pdftext.Extract, now: time.Now}
	for _, o := range opts {
		o(c)
	}
	if c.profiles == nil {
		p, err := LoadProfiles()
		if err != nil {
			return nil, err
		}
		c.profiles = p
	}
	return c, nil
}

// Type returns the SourceType this connector handles.
func (c *Connector) Type() domain.SourceType { return domain.SourcePDFAdverts }

// cursor is the resume state between crawl slices.
type cursor struct {
	V int `json:"v"`
	// Discovered: the index was read; Pending holds the documents still to
	// read, in index order.
	Discovered bool     `json:"discovered"`
	Pending    []string `json:"pending,omitempty"`
	Read       int      `json:"read"`
	// Docs and Posts count outcomes over the pass.
	Docs  map[string]int `json:"docs,omitempty"`
	Posts map[string]int `json:"posts,omitempty"`
}

const cursorVersion = 1

// Crawl starts a pass over the source's publisher.
func (c *Connector) Crawl(_ context.Context, src domain.Source) connectors.CrawlIterator {
	it := &iter{c: c, src: src, cur: cursor{V: cursorVersion}}
	p, ok := c.profiles[src.BaseURL]
	if !ok {
		it.err = fmt.Errorf("pdf_adverts: no profile for base_url %q", src.BaseURL)
		return it
	}
	it.p = p
	return it
}

// CrawlResume continues a pass from an earlier slice's cursor. An unreadable
// cursor starts a new pass (every pass is a window, so nothing is lost but
// the repeat requests).
func (c *Connector) CrawlResume(ctx context.Context, src domain.Source, cp *connectors.CheckpointState) connectors.CrawlIterator {
	it, _ := c.Crawl(ctx, src).(*iter)
	if cp == nil || len(cp.Cursor) == 0 || it.err != nil {
		return it
	}
	var cur cursor
	if err := json.Unmarshal(cp.Cursor, &cur); err != nil || cur.V != cursorVersion || !it.docsAllowed(cur.Pending) {
		util.Log(ctx).WithField("source_id", src.ID).Warn("pdf_adverts: run cursor unreadable; starting a new pass")
		return it
	}
	it.cur = cur
	return it
}

type iter struct {
	c    *Connector
	src  domain.Source
	p    *Profile
	cur  cursor
	done bool

	jobs       []domain.ExternalOpportunity
	raw        []byte
	httpStatus int
	err        error
}

// docsAllowed reports whether every pending URL is one the profile's last
// hop could have chosen (a cursor cannot steer the crawler elsewhere).
func (it *iter) docsAllowed(docs []string) bool {
	last := it.p.c.hops[len(it.p.c.hops)-1]
	for _, d := range docs {
		if !last.link.MatchString(matchForm(d)) {
			return false
		}
	}
	return len(docs) <= maxDocumentsPerPass
}

func (it *iter) get(ctx context.Context, u string, accept string) ([]byte, int, error) {
	iv := it.p.interval()
	if err := it.c.limiter.Wait(ctx, u, iv); err != nil {
		return nil, 0, err
	}
	ctx = httpx.WithHostLimit(ctx, it.c.limiter, iv)
	return it.c.client.Get(ctx, u, map[string]string{"Accept": accept})
}

// Next reads the index on the first page of a pass, then one document per
// page.
func (it *iter) Next(ctx context.Context) bool {
	if it.err != nil || it.done {
		return false
	}
	it.jobs, it.raw = nil, nil
	if !it.cur.Discovered {
		docs, err := it.discover(ctx)
		if err != nil {
			it.err = err
			return false
		}
		it.cur.Discovered, it.cur.Pending = true, docs
		log := util.Log(ctx).WithField("source_id", it.src.ID).WithField("profile", it.p.ID).
			WithField("documents", len(docs))
		if len(docs) == 0 {
			it.countDoc(DocIndexEmpty)
			log.Warn("pdf_adverts: index yielded no documents; the profile's hops may no longer match the page")
			it.done = true
			return true
		}
		log.Info("pdf_adverts: index read")
		return true
	}
	if len(it.cur.Pending) == 0 {
		it.done = true
		return false
	}
	doc := it.cur.Pending[0]
	if !it.readDocument(ctx, doc) {
		return false
	}
	it.cur.Pending = it.cur.Pending[1:]
	it.cur.Read++
	if len(it.cur.Pending) == 0 {
		it.done = true
		it.logPass(ctx)
	}
	return true
}

// discover walks the profile's hops from the base URL to the documents.
func (it *iter) discover(ctx context.Context) ([]string, error) {
	pages := []string{it.p.BaseURL}
	for i, hop := range it.p.c.hops {
		var next []string
		seen := map[string]bool{}
		for _, pg := range pages {
			body, status, err := it.get(ctx, pg, "text/html,application/xhtml+xml")
			it.raw, it.httpStatus = body, status
			if err == nil && status != http.StatusOK {
				err = fmt.Errorf("status %d", status)
			}
			if err != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				// The index itself, or any page when the host is closed to
				// us or rate-limiting: the pass cannot go on. (The crawl
				// handler turns a robots.txt or terms refusal into a
				// waiting source and a 429 into a back-off.)
				if i == 0 || closed(err) || errors.Is(err, crawlpolicy.ErrRateLimited) {
					return nil, fmt.Errorf("pdf_adverts %s: %w", pg, err)
				}
				util.Log(ctx).WithError(err).WithField("url", pg).Warn("pdf_adverts: listing page failed; skipped")
				continue
			}
			links, err := selectLinks(body, pg, hop)
			if err != nil {
				return nil, fmt.Errorf("pdf_adverts %s: %w", pg, err)
			}
			for _, l := range links {
				if !seen[l] {
					seen[l] = true
					next = append(next, l)
				}
			}
		}
		pages = next
	}
	if len(pages) > maxDocumentsPerPass {
		pages = pages[:maxDocumentsPerPass]
	}
	return pages, nil
}

// selectLinks returns the page's links the hop selects, in page order,
// at most hop.max. A link is an anchor's href or an embedded document
// (object data, embed or iframe src: a PDF shown in the page), resolved
// against the page's <base href> when it has one.
func selectLinks(body []byte, pageURL string, hop compiledHop) ([]string, error) {
	base, err := url.Parse(pageURL)
	if err != nil {
		return nil, fmt.Errorf("parse page url: %w", err)
	}
	dom, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("parse page: %w", err)
	}
	if href, ok := dom.Find("base[href]").First().Attr("href"); ok {
		if b, err := url.Parse(strings.TrimSpace(href)); err == nil {
			base = base.ResolveReference(b)
		}
	}
	var out []string
	seen := map[string]bool{}
	within := dom.Selection
	if hop.scope != "" {
		within = dom.Find(hop.scope)
	}
	within.Find("a[href], object[data], embed[src], iframe[src]").EachWithBreak(func(_ int, el *goquery.Selection) bool {
		var raw string
		for _, attr := range []string{"href", "data", "src"} {
			if v, ok := el.Attr(attr); ok {
				raw = v
				break
			}
		}
		ref, err := url.Parse(strings.TrimSpace(raw))
		if err != nil {
			return true
		}
		u := base.ResolveReference(ref)
		u.Fragment = ""
		if u.Scheme != "https" && u.Scheme != "http" {
			return true
		}
		abs := u.String()
		m := matchForm(abs)
		if seen[abs] || !hop.link.MatchString(m) || hop.exclude != nil && hop.exclude.MatchString(m) {
			return true
		}
		seen[abs] = true
		out = append(out, abs)
		return len(out) < hop.max
	})
	return out, nil
}

// matchForm is the form of a URL patterns are matched against: its path
// unescaped ("PSV CIRCULAR 43 of 2026.pdf", not "PSV%20CIRCULAR…").
func matchForm(u string) string {
	if s, err := url.PathUnescape(u); err == nil {
		return s
	}
	return u
}

func closed(err error) bool {
	return errors.Is(err, robots.ErrDisallowed) || errors.Is(err, robots.ErrUnreachable) || errors.Is(err, crawlpolicy.ErrTermsForbidden)
}

// readDocument fetches, extracts and parses one document into it.jobs. It
// reports false when the pass must stop (it.err set): the document stays
// pending, so a resumed run reads it again.
func (it *iter) readDocument(ctx context.Context, docURL string) bool {
	log := util.Log(ctx).WithField("source_id", it.src.ID).WithField("profile", it.p.ID).WithField("document", docURL)
	body, status, err := it.get(ctx, docURL, "application/pdf")
	it.httpStatus = status
	switch {
	case ctx.Err() != nil:
		it.err = ctx.Err()
		return false
	case err != nil && errors.Is(err, crawlpolicy.ErrRateLimited):
		it.err = fmt.Errorf("pdf_adverts %s: %w", docURL, err)
		return false
	case err != nil && errors.Is(err, httpx.ErrBodyTooLarge):
		it.countDoc(DocTooLarge)
		log.WithError(err).Warn("pdf_adverts: document over the client's body cap; skipped")
		return true
	case err != nil && closed(err):
		it.countDoc(DocClosed)
		log.WithError(err).Warn("pdf_adverts: document closed to the crawler; skipped")
		return true
	case err != nil || status != http.StatusOK:
		it.countDoc(DocFetchFailed)
		log.WithError(err).WithField("status", status).Warn("pdf_adverts: document fetch failed; skipped")
		return true
	case len(body) > maxDocumentBytes:
		it.countDoc(DocTooLarge)
		log.WithField("bytes", len(body)).Warn("pdf_adverts: document over the size cap; skipped")
		return true
	case !bytes.HasPrefix(bytes.TrimLeft(body, " \t\r\n"), []byte("%PDF-")):
		it.countDoc(DocNotPDF)
		log.Warn("pdf_adverts: document is not a PDF; skipped")
		return true
	}

	pages, err := it.c.extract(ctx, body, documentLimits(it.p))
	switch {
	case err == nil:
	case ctx.Err() != nil:
		it.err = ctx.Err()
		return false
	case errors.Is(err, pdftext.ErrBusy):
		// Not the document's fault: retry it on a later slice.
		it.err = fmt.Errorf("pdf_adverts %s: %w", docURL, err)
		return false
	case errors.Is(err, pdftext.ErrTooLarge):
		it.countDoc(DocTooLarge)
		log.WithError(err).Warn("pdf_adverts: document over the parse limits; skipped")
		return true
	default:
		it.countDoc(DocMalformed)
		log.WithError(err).Warn("pdf_adverts: document unreadable; skipped")
		return true
	}

	doc := parseDocument(pages, docURL, it.p, it.c.now())
	switch {
	case doc.Scanned:
		it.countDoc(DocScanned)
		log.Info("pdf_adverts: scanned document (no text layer); skipped")
		return true
	case len(doc.Posts) == 0:
		// Layout drift, or a document that is not an advert: alert on it.
		it.countDoc(DocNoPosts)
		log.Warn("pdf_adverts: no posts found in the document")
		return true
	}
	it.countDoc(DocParsed)
	for _, post := range doc.Posts {
		outcome := PostEmitted
		if post.Problem != "" {
			outcome = post.Problem
		} else {
			it.jobs = append(it.jobs, it.listing(doc, post))
		}
		it.countPost(outcome)
	}
	log.WithField("posts", len(doc.Posts)).WithField("emitted", len(it.jobs)).
		WithField("advert_ref", doc.AdvertRef).Info("pdf_adverts: document read")
	return true
}

func (it *iter) listing(doc Document, post Post) domain.ExternalOpportunity {
	page := doc.URL + "#page=" + strconv.Itoa(post.Page)
	closing := post.Closing.UTC()
	attrs := map[string]any{
		"advert_document": doc.URL,
		"advert_page":     post.Page,
		"advert_ref":      doc.AdvertRef,
		"post_number":     post.Number,
	}
	if post.Industry != "" {
		attrs["industry"] = post.Industry
	}
	if post.Positions > 0 {
		attrs["positions"] = post.Positions
	}
	if post.Grade != "" {
		attrs["grade"] = post.Grade
	}
	if post.Reference != "" {
		attrs["reference"] = post.Reference
	}
	if post.Salary != "" {
		attrs["salary_text"] = post.Salary
	}
	if post.Contract {
		attrs["employment_type"] = "contract"
	}
	opp := domain.ExternalOpportunity{
		Kind:          "job",
		SourceID:      it.src.ID,
		ExternalID:    post.ExternalID,
		SourceURL:     page,
		ApplyURL:      page,
		Title:         post.Title,
		Description:   post.Description,
		HowToApply:    post.HowToApply,
		IssuingEntity: post.Employer,
		LocationText:  post.Location,
		AnchorLocation: &domain.Location{
			Country: it.p.Country,
		},
		Deadline:   &closing,
		Source:     domain.SourcePDFAdverts,
		Attributes: attrs,
	}
	if post.Location != "" && len(post.Location) <= 40 && !strings.ContainsAny(post.Location, ",;/") {
		opp.AnchorLocation.City = post.Location
	}
	return opp
}

func (it *iter) countDoc(outcome string) {
	if it.cur.Docs == nil {
		it.cur.Docs = map[string]int{}
	}
	it.cur.Docs[outcome]++
	telemetry.RecordPDFAdvertDocument(it.p.ID, outcome)
}

func (it *iter) countPost(outcome string) {
	if it.cur.Posts == nil {
		it.cur.Posts = map[string]int{}
	}
	it.cur.Posts[outcome]++
	telemetry.RecordPDFAdvertPost(it.p.ID, outcome)
}

func (it *iter) logPass(ctx context.Context) {
	util.Log(ctx).WithField("source_id", it.src.ID).WithField("profile", it.p.ID).
		WithField("documents", it.cur.Docs).WithField("posts", it.cur.Posts).Info("pdf_adverts: pass read")
}

func (it *iter) Items() []domain.ExternalOpportunity { return it.jobs }
func (it *iter) RawPayload() []byte                  { return it.raw }
func (it *iter) HTTPStatus() int                     { return it.httpStatus }
func (it *iter) Err() error                          { return it.err }
func (it *iter) Content() *content.Extracted         { return nil }

// Cursor is the pass's resume state.
func (it *iter) Cursor() json.RawMessage {
	b, err := json.Marshal(it.cur)
	if err != nil {
		return nil
	}
	return b
}

// Checkpoint is the resume state the crawl handler persists after each page.
func (it *iter) Checkpoint() *connectors.CheckpointState {
	cp := &connectors.CheckpointState{Cursor: it.Cursor(), PageIdx: it.cur.Read}
	if it.p != nil {
		cp.LastURL = it.p.BaseURL
	}
	return cp
}

// Exhausted reports that the page just returned was the pass's last.
func (it *iter) Exhausted() bool { return it.done && it.err == nil }

// Completeness: a pass never vouches for the whole publisher (see the
// package comment), so listings are never taken down by reconcile; their
// closing dates end them.
func (it *iter) Completeness() (bool, string) {
	switch {
	case it.err != nil:
		return false, "error"
	case !it.done:
		return false, "not_exhausted"
	}
	return false, TruncatedFeedWindow
}

var (
	_ connectors.ResumableConnector     = (*Connector)(nil)
	_ connectors.CheckpointableIterator = (*iter)(nil)
	_ connectors.ExhaustibleIterator    = (*iter)(nil)
	_ connectors.CompletenessReporter   = (*iter)(nil)
)

// documentLimits bound the parse of one of the profile's documents.
func documentLimits(p *Profile) pdftext.Limits {
	return pdftext.Limits{
		MaxFileBytes: maxDocumentBytes,
		MaxPages:     p.MaxPages,
		MaxTextBytes: maxDocumentText,
		Layout:       p.layout(),
		CPUSeconds:   documentCPUSeconds,
		WallClock:    documentWallClock,
	}
}

func (p *Profile) layout() pdftext.Layout {
	switch p.Layout {
	case "plain":
		return pdftext.LayoutPlain
	case "positioned":
		return pdftext.LayoutPositioned
	default:
		return pdftext.LayoutRows
	}
}
