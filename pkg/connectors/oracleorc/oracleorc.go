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
// A pass first reads the whole requisition list in one go (a consistent
// snapshot), keeps the requisitions in the market (marketCountries, or
// remote and open to Africa), then fetches their details a batch per page,
// resuming across slices from the cursor.
package oracleorc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/content"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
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
	// hostInterval is the minimum spacing of requests to one ORC host
	// (several tenants share a host). robots.txt is 404 on every ORC host
	// seen, so there is no Crawl-delay to honour; this is our own pace.
	hostInterval = 2 * time.Second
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
	// Listed: the list snapshot was taken; Pending holds the market
	// requisitions whose detail is still to be fetched.
	Listed  bool     `json:"listed"`
	Pending []string `json:"pending,omitempty"`
	Total   int      `json:"total"`
	InScope int      `json:"in_scope"`
	// Truncated names the first reason the pass is not a full view.
	Truncated string `json:"truncated,omitempty"`
	// Tried / Disallowed count detail fetches attempted and refused by
	// robots.txt over the pass.
	Tried      int `json:"tried"`
	Disallowed int `json:"disallowed"`
}

const cursorVersion = 1

// Crawl starts a pass over the source's career site.
func (c *Connector) Crawl(_ context.Context, src domain.Source) connectors.CrawlIterator {
	it := &iter{client: c.client, limiter: c.limiter, src: src, cur: cursor{V: cursorVersion}}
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
	if err := json.Unmarshal(cp.Cursor, &cur); err != nil || cur.V != cursorVersion || !validIDs(cur.Pending) {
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

// summary is one row of the requisition list.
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
	// rateLimited: the host answered 429 to a list page; the pass ends
	// after the list without any detail request.
	rateLimited bool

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

// Next takes the list snapshot on the first page of a pass, then fetches
// one batch of market requisition details per page.
func (it *iter) Next(ctx context.Context) bool {
	if it.err != nil || it.done {
		return false
	}
	it.jobs = nil
	if !it.cur.Listed {
		if !it.list(ctx) {
			return false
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

// list reads every page of the requisition list and keeps the market rows.
// It reports false when the pass cannot start (it.err is set).
//
// Pages after the first overlap the previous one by a row: page k+1 is asked
// from one before where page k ended and must start with page k's last
// requisition. A requisition closed or posted between two page requests
// shifts the rows and breaks that overlap, so a row that slid across the
// boundary unread is caught even when the total did not move.
func (it *iter) list(ctx context.Context) bool {
	var (
		total    = -1
		offset   int                // rows of the board consumed so far
		firstPg  = map[string]int{} // requisition id → list page it first appeared on
		order    []summary
		pageNo   int
		lastID   string
		complete bool
	)
	for offset < maxRequisitions {
		reqOffset, reqLimit := offset, listPageSize
		if pageNo > 0 {
			reqOffset, reqLimit = offset-1, listPageSize+1
		}
		u := it.board.ListURL(reqOffset, reqLimit)
		body, status, err := it.get(ctx, u)
		it.raw, it.httpStatus = body, status
		if err != nil || status != http.StatusOK {
			if ctx.Err() != nil {
				it.err = ctx.Err()
				return false
			}
			if pageNo == 0 {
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
				// The host asked us to slow down: no detail requests either.
				it.truncate(TruncatedRateLimited)
				it.rateLimited = true
			default:
				it.truncate(TruncatedListFailed)
			}
			break
		}
		var page listResponse
		if err := json.Unmarshal(body, &page); err != nil || len(page.Items) != 1 || page.Items[0].TotalJobsCount == nil {
			if err == nil {
				err = errors.New("want one item with TotalJobsCount")
			}
			if pageNo == 0 {
				it.err = fmt.Errorf("oracle_orc list %s: unexpected response: %w", u, err)
				return false
			}
			util.Log(ctx).WithError(err).WithField("url", u).Warn("oracle_orc: list page unreadable; pass truncated")
			it.truncate(TruncatedListFailed)
			break
		}
		pageTotal, rows := *page.Items[0].TotalJobsCount, page.Items[0].RequisitionList
		if total < 0 {
			total = pageTotal
		} else if pageTotal != total {
			it.truncate(TruncatedListChanged)
		}
		fresh := rows
		if pageNo > 0 {
			if len(rows) == 0 || rows[0].ID != lastID {
				// The overlap row moved: the list shifted between pages.
				it.truncate(TruncatedListUnstable)
			} else {
				fresh = rows[1:]
			}
		}
		for _, r := range fresh {
			if p, seen := firstPg[r.ID]; seen {
				// A repeat within one page is the platform listing a row
				// twice; across pages the ordering moved under us and a
				// requisition may have been skipped.
				if p != pageNo {
					it.truncate(TruncatedListUnstable)
				}
				continue
			}
			firstPg[r.ID] = pageNo
			order = append(order, r)
		}
		if len(rows) > 0 {
			lastID = rows[len(rows)-1].ID
		}
		pageNo++
		served := len(rows)
		if reqOffset < offset {
			served-- // the overlap row
		}
		offset += max(served, 0)
		if served < listPageSize || offset >= total {
			complete = true
			break
		}
	}
	if !complete && it.cur.Truncated == "" {
		it.truncate(TruncatedMaxItems)
	}
	switch {
	case total == 0 && len(order) == 0:
		// A whole career site with nothing posted is far likelier a glitch
		// than a real state; never let it vouch for taking listings down.
		it.truncate(TruncatedEmptyBoard)
	case complete && len(order) != total:
		it.truncate(TruncatedCountMismatch)
	}

	it.cur.Listed = true
	it.cur.Total = max(total, 0)
	if it.rateLimited {
		it.cur.InScope = 0
		return true
	}
	for _, r := range order {
		in, known := marketStatus(r)
		if !known {
			util.Log(ctx).WithField("id", r.ID).WithField("location", r.PrimaryLocation).
				Warn("oracle_orc: requisition location unknown; pass truncated")
			it.truncate(TruncatedLocationUnknown)
		}
		if !in {
			continue
		}
		if !requisitionIDRe.MatchString(r.ID) {
			util.Log(ctx).WithField("id", r.ID).Warn("oracle_orc: requisition id not usable; skipped")
			it.truncate(TruncatedBadID)
			continue
		}
		it.cur.Pending = append(it.cur.Pending, r.ID)
	}
	it.cur.InScope = len(it.cur.Pending)
	util.Log(ctx).WithField("site", it.board.Site).WithField("host", it.board.Origin).
		WithField("total", total).WithField("listed", len(order)).WithField("in_market", it.cur.InScope).
		WithField("truncated", it.cur.Truncated).Info("oracle_orc: requisition list read")
	return true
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
	anchorName, anchorCC := d.PrimaryLocation, d.PrimaryLocationCountry
	if !marketCountries[strings.ToUpper(anchorCC)] {
		for _, l := range d.SecondaryLocations {
			if marketCountries[strings.ToUpper(l.CountryCode)] {
				anchorName, anchorCC = l.Name, l.CountryCode
				break
			}
		}
	}
	country := ""
	if cc := strings.ToUpper(strings.TrimSpace(anchorCC)); len(cc) == 2 && locale.CountryCode(cc) == cc {
		country = cc
	}
	if country == "" {
		country = locale.InferCountry(anchorName)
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
		Remote:        isRemote(d.WorkplaceTypeCode, d.Title, names),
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
		PageIdx: (it.cur.InScope - len(it.cur.Pending) + detailBatch - 1) / detailBatch,
		LastURL: it.board.ListURL(0, listPageSize),
	}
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
