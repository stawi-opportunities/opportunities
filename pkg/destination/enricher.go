package destination

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

// Outcomes of one enrichment.
const (
	// OutcomeMerged: the destination is the listing's job; its fields win.
	OutcomeMerged = "merged"
	// OutcomeClosed: the destination says the job is closed or gone (seen
	// twice in a row). Recorded as a signal only: the listing's status is
	// never changed by enrichment.
	OutcomeClosed = "closed"
	// OutcomeClosing: first closed sighting, re-checked before acting.
	OutcomeClosing = "closing"
	// OutcomeMismatch: the destination is another job; nothing is merged.
	OutcomeMismatch = "mismatch"
	// OutcomeNoDestination: no link leads off the board (or it needs a
	// board login).
	OutcomeNoDestination = "no_destination"
	// OutcomeDirect: the listing already points at an ATS or employer page.
	OutcomeDirect = "direct"
	// OutcomeTrap: a challenge, login wall, JS shell or crawler trap.
	OutcomeTrap = "trap"
	// OutcomeBlocked: the host refused us (403/429) or robots.txt forbids.
	OutcomeBlocked = "blocked"
	// OutcomeUnreachable: network failure or a 5xx.
	OutcomeUnreachable = "unreachable"
	// OutcomeRestricted: the listing's source attaches reuse terms to it
	// (link-back, no redistribution); it is not enriched.
	OutcomeRestricted = "restricted"
	// OutcomeRateLimited: a host answered 429 (or is cooling down from
	// one); re-checked after its Retry-After, no failure counted.
	OutcomeRateLimited = "rate_limited"
	// OutcomeNoContent: the destination was reached but holds no job text.
	OutcomeNoContent = "no_content"
)

// Listing is one catalogue listing to enrich.
type Listing struct {
	CanonicalID string
	Title       string
	Company     string
	// ListingURLs are the boards' apply URLs (active lineage), most
	// recently seen first.
	ListingURLs []string
	ListingKey  string
	// Description is the current public description; DescriptionRaw the
	// held text waiting for the how-to-apply peel; PeelMark its marker.
	Description    string
	DescriptionRaw string
	PeelMark       string
	Status         string
	Country        string
	City           string
	Region         string
	Deadline       *time.Time
	AmountMin      float64
	AmountMax      float64
	Currency       string
	// Attributes is the row's attributes JSON.
	Attributes []byte
	// Prior is the last enrichment of this listing (zero for a new one).
	Prior Prior
}

// Prior is the stored state of the previous enrichment.
type Prior struct {
	Status          string
	ListingKey      string
	DescriptionHash string
	ClosedSightings int
	Attempts        int
}

// Result is what one enrichment found.
type Result struct {
	Outcome string
	// Reason details the outcome (a trap reason, a mismatch field, ...).
	Reason string
	// DestinationURL is the destination page reached; ApplyURL the clean
	// public apply URL to store (empty when it should not change).
	DestinationURL string
	ApplyURL       string
	Posting        *Posting
	// BlockedDomain is the registrable domain that refused us.
	BlockedDomain string
	// RetryAfter is how long a rate-limited host asked to be left alone.
	RetryAfter time.Duration
	FetchedAt  time.Time
}

// Method is the posting's extraction method, or "".
func (r Result) Method() string {
	if r.Posting == nil {
		return ""
	}
	return r.Posting.Method
}

// EnricherConfig bounds the enricher.
type EnricherConfig struct {
	// MaxCandidates is how many apply links on a board page are followed.
	MaxCandidates int
	// MinDescriptionRunes: a destination description shorter than this is
	// not used.
	MinDescriptionRunes int
	// LLMMaxPerTick caps LLM extractions per Tick (0 disables them).
	LLMMaxPerTick int
}

// Enricher resolves and reads a listing's destination.
type Enricher struct {
	fetch *Fetcher
	cfg   EnricherConfig
	llm   LLMExtractor
	// llmContext marks an LLM call's context with its scheduling priority
	// (background); nil leaves ctx as is.
	llmContext func(context.Context) context.Context
	llmBudget  atomic.Int64
	llmSlot    chan struct{}
	now        func() time.Time
}

// NewEnricher builds an Enricher. llm may be nil (no LLM fallback);
// llmContext tags LLM calls (extraction background priority).
func NewEnricher(f *Fetcher, llm LLMExtractor, llmContext func(context.Context) context.Context, cfg EnricherConfig) *Enricher {
	if cfg.MaxCandidates <= 0 {
		cfg.MaxCandidates = 2
	}
	if cfg.MinDescriptionRunes <= 0 {
		cfg.MinDescriptionRunes = jobqueue.MinPeelRunes
	}
	e := &Enricher{fetch: f, cfg: cfg, llm: llm, llmContext: llmContext, llmSlot: make(chan struct{}, 1), now: time.Now}
	e.ResetLLMBudget()
	return e
}

// ResetLLMBudget restores the per-tick LLM allowance.
func (e *Enricher) ResetLLMBudget() { e.llmBudget.Store(int64(e.cfg.LLMMaxPerTick)) }

func (e *Enricher) stop(err error, res *Result) Result {
	var se *StopError
	if !errors.As(err, &se) {
		res.Outcome, res.Reason = OutcomeUnreachable, "error"
		return *res
	}
	switch se.Kind {
	case StopTrap:
		res.Outcome, res.Reason = OutcomeTrap, se.Reason
	case StopRobots:
		res.Outcome, res.Reason, res.BlockedDomain = OutcomeBlocked, "robots", RegistrableDomain(se.URL)
	case StopTerms:
		res.Outcome, res.Reason, res.BlockedDomain = OutcomeBlocked, "terms", RegistrableDomain(se.URL)
	case StopRateLimited:
		res.Outcome, res.Reason, res.RetryAfter = OutcomeRateLimited, se.Reason, se.RetryAfter
		res.BlockedDomain = RegistrableDomain(se.URL)
	default:
		res.Outcome, res.Reason = OutcomeUnreachable, se.Reason
	}
	return *res
}

// Enrich finds the listing's destination and reads the job from it. It
// never writes; the Store applies the result.
func (e *Enricher) Enrich(ctx context.Context, l Listing) (Result, error) {
	res := Result{FetchedAt: e.now().UTC()}
	if len(l.ListingURLs) == 0 {
		res.Outcome, res.Reason = OutcomeNoDestination, "no_listing_url"
		return res, nil
	}
	start := l.ListingURLs[0]
	if IsATSURL(start) {
		res.Outcome, res.Reason = OutcomeDirect, "ats"
		return res, nil
	}
	board := RegistrableDomain(start)
	page, err := e.fetch.Fetch(ctx, start, "")
	if err != nil {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return e.stop(err, &res), nil
	}
	dest := page
	if RegistrableDomain(page.URL) == board {
		// Still on the board: find its link to the employer.
		if r, done := boardStatus(page, &res); done {
			return r, nil
		}
		d := parseDoc(page)
		if trap := detectTrap(page, d); trap != "" {
			res.Outcome, res.Reason = OutcomeTrap, "board_"+trap
			return res, nil
		}
		cands, loginOnly := applyCandidates(d, board)
		dest = nil
		var lastErr error
		for i, c := range cands {
			if i >= e.cfg.MaxCandidates {
				break
			}
			p, ferr := e.fetch.Fetch(ctx, c.url, "")
			if ferr != nil {
				if ctx.Err() != nil {
					return res, ctx.Err()
				}
				lastErr = ferr
				continue
			}
			if RegistrableDomain(p.URL) != board && !isNonDestination(hostOf(p.URL)) {
				dest = p
				break
			}
		}
		if dest == nil {
			if lastErr != nil {
				return e.stop(lastErr, &res), nil
			}
			res.Outcome, res.Reason = OutcomeNoDestination, "none"
			if loginOnly {
				res.Reason = "board_login"
			}
			return res, nil
		}
	}
	return e.readDestination(ctx, l, dest, res)
}

// boardStatus ends the enrichment when the board page itself failed. The
// board's own 404 is the reconcile/expiry sweeps' business, not ours.
func boardStatus(p *Page, res *Result) (Result, bool) {
	switch {
	case p.Status == http.StatusOK:
		return *res, false
	case p.Status == http.StatusForbidden || p.Status == http.StatusTooManyRequests:
		res.Outcome, res.Reason, res.BlockedDomain = OutcomeBlocked, "board_http_"+strconv.Itoa(p.Status), RegistrableDomain(p.URL)
	case p.Status >= 500:
		res.Outcome, res.Reason = OutcomeUnreachable, "board_http_"+strconv.Itoa(p.Status)
	default:
		res.Outcome, res.Reason = OutcomeNoDestination, "board_http_"+strconv.Itoa(p.Status)
	}
	return *res, true
}

func (e *Enricher) readDestination(ctx context.Context, l Listing, page *Page, res Result) (Result, error) {
	res.DestinationURL = page.URL
	du, _ := url.Parse(page.URL)
	d := parseDoc(page)
	trap := ""
	if page.Status == http.StatusOK || page.Status == http.StatusForbidden || page.Status == http.StatusServiceUnavailable {
		trap = detectTrap(page, d)
	}
	if trap == TrapChallenge || trap == TrapCaptcha {
		res.Outcome, res.Reason, res.BlockedDomain = OutcomeTrap, trap, RegistrableDomain(page.URL)
		return res, nil
	}
	switch {
	case page.Status == http.StatusNotFound || page.Status == http.StatusGone:
		// A gone posting on the employer's own site or ATS: the employer took
		// the job down. A 404 elsewhere (an expired tracker or redirector, a
		// third site) says nothing about the job.
		if du != nil && ownedByEmployer(l, du) {
			return e.closed(l, res, "http_"+strconv.Itoa(page.Status)), nil
		}
		res.Outcome, res.Reason = OutcomeNoContent, "http_"+strconv.Itoa(page.Status)+"_unowned"
		return res, nil
	case page.Status == http.StatusForbidden || page.Status == http.StatusTooManyRequests:
		res.Outcome, res.Reason, res.BlockedDomain = OutcomeBlocked, "http_"+strconv.Itoa(page.Status), RegistrableDomain(page.URL)
		return res, nil
	case page.Status >= 500 || page.Status != http.StatusOK:
		res.Outcome, res.Reason = OutcomeUnreachable, "http_"+strconv.Itoa(page.Status)
		return res, nil
	}
	if du != nil && strings.Contains(du.Host, "greenhouse.io") && du.Query().Get("error") == "true" {
		// Greenhouse sends a closed job's link to the board with ?error=true.
		return e.closed(l, res, "greenhouse_error_redirect"), nil
	}

	posting, apiGone, err := e.fromATS(ctx, du)
	if err != nil && ctx.Err() != nil {
		return res, ctx.Err()
	}
	if posting == nil {
		if trap != "" {
			res.Outcome, res.Reason = OutcomeTrap, trap
			if trap == TrapLogin {
				res.BlockedDomain = RegistrableDomain(page.URL)
			}
			return res, nil
		}
		posting = e.fromPage(ctx, l, d)
	}
	if posting == nil {
		if closedSignal(d) != "" && pageIsListing(l, d) {
			return e.closed(l, res, "page_text"), nil
		}
		if apiGone {
			return e.closed(l, res, "ats_posting_gone"), nil
		}
		res.Outcome, res.Reason = OutcomeNoContent, "no_posting"
		return res, nil
	}

	host, path := "", ""
	if du != nil {
		host, path = du.Hostname(), du.Path
	}
	m := matchListing(l.Title, l.Company, posting, host, path, d.text)
	if !m.OK {
		if posting.Method == MethodReadable || posting.Method == MethodLLM {
			// An unstructured page that is not this job (a careers index, a
			// landing page) is no evidence the destination changed.
			res.Outcome, res.Reason = OutcomeNoContent, "unmatched_page"
			return res, nil
		}
		res.Outcome, res.Reason, res.Posting = OutcomeMismatch, m.Reason, posting
		return res, nil
	}
	res.Posting = posting
	now := e.now()
	switch {
	case posting.Closed:
		return e.closed(l, res, posting.ClosedReason), nil
	case posting.Deadline != nil && posting.Deadline.Before(now.Add(-24*time.Hour)) && closedSignal(d) != "":
		// A past validThrough alone is often a stale template value; with the
		// page saying the job is closed it confirms it.
		return e.closed(l, res, "valid_through_past"), nil
	case posting.Method == MethodReadable || posting.Method == MethodLLM:
		// Unstructured pages: the closed notice is the page text.
		if closedSignal(d) != "" {
			return e.closed(l, res, "page_text"), nil
		}
	}
	res.Outcome = OutcomeMerged
	res.ApplyURL = e.applyURL(page.URL, posting, RegistrableDomain(firstURL(l.ListingURLs)))
	return res, nil
}

// fromATS reads the posting from its ATS's public API. apiGone: the API
// answered that the posting is not on the board.
func (e *Enricher) fromATS(ctx context.Context, du *url.URL) (*Posting, bool, error) {
	if du == nil {
		return nil, false, nil
	}
	api := detectATSAPI(du)
	if api == nil {
		return nil, false, nil
	}
	ap, err := e.fetch.FetchAPI(ctx, api.URL, api.Accept)
	if err != nil {
		return nil, false, err
	}
	if ap.Status == http.StatusNotFound || ap.Status == http.StatusGone {
		return nil, true, nil
	}
	if ap.Status != http.StatusOK {
		return nil, false, nil
	}
	p, found, perr := api.Parse(ap.Body, api.ID)
	if perr != nil {
		return nil, false, nil //nolint:nilerr // an unreadable API answer falls back to the page
	}
	if !found {
		return nil, true, nil
	}
	if utf8Len(p.DescriptionText()) < e.cfg.MinDescriptionRunes && !p.Closed {
		return nil, false, nil
	}
	return p, false, nil
}

// fromPage reads the posting from the page: JSON-LD, then microdata, then
// the readable main content, then (bounded) the LLM.
func (e *Enricher) fromPage(ctx context.Context, l Listing, d *doc) *Posting {
	enough := func(p *Posting) bool {
		return p != nil && utf8Len(p.DescriptionText()) >= e.cfg.MinDescriptionRunes
	}
	if p := fromJSONLD(d.raw, l.Title); enough(p) || (p != nil && p.Deadline != nil && p.Deadline.Before(e.now())) {
		return p
	}
	if p := fromMicrodata(d); enough(p) {
		return p
	}
	if p := fromReadable(d); enough(p) {
		return p
	}
	if e.llm == nil || len(d.text) < 400 {
		return nil
	}
	if e.llmBudget.Add(-1) < 0 {
		return nil
	}
	select {
	case e.llmSlot <- struct{}{}:
	case <-ctx.Done():
		return nil
	}
	defer func() { <-e.llmSlot }()
	lctx := ctx
	if e.llmContext != nil {
		lctx = e.llmContext(ctx)
	}
	p, err := fromLLM(lctx, e.llm, d)
	if err != nil || !enough(p) {
		return nil
	}
	return p
}

// closed reports a closed destination. The first sighting is only
// "closing": the listing is closed when the next check, hours later, sees
// the same (a deploy, an outage or a moved page must not take a live job
// down).
func (e *Enricher) closed(l Listing, res Result, reason string) Result {
	res.Reason = reason
	// Earlier sightings count only for the same board lineage: a listing the
	// board re-posted elsewhere starts the two-sighting rule again.
	same := l.Prior.ListingKey == "" || l.Prior.ListingKey == l.ListingKey
	if same && (l.Prior.ClosedSightings >= 1 || l.Prior.Status == OutcomeClosed) {
		res.Outcome = OutcomeClosed
	} else {
		res.Outcome = OutcomeClosing
	}
	return res
}

// applyURL is the clean public apply URL: the posting's own URL when it is
// on the destination's site, else the destination page.
func (e *Enricher) applyURL(pageURL string, p *Posting, board string) string {
	if p != nil && p.ApplyURL != "" {
		if c := CleanURLFrom(p.ApplyURL, board); c != "" && RegistrableDomain(c) == RegistrableDomain(pageURL) {
			return c
		}
	}
	return CleanURLFrom(pageURL, board)
}

func firstURL(urls []string) string {
	if len(urls) == 0 {
		return ""
	}
	return urls[0]
}

// ownedByEmployer reports whether u is on a known ATS or on a host that
// carries the listing's employer name.
func ownedByEmployer(l Listing, u *url.URL) bool {
	return atsName(u.Hostname()) != "" || companyInHost(l.Company, u.Hostname(), u.Path)
}

// pageIsListing reports whether the page is about the listing's job: its
// title (og:title, h1 or <title>) matches the listing's.
func pageIsListing(l Listing, d *doc) bool {
	return titleSimilarity(l.Title, d.title()) >= titleMatchMin
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func utf8Len(s string) int { return len([]rune(s)) }
