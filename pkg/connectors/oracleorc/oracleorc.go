// Package oracleorc crawls an Oracle Recruiting Cloud (Oracle HCM Candidate
// Experience) career site through the public REST resources its own page
// calls, without login:
//
//   - recruitingCEJobRequisitions with the findReqs finder lists the
//     requisition summaries (offset and limit sit inside the finder; the
//     total is TotalJobsCount);
//   - recruitingCEJobRequisitionDetails with the ById finder returns one
//     requisition's full description, dates and locations.
//
// A pass first reads the whole requisition list (overlapping pages, a
// bounded step per page of the run), keeps the requisitions in the market
// (pkg/market, East Africa first, or remote and open to Africa), then
// fetches their details a batch per page, resuming across slices from the
// cursor.
package oracleorc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/content"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/market"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

const (
	// listPageSize is how many requisitions one list request asks for.
	listPageSize = 100
	// maxRequisitions caps the list snapshot: a board that keeps answering
	// or misreports its total cannot hold a pass forever.
	maxRequisitions = 3000
	// detailBatch is how many requisition details one page fetches.
	detailBatch = 10
	// hostInterval is the minimum spacing of requests to one Oracle pod.
	// The pod is the whole host ({pod}.fa.{region}.oraclecloud.com, or a
	// newer {pod}.fa.ocs.oraclecloud.com): one pod can serve several
	// employers' sites (estm serves UNDP, UN Women, UNFPA, WMO, IARC and
	// ICAO), which therefore share this pace, while "fa.em2" or "fa.ocs" is
	// a region or the whole service, not one backend. robots.txt is 404 on
	// every ORC host seen, so there is no Crawl-delay to honour; this is
	// our own pace.
	hostInterval = 2 * time.Second
	// listMaxSpan bounds the list phase in wall-clock time. The overlap and
	// count checks catch any one change to the list between two requests,
	// but several offsetting changes (a row closing above a page boundary,
	// another moving above it, a third opening below it) can slip past;
	// the longer the list is spread over slices, the likelier that is, so a
	// list that took longer than this is not trusted as a full view.
	listMaxSpan = 10 * time.Minute
	// listPagesPerStep and listStepBudget bound one Next of the list phase:
	// a large board is listed over several pages of the run (each one
	// checkpointed, so the handler can yield between them) instead of in
	// one call that could outlive the slice and its lease.
	listPagesPerStep = 10
	listStepBudget   = 45 * time.Second
)

// Truncation reasons: why a pass did not observe the whole board.
const (
	TruncatedListChanged   = "list_changed"   // TotalJobsCount moved between list pages
	TruncatedListUnstable  = "list_unstable"  // a requisition appeared on two list pages
	TruncatedCountMismatch = "count_mismatch" // distinct requisitions read != TotalJobsCount
	TruncatedEmptyBoard    = "empty_board"    // the board listed nothing at all
	TruncatedListFailed    = "list_page_failed"
	TruncatedPageClosed    = "page_closed" // a later list page closed by robots.txt or terms
	TruncatedMaxItems      = "max_requisitions"
	TruncatedDetailFetch   = "detail_fetch_failed"
	TruncatedDetailMissing = "detail_missing" // the detail answered without the requisition
	TruncatedDetailClosed  = "detail_closed"  // robots.txt or terms refused a detail
	TruncatedRateLimited   = "rate_limited"   // the host answered 429
	TruncatedBadCursor     = "bad_cursor"
	// TruncatedLocationUnknown: a requisition gave no country and is not
	// remote, so whether it belongs to the market cannot be told.
	TruncatedLocationUnknown = "location_unknown"
	TruncatedBadID           = "bad_requisition_id"
	// TruncatedLocationsMissing: a list row came without its
	// secondaryLocations, so a market location could be missed.
	TruncatedLocationsMissing = "locations_missing"
	// TruncatedListSlow: the list phase spanned more than listMaxSpan.
	TruncatedListSlow = "list_slow"
)

// Connector crawls Oracle Recruiting Cloud career sites.
type Connector struct {
	client  *httpx.Client
	limiter *httpx.HostLimiter
}

// Option configures a Connector.
type Option func(*Connector)

// WithHostLimiter paces every request on the crawler's per-host limiter.
func WithHostLimiter(l *httpx.HostLimiter) Option {
	return func(c *Connector) { c.limiter = l }
}

// New returns an Oracle Recruiting Cloud connector. client must be the
// crawler's shared client (honest User-Agent, robots.txt on every fetch).
func New(client *httpx.Client, opts ...Option) *Connector {
	c := &Connector{client: client}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Type returns the SourceType this connector handles.
func (c *Connector) Type() domain.SourceType { return domain.SourceOracleORC }

// cursor is the resume state between crawl slices.
type cursor struct {
	V int `json:"v"`
	// Listed: the whole list was read; Pending then holds the market
	// requisitions whose detail is still to be fetched (while listing, the
	// market requisitions found so far).
	Listed  bool     `json:"listed"`
	Pending []string `json:"pending,omitempty"`
	// List progress, for a list read over several pages of the run.
	// Offset: rows of the board consumed; Reported: TotalJobsCount from
	// the first page (nil before it); LastID: the last row read, which the
	// next page must start with; Seen: requisition id → list page it first
	// appeared on.
	Offset   int            `json:"offset,omitempty"`
	Reported *int           `json:"reported,omitempty"`
	LastID   string         `json:"last_id,omitempty"`
	Page     int            `json:"page,omitempty"`
	Seen     map[string]int `json:"seen,omitempty"`
	// ListStarted is when the first list page was requested (Unix seconds).
	ListStarted int64 `json:"list_started,omitempty"`
	Total       int   `json:"total"`
	InScope     int   `json:"in_scope"`
	// Truncated names the first reason the pass is not a full view.
	Truncated string `json:"truncated,omitempty"`
	// Tried / Disallowed count detail fetches attempted and refused by
	// robots.txt over the pass.
	Tried      int `json:"tried"`
	Disallowed int `json:"disallowed"`
}

// cursorVersion 2 added list progress; a version 1 cursor is unreadable.
const cursorVersion = 2

// Crawl starts a pass over the source's career site.
func (c *Connector) Crawl(_ context.Context, src domain.Source) connectors.CrawlIterator {
	it := &iter{client: c.client, limiter: c.limiter, src: src, cur: cursor{V: cursorVersion}, now: time.Now}
	it.board, it.err = ParseBoard(src.BaseURL)
	return it
}

// CrawlResume continues a pass from an earlier slice's cursor. An unreadable
// cursor starts a new pass, which is marked truncated: the earlier slices'
// listings were emitted under a snapshot this pass cannot vouch for.
func (c *Connector) CrawlResume(ctx context.Context, src domain.Source, cp *connectors.CheckpointState) connectors.CrawlIterator {
	it, _ := c.Crawl(ctx, src).(*iter)
	if cp == nil || len(cp.Cursor) == 0 || it.err != nil {
		return it
	}
	var cur cursor
	err := json.Unmarshal(cp.Cursor, &cur)
	switch {
	case err != nil:
	case cur.V != cursorVersion:
		err = fmt.Errorf("cursor version %d, want %d", cur.V, cursorVersion)
	case !validIDs(cur.Pending) || !validIDs(slices.Collect(maps.Keys(cur.Seen))):
		err = errors.New("cursor names an unusable requisition id")
	}
	if err != nil {
		util.Log(ctx).WithError(err).WithField("source_id", src.ID).
			Warn("oracle_orc: run cursor unreadable; starting a new, truncated pass")
		it.cur.Truncated = TruncatedBadCursor
		return it
	}
	it.cur = cur
	return it
}

func validIDs(ids []string) bool {
	for _, id := range ids {
		if !requisitionIDRe.MatchString(id) {
			return false
		}
	}
	return true
}

type location struct {
	Name        string `json:"Name"`
	CountryCode string `json:"CountryCode"`
}

// summary is one row of the requisition list. SecondaryLocations is nil
// when the row came without the field (the expand was not honoured) and
// empty when the requisition has none.
type summary struct {
	ID                     string     `json:"Id"`
	Title                  string     `json:"Title"`
	PrimaryLocation        string     `json:"PrimaryLocation"`
	PrimaryLocationCountry string     `json:"PrimaryLocationCountry"`
	WorkplaceTypeCode      string     `json:"WorkplaceTypeCode"`
	SecondaryLocations     []location `json:"secondaryLocations"`
}

func (s summary) locationNames() []string {
	out := []string{s.PrimaryLocation}
	for _, l := range s.SecondaryLocations {
		out = append(out, l.Name)
	}
	return out
}

type listResponse struct {
	Items []struct {
		TotalJobsCount  *int      `json:"TotalJobsCount"`
		RequisitionList []summary `json:"requisitionList"`
	} `json:"items"`
}

type detail struct {
	summary
	ExternalDescriptionStr      string `json:"ExternalDescriptionStr"`
	ExternalResponsibilitiesStr string `json:"ExternalResponsibilitiesStr"`
	ExternalQualificationsStr   string `json:"ExternalQualificationsStr"`
	CorporateDescriptionStr     string `json:"CorporateDescriptionStr"`
	ShortDescriptionStr         string `json:"ShortDescriptionStr"`
	ExternalPostedStartDate     string `json:"ExternalPostedStartDate"`
	ExternalPostedEndDate       string `json:"ExternalPostedEndDate"`
	LegalEmployer               string `json:"LegalEmployer"`
	JobSchedule                 string `json:"JobSchedule"`
	RequisitionType             string `json:"RequisitionType"`
}

type detailResponse struct {
	Items []detail `json:"items"`
}

type iter struct {
	client  *httpx.Client
	limiter *httpx.HostLimiter
	src     domain.Source
	board   Board
	cur     cursor
	done    bool

	// now is the clock the list step budget reads.
	now func() time.Time

	jobs       []domain.ExternalOpportunity
	raw        []byte
	httpStatus int
	err        error
}

func (it *iter) truncate(reason string) {
	if it.cur.Truncated == "" {
		it.cur.Truncated = reason
	}
}

func (it *iter) get(ctx context.Context, u string) ([]byte, int, error) {
	if err := it.limiter.Wait(ctx, u, hostInterval); err != nil {
		return nil, 0, err
	}
	ctx = httpx.WithHostLimit(ctx, it.limiter, hostInterval)
	return it.client.Get(ctx, u, map[string]string{"Accept": "application/json"})
}

// closed reports whether err is the crawler's own refusal of a URL.
func closed(err error) bool {
	return errors.Is(err, robots.ErrDisallowed) || errors.Is(err, crawlpolicy.ErrTermsForbidden)
}

// Next reads the requisition list first (a bounded step of list pages per
// call, each returned as a page with no listings), then fetches one batch of
// market requisition details per page.
func (it *iter) Next(ctx context.Context) bool {
	if it.err != nil || it.done {
		return false
	}
	it.jobs = nil
	if !it.cur.Listed {
		if !it.listStep(ctx) {
			return false
		}
		if !it.cur.Listed {
			return true
		}
	}
	n := min(detailBatch, len(it.cur.Pending))
	for i := 0; i < n; i++ {
		id := it.cur.Pending[0]
		opp, stop := it.fetchDetail(ctx, id)
		if it.err != nil {
			return false
		}
		it.cur.Pending = it.cur.Pending[1:]
		if opp != nil {
			it.jobs = append(it.jobs, *opp)
		}
		if stop {
			// The host asked us to slow down: end the pass here.
			it.cur.Pending = nil
			break
		}
	}
	if len(it.cur.Pending) == 0 {
		it.end()
	}
	return true
}

// listStep reads up to listPagesPerStep pages of the requisition list,
// within listStepBudget, keeping the market rows; it finishes the list when
// the board ends. It reports false when the pass cannot start (it.err set).
//
// Pages after the first overlap the previous one by a row: page k+1 is asked
// from one before where page k ended and must start with page k's last
// requisition. A requisition closed or posted between two page requests
// shifts the rows and breaks that overlap, so a row that slid across the
// boundary unread is caught even when the total did not move. A last page
// that was full is followed by one more request, which must add nothing:
// the reported total alone never ends the list.
func (it *iter) listStep(ctx context.Context) bool {
	c := &it.cur
	if c.Seen == nil {
		c.Seen = map[string]int{}
	}
	if c.ListStarted == 0 {
		c.ListStarted = it.now().Unix()
	}
	deadline := it.now().Add(listStepBudget)
	for n := 0; n < listPagesPerStep && (n == 0 || it.now().Before(deadline)); n++ {
		if c.Offset >= maxRequisitions {
			it.truncate(TruncatedMaxItems)
			it.finishList(ctx)
			return true
		}
		reqOffset, reqLimit := c.Offset, listPageSize
		if c.Page > 0 {
			reqOffset, reqLimit = c.Offset-1, listPageSize+1
		}
		u := it.board.ListURL(reqOffset, reqLimit)
		body, status, err := it.get(ctx, u)
		it.raw, it.httpStatus = body, status
		if err != nil || status != http.StatusOK {
			if ctx.Err() != nil {
				it.err = ctx.Err()
				return false
			}
			if c.Page == 0 {
				if err == nil {
					err = fmt.Errorf("status %d", status)
				}
				it.err = fmt.Errorf("oracle_orc list %s: %w", u, err)
				return false
			}
			switch {
			case closed(err):
				it.truncate(TruncatedPageClosed)
			case status == http.StatusTooManyRequests:
				// The host asked us to slow down: end the pass with no
				// detail request.
				it.truncate(TruncatedRateLimited)
				c.Pending = nil
			default:
				// A transient failure: the run retries from the last
				// checkpoint (this page again) rather than losing the pass.
				if err == nil {
					err = fmt.Errorf("status %d", status)
				}
				it.err = fmt.Errorf("oracle_orc list %s: %w", u, err)
				return false
			}
			it.finishList(ctx)
			return true
		}
		var page listResponse
		if err := json.Unmarshal(body, &page); err != nil || len(page.Items) != 1 || page.Items[0].TotalJobsCount == nil {
			if err == nil {
				err = errors.New("want one item with TotalJobsCount")
			}
			if c.Page == 0 {
				it.err = fmt.Errorf("oracle_orc list %s: unexpected response: %w", u, err)
				return false
			}
			util.Log(ctx).WithError(err).WithField("url", u).Warn("oracle_orc: list page unreadable; pass truncated")
			it.truncate(TruncatedListFailed)
			it.finishList(ctx)
			return true
		}
		pageTotal, rows := *page.Items[0].TotalJobsCount, page.Items[0].RequisitionList
		if c.Reported == nil {
			c.Reported = &pageTotal
		} else if pageTotal != *c.Reported {
			it.truncate(TruncatedListChanged)
		}
		fresh := rows
		if c.Page > 0 {
			if len(rows) == 0 || rows[0].ID != c.LastID {
				// The overlap row moved: the list shifted between pages.
				it.truncate(TruncatedListUnstable)
			} else {
				fresh = rows[1:]
			}
		}
		for _, r := range fresh {
			if p, seen := c.Seen[r.ID]; seen {
				// A repeat within one page is the platform listing a row
				// twice; across pages the ordering moved under us and a
				// requisition may have been skipped.
				if p != c.Page {
					it.truncate(TruncatedListUnstable)
				}
				continue
			}
			if !requisitionIDRe.MatchString(r.ID) {
				util.Log(ctx).WithField("id", r.ID).Warn("oracle_orc: requisition id not usable; skipped")
				it.truncate(TruncatedBadID)
				continue
			}
			c.Seen[r.ID] = c.Page
			it.classify(ctx, r)
		}
		if len(rows) > 0 {
			c.LastID = rows[len(rows)-1].ID
		}
		served := len(rows)
		if reqOffset < c.Offset {
			served-- // the overlap row
		}
		served = max(served, 0)
		c.Page++
		c.Offset += served
		if served < listPageSize {
			// A short page ends the list; a full one is always followed by
			// another request, even at the reported total.
			it.finishList(ctx)
			return true
		}
	}
	return true
}

// classify queues a market requisition for its detail; on a worldwide site
// every requisition is queued.
func (it *iter) classify(ctx context.Context, r summary) {
	if it.board.Worldwide() {
		// Every requisition is wanted whatever its locations, so a row
		// without its secondaryLocations loses nothing.
		it.cur.Pending = append(it.cur.Pending, r.ID)
		return
	}
	if r.SecondaryLocations == nil {
		it.truncate(TruncatedLocationsMissing)
	}
	in, known := marketStatus(r)
	if !known {
		util.Log(ctx).WithField("id", r.ID).WithField("location", r.PrimaryLocation).
			Warn("oracle_orc: requisition location unknown; pass truncated")
		it.truncate(TruncatedLocationUnknown)
	}
	if in {
		it.cur.Pending = append(it.cur.Pending, r.ID)
	}
}

// finishList closes the list phase: the board-level checks, then the
// detail phase starts on the market requisitions found.
func (it *iter) finishList(ctx context.Context) {
	c := &it.cur
	total := -1
	if c.Reported != nil {
		total = *c.Reported
	}
	switch {
	case total == 0 && len(c.Seen) == 0:
		// A whole career site with nothing posted is far likelier a glitch
		// than a real state; never let it vouch for taking listings down.
		it.truncate(TruncatedEmptyBoard)
	case len(c.Seen) != total:
		it.truncate(TruncatedCountMismatch)
	}
	if span := it.now().Sub(time.Unix(c.ListStarted, 0)); span > listMaxSpan {
		it.truncate(TruncatedListSlow)
	}
	c.Listed = true
	c.Total = max(total, 0)
	c.InScope = len(c.Pending)
	util.Log(ctx).WithField("site", it.board.Site).WithField("host", it.board.Origin).
		WithField("total", total).WithField("listed", len(c.Seen)).WithField("in_market", c.InScope).
		WithField("truncated", c.Truncated).Info("oracle_orc: requisition list read")
	c.Seen = nil
}

// fetchDetail fetches and maps one requisition. A nil opportunity means it
// was skipped (and the pass truncated); stop means the host rate-limited us.
func (it *iter) fetchDetail(ctx context.Context, id string) (*domain.ExternalOpportunity, bool) {
	u := it.board.DetailURL(id)
	it.cur.Tried++
	body, status, err := it.get(ctx, u)
	it.raw, it.httpStatus = body, status
	if ctx.Err() != nil {
		it.err = ctx.Err()
		return nil, false
	}
	log := util.Log(ctx).WithField("site", it.board.Site).WithField("id", id)
	switch {
	case err != nil && closed(err):
		if errors.Is(err, robots.ErrDisallowed) {
			it.cur.Disallowed++
		}
		it.truncate(TruncatedDetailClosed)
		log.WithError(err).Warn("oracle_orc: requisition detail closed to the crawler; skipped")
		return nil, false
	case status == http.StatusTooManyRequests:
		it.truncate(TruncatedRateLimited)
		log.Warn("oracle_orc: host rate-limited the crawler; ending the pass")
		return nil, true
	case err != nil || status != http.StatusOK:
		it.truncate(TruncatedDetailFetch)
		log.WithError(err).WithField("status", status).Warn("oracle_orc: requisition detail failed; skipped")
		return nil, false
	}
	var d detailResponse
	if err := json.Unmarshal(body, &d); err != nil || len(d.Items) != 1 || d.Items[0].ID != id {
		it.truncate(TruncatedDetailMissing)
		log.Warn("oracle_orc: requisition detail answered without the requisition; skipped")
		return nil, false
	}
	opp := it.mapDetail(d.Items[0])
	return &opp, false
}

// end finishes the pass. When robots.txt refused every detail the pass
// tried, the board is closed to the crawler: the run ends in the
// robots_disallowed wait rather than as an empty, apparently healthy pass.
func (it *iter) end() {
	it.done = true
	if it.err == nil && it.cur.Tried > 0 && it.cur.Disallowed == it.cur.Tried {
		it.err = fmt.Errorf("oracle_orc %s %s: every requisition: %w", it.board.Origin, it.board.Site, robots.ErrDisallowed)
	}
}

func (it *iter) mapDetail(d detail) domain.ExternalOpportunity {
	names := d.locationNames()
	anchorName := d.PrimaryLocation
	country := countryOf(d.PrimaryLocationCountry, d.PrimaryLocation)
	located := country != ""
	if !market.Contains(country) {
		for _, l := range d.SecondaryLocations {
			cc := countryOf(l.CountryCode, l.Name)
			located = located || cc != ""
			if market.Contains(cc) {
				anchorName, country = l.Name, cc
				break
			}
		}
	}
	city := ""
	if parts := strings.Split(anchorName, ","); len(parts) > 1 {
		city = strings.TrimSpace(parts[0])
	}
	employer := firstNonEmpty(d.LegalEmployer, it.src.Name, strings.TrimPrefix(it.board.Origin, "https://"))
	page := it.board.JobURL(d.ID)

	opp := domain.ExternalOpportunity{
		Kind:          "job",
		SourceID:      it.src.ID,
		ExternalID:    d.ID,
		SourceURL:     page,
		Title:         strings.TrimSpace(d.Title),
		Description:   description(d),
		IssuingEntity: employer,
		ApplyURL:      page,
		LocationText:  joinNonEmpty(names...),
		Remote:        remote(d.WorkplaceTypeCode, d.Title, names, located),
		PostedAt:      parseTime(d.ExternalPostedStartDate),
		Deadline:      parseTime(d.ExternalPostedEndDate),
		Source:        domain.SourceOracleORC,
		Attributes:    map[string]any{"ats_platform": "oracle_orc"},
	}
	if country != "" || city != "" {
		opp.AnchorLocation = &domain.Location{Country: country, City: city}
	}
	if s := strings.TrimSpace(d.JobSchedule); s != "" {
		opp.Attributes["employment_type"] = s
	}
	return opp
}

// description joins the posting's sections: ORC tenants split the body
// across the description, responsibilities and qualifications fields.
func description(d detail) string {
	var parts []string
	for _, s := range []string{d.ExternalDescriptionStr, d.ExternalResponsibilitiesStr, d.ExternalQualificationsStr, d.CorporateDescriptionStr} {
		if s = strings.TrimSpace(s); s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) == 0 {
		return strings.TrimSpace(d.ShortDescriptionStr)
	}
	return strings.Join(parts, "\n")
}

func parseTime(s string) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			t = t.UTC()
			return &t
		}
	}
	return nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

func joinNonEmpty(parts ...string) string {
	out := make([]string, 0, len(parts))
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if k := strings.ToLower(p); p != "" && !seen[k] {
			seen[k] = true
			out = append(out, p)
		}
	}
	return strings.Join(out, "; ")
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
	return &connectors.CheckpointState{
		Cursor:  it.Cursor(),
		PageIdx: it.pageIdx(),
		LastURL: it.board.ListURL(0, listPageSize),
	}
}

// pageIdx is the run's page count so far: list pages read, then detail
// batches done.
func (it *iter) pageIdx() int {
	if !it.cur.Listed {
		return it.cur.Page
	}
	done := max(it.cur.InScope-len(it.cur.Pending), 0)
	return it.cur.Page + (done+detailBatch-1)/detailBatch
}

// Exhausted reports that the page just returned was the pass's last.
func (it *iter) Exhausted() bool { return it.done && it.err == nil }

// Completeness vouches for the whole board only when the list snapshot was
// read to its natural end with every count consistent, and every market
// requisition's detail was fetched.
func (it *iter) Completeness() (bool, string) {
	switch {
	case it.err != nil:
		return false, "error"
	case !it.done:
		return false, "not_exhausted"
	case it.cur.Truncated != "":
		return false, it.cur.Truncated
	}
	return true, ""
}

var (
	_ connectors.ResumableConnector     = (*Connector)(nil)
	_ connectors.CheckpointableIterator = (*iter)(nil)
	_ connectors.ExhaustibleIterator    = (*iter)(nil)
	_ connectors.CompletenessReporter   = (*iter)(nil)
)
