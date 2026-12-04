// Package workday crawls a Workday career site through its public CXS API:
// POST {origin}/wday/cxs/{tenant}/{site}/jobs pages through the postings
// (offset/limit), and GET {origin}/wday/cxs/{tenant}/{site}{externalPath}
// returns each posting's full description, country and closing date. These
// are the JSON endpoints the career site's own page calls.
package workday

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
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

// pageSize is how many postings one list request asks for (the career
// site's own page uses 20).
const pageSize = 20

// maxOffset caps how deep one pass pages (500 pages): a board that keeps
// answering, or misreports its total, cannot hold a run forever.
const maxOffset = 10000

// Connector crawls Workday career sites.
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

// New returns a Workday connector.
func New(client *httpx.Client, opts ...Option) *Connector {
	c := &Connector{client: client}
	for _, o := range opts {
		o(c)
	}
	return c
}

// Type returns the SourceType this connector handles.
func (c *Connector) Type() domain.SourceType { return domain.SourceWorkday }

// Board is a Workday career site named by a source base URL, either
// https://{tenant}.{wdN}.myworkdayjobs.com[/{locale}]/{site} or
// https://{wdN}.myworkdaysite.com[/{locale}]/recruiting/{tenant}/{site}.
type Board struct {
	Origin string // https://absa.wd3.myworkdayjobs.com
	Tenant string // absa
	Site   string // ABSAcareersite
	// pagePrefix is the path before /job/... on the human career site.
	pagePrefix string
}

var localeSegment = regexp.MustCompile(`^[a-z]{2}-[A-Z]{2}$`)

// ParseBoard reads the tenant and site from a source base URL.
func ParseBoard(baseURL string) (Board, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return Board{}, fmt.Errorf("workday: invalid base url %q", baseURL)
	}
	host := strings.ToLower(u.Hostname())
	var segs []string
	for _, s := range strings.Split(strings.Trim(u.Path, "/"), "/") {
		if s != "" && !localeSegment.MatchString(s) {
			segs = append(segs, s)
		}
	}
	origin := "https://" + host
	switch {
	case strings.HasSuffix(host, ".myworkdayjobs.com") && len(segs) == 1:
		return Board{Origin: origin, Tenant: strings.SplitN(host, ".", 2)[0], Site: segs[0], pagePrefix: "/" + segs[0]}, nil
	case strings.HasSuffix(host, ".myworkdaysite.com") && len(segs) == 3 && segs[0] == "recruiting":
		return Board{Origin: origin, Tenant: segs[1], Site: segs[2], pagePrefix: "/recruiting/" + segs[1] + "/" + segs[2]}, nil
	}
	return Board{}, fmt.Errorf("workday: base url %q must name one career site on myworkdayjobs.com or myworkdaysite.com", baseURL)
}

func (b Board) api() string { return b.Origin + "/wday/cxs/" + b.Tenant + "/" + b.Site }

// ListURL is the postings search endpoint.
func (b Board) ListURL() string { return b.api() + "/jobs" }

// DetailURL is the JSON endpoint for one posting.
func (b Board) DetailURL(externalPath string) string { return b.api() + externalPath }

// PageURL is the human career-site page of one posting.
func (b Board) PageURL(externalPath string) string { return b.Origin + b.pagePrefix + externalPath }

// cursor is the resume state between crawl slices.
type cursor struct {
	Offset int `json:"offset"`
	Total  int `json:"total,omitempty"`
}

// Crawl pages through every posting of the source's career site.
func (c *Connector) Crawl(_ context.Context, src domain.Source) connectors.CrawlIterator {
	it := &iter{client: c.client, limiter: c.limiter, src: src, total: -1}
	it.board, it.err = ParseBoard(src.BaseURL)
	return it
}

// CrawlResume continues at the offset an earlier slice reached. A cursor
// from the previous single-page connector ({"page":N}) or an unreadable
// one starts from the top.
func (c *Connector) CrawlResume(ctx context.Context, src domain.Source, cp *connectors.CheckpointState) connectors.CrawlIterator {
	it, _ := c.Crawl(ctx, src).(*iter)
	if cp == nil || len(cp.Cursor) == 0 || it.err != nil {
		return it
	}
	var cur cursor
	if err := json.Unmarshal(cp.Cursor, &cur); err == nil && cur.Offset > 0 {
		it.offset = cur.Offset
		if cur.Total > 0 {
			it.total = cur.Total
		}
	}
	return it
}

type listResponse struct {
	Total       int `json:"total"`
	JobPostings []struct {
		Title         string   `json:"title"`
		ExternalPath  string   `json:"externalPath"`
		LocationsText string   `json:"locationsText"`
		BulletFields  []string `json:"bulletFields"`
	} `json:"jobPostings"`
}

type descriptor struct {
	Descriptor string `json:"descriptor"`
}

type detailResponse struct {
	JobPostingInfo struct {
		ID             string `json:"id"`
		Title          string `json:"title"`
		JobDescription string `json:"jobDescription"`
		Location       string `json:"location"`
		// AdditionalLocations are the posting's other places, when it
		// names several ("Nairobi, Kenya" beside a primary elsewhere).
		AdditionalLocations []string   `json:"additionalLocations"`
		StartDate           string     `json:"startDate"`
		EndDate             string     `json:"endDate"`
		TimeType            string     `json:"timeType"`
		JobReqID            string     `json:"jobReqId"`
		RemoteType          string     `json:"remoteType"`
		ExternalURL         string     `json:"externalUrl"`
		Country             descriptor `json:"country"`
		// JobRequisitionLocation carries the country when a posting
		// lists no location of its own ("various locations").
		JobRequisitionLocation struct {
			Country descriptor `json:"country"`
		} `json:"jobRequisitionLocation"`
	} `json:"jobPostingInfo"`
	HiringOrganization struct {
		Name string `json:"name"`
	} `json:"hiringOrganization"`
}

type iter struct {
	client  *httpx.Client
	limiter *httpx.HostLimiter
	src     domain.Source
	board   Board

	offset int
	total  int // -1 until the first page reports it
	done   bool
	lastFP string // externalPaths of the previous page
	// truncated: the pass stopped before the board's end (a later page
	// closed to the crawler).
	truncated bool
	// detailFetches / detailDisallowed count this slice's posting detail
	// fetches and how many robots.txt refused.
	detailFetches, detailDisallowed int

	jobs       []domain.ExternalOpportunity
	raw        []byte
	httpStatus int
	err        error
}

func (it *iter) get(ctx context.Context, u string, body []byte) ([]byte, int, error) {
	if err := it.limiter.Wait(ctx, u, 0); err != nil {
		return nil, 0, err
	}
	ctx = httpx.WithHostLimit(ctx, it.limiter, 0)
	hdr := map[string]string{"Accept": "application/json"}
	if body == nil {
		return it.client.Get(ctx, u, hdr)
	}
	hdr["Content-Type"] = "application/json"
	return it.client.Post(ctx, u, body, hdr)
}

// Next fetches one page of postings and each posting's detail.
func (it *iter) Next(ctx context.Context) bool {
	if it.err != nil || it.done {
		return false
	}
	if it.Exhausted() {
		it.end()
		return false
	}
	req, _ := json.Marshal(map[string]any{
		"appliedFacets": map[string]any{}, "limit": pageSize, "offset": it.offset, "searchText": "",
	})
	body, status, err := it.get(ctx, it.board.ListURL(), req)
	it.raw, it.httpStatus = body, status
	if err != nil && it.offset > 0 && (errors.Is(err, robots.ErrDisallowed) || errors.Is(err, crawlpolicy.ErrTermsForbidden)) {
		// A later page closed to the crawler ends the pass there; the
		// board is not closed.
		it.truncated = true
		it.end()
		return false
	}
	if err != nil {
		it.err = fmt.Errorf("workday list %s: %w", it.board.ListURL(), err)
		return false
	}
	if status != 200 {
		it.err = fmt.Errorf("workday list %s: status %d", it.board.ListURL(), status)
		return false
	}
	var page listResponse
	if err := json.Unmarshal(body, &page); err != nil {
		it.err = fmt.Errorf("decode workday list: %w", err)
		return false
	}
	// Workday reports the total on the first page only (later pages say 0).
	// A zero total means "not reported": the crawl then ends on an empty
	// page instead of after the first one.
	if page.Total > 0 && (it.total < 0 || it.offset == 0) {
		it.total = page.Total
	}
	if len(page.JobPostings) == 0 {
		it.end()
		return false
	}
	// A page identical to the previous one means the site ignores the
	// offset: stop instead of re-reading it to the cap.
	fp := pageFingerprint(page)
	if fp == it.lastFP {
		it.end()
		return false
	}
	it.lastFP = fp

	it.jobs = it.jobs[:0]
	for _, p := range page.JobPostings {
		if it.board.AfricaFiltered() && listedOutsideAfrica(p.LocationsText) {
			// Its detail would be dropped by africaEligible: a board
			// added for Africa (Maersk, MSD) would otherwise cost one
			// detail request per posting to keep a handful.
			continue
		}
		opp, derr := it.detail(ctx, p.ExternalPath, p.Title, p.LocationsText)
		it.detailFetches++
		if derr != nil {
			if ctx.Err() != nil {
				it.err = ctx.Err()
				return false
			}
			if errors.Is(derr, crawlpolicy.ErrRateLimited) {
				// Workday answers a burst with 429 (robots.txt included):
				// end the slice here, without advancing past this page, so
				// the run backs off and re-reads the page later instead of
				// skipping its postings.
				it.err = fmt.Errorf("workday detail %s: %w", p.ExternalPath, derr)
				it.jobs = it.jobs[:0]
				return false
			}
			if errors.Is(derr, robots.ErrDisallowed) {
				it.detailDisallowed++
				util.Log(ctx).WithField("path", p.ExternalPath).Warn("workday: robots.txt disallows the posting; skipped")
				continue
			}
			util.Log(ctx).WithError(derr).WithField("path", p.ExternalPath).Warn("workday: posting skipped")
			continue
		}
		if it.board.AfricaFiltered() && !africaEligible(opp) {
			continue // a global board added for Africa: its postings elsewhere are not crawled
		}
		it.jobs = append(it.jobs, opp)
	}
	it.offset += len(page.JobPostings)
	if it.Exhausted() {
		// The pass's last page: settle the outcome now, since the crawl
		// handler completes the run without another Next.
		it.end()
	}
	return true
}

// end finishes the pass. When robots.txt refused every posting detail the
// slice tried, the board is closed to the crawler: the run ends in the
// robots_disallowed wait rather than as an empty, apparently healthy pass.
func (it *iter) end() {
	it.done = true
	if it.err == nil && it.detailFetches > 0 && it.detailDisallowed == it.detailFetches {
		it.err = fmt.Errorf("workday %s: every posting: %w", it.board.ListURL(), robots.ErrDisallowed)
	}
}

var orgCodePrefix = regexp.MustCompile(`^\d+\s+`)

func (it *iter) detail(ctx context.Context, path, listTitle, listLocation string) (domain.ExternalOpportunity, error) {
	if path == "" {
		return domain.ExternalOpportunity{}, errors.New("posting without externalPath")
	}
	body, status, err := it.get(ctx, it.board.DetailURL(path), nil)
	if err != nil {
		return domain.ExternalOpportunity{}, err
	}
	if status != 200 {
		return domain.ExternalOpportunity{}, fmt.Errorf("detail status %d", status)
	}
	var d detailResponse
	if err := json.Unmarshal(body, &d); err != nil {
		return domain.ExternalOpportunity{}, fmt.Errorf("decode detail: %w", err)
	}
	info := d.JobPostingInfo
	title := firstNonEmpty(info.Title, listTitle)
	city := firstNonEmpty(info.Location, listLocation)
	countryName := firstNonEmpty(info.Country.Descriptor, info.JobRequisitionLocation.Country.Descriptor)
	country := locale.InferCountry(countryName)
	if country == "" {
		country = locale.InferCountry(city)
	}
	employer := strings.TrimSpace(orgCodePrefix.ReplaceAllString(d.HiringOrganization.Name, ""))
	if employer == "" {
		employer = firstNonEmpty(it.src.Name, it.board.Tenant)
	}
	apply := firstNonEmpty(info.ExternalURL, it.board.PageURL(path))

	opp := domain.ExternalOpportunity{
		Kind:          "job",
		SourceID:      it.src.ID,
		ExternalID:    firstNonEmpty(info.JobReqID, info.ID, path),
		SourceURL:     it.board.PageURL(path),
		Title:         title,
		Description:   info.JobDescription,
		IssuingEntity: employer,
		ApplyURL:      apply,
		LocationText:  joinNonEmpty(city, countryName),
		Remote:        strings.EqualFold(info.RemoteType, "remote"),
		PostedAt:      parseDay(info.StartDate),
		Deadline:      parseDay(info.EndDate),
		Source:        domain.SourceWorkday,
		Attributes:    map[string]any{"ats_platform": "workday"},
	}
	if country != "" || city != "" {
		opp.AnchorLocation = &domain.Location{Country: country, City: city}
	}
	if info.TimeType != "" {
		opp.Attributes["employment_type"] = info.TimeType
	}
	if len(info.AdditionalLocations) > 0 {
		opp.Attributes[additionalLocationsAttr] = strings.Join(info.AdditionalLocations, "; ")
	}
	return opp, nil
}

// additionalLocationsAttr carries a posting's other places ("; "-joined).
const additionalLocationsAttr = "additional_locations"

func pageFingerprint(p listResponse) string {
	paths := make([]string, len(p.JobPostings))
	for i, j := range p.JobPostings {
		paths[i] = j.ExternalPath
	}
	return strings.Join(paths, "\n")
}

func parseDay(s string) *time.Time {
	t, err := time.Parse("2006-01-02", strings.TrimSpace(s))
	if err != nil {
		return nil
	}
	return &t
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
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" && !containsFold(out, p) {
			out = append(out, p)
		}
	}
	return strings.Join(out, ", ")
}

func containsFold(xs []string, s string) bool {
	for _, x := range xs {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}

func (it *iter) Items() []domain.ExternalOpportunity { return it.jobs }
func (it *iter) RawPayload() []byte                  { return it.raw }
func (it *iter) HTTPStatus() int                     { return it.httpStatus }
func (it *iter) Err() error                          { return it.err }
func (it *iter) Content() *content.Extracted         { return nil }

// Cursor is the offset the next page starts at.
func (it *iter) Cursor() json.RawMessage {
	b, err := json.Marshal(cursor{Offset: it.offset, Total: max(it.total, 0)})
	if err != nil {
		return nil
	}
	return b
}

// Checkpoint is the resume state the crawl handler persists after each page.
func (it *iter) Checkpoint() *connectors.CheckpointState {
	return &connectors.CheckpointState{
		Cursor: it.Cursor(), PageIdx: it.offset / pageSize, LastURL: it.board.ListURL(),
	}
}

var (
	_ connectors.ResumableConnector     = (*Connector)(nil)
	_ connectors.CheckpointableIterator = (*iter)(nil)
	_ connectors.ExhaustibleIterator    = (*iter)(nil)
)

// Completeness never vouches for the whole board (a posting whose detail
// failed is skipped, so a pass is not proof a missing listing is gone); it
// names the truncation when a later page was closed to the crawler.
func (it *iter) Completeness() (bool, string) {
	if it.truncated {
		return false, "page_closed"
	}
	return false, connectors.NotReported
}

// Exhausted reports that the page just returned was the last one.
func (it *iter) Exhausted() bool {
	return (it.total >= 0 && it.offset >= it.total) || it.offset >= maxOffset
}

// listedOutsideAfrica reports a list row whose one location names a
// country outright, outside Africa and not remote ("London, England",
// "Antalya, Turkey"). A row with several places shows "2 Locations", and a
// bare city names no country, so both are read in full; so is a remote
// row, which the detail may open to Africa.
func listedOutsideAfrica(locationsText string) bool {
	code := listCountry(locationsText)
	if code == "" || locale.IsAfrican(code) {
		return false
	}
	eligible, _ := locale.AfricaMatch(locationsText, "")
	return !eligible && !remoteText.MatchString(locationsText)
}

// listCountry is the country a list row's location names outright: as a
// whole segment ("Paris, France"), or as the first or last part of a
// Workday hierarchy written with commas or dashes, by name or ISO-3 code
// ("USA - Kansas - Lenexa", "BEL - Brussels", "USA, California,
// Sacramento, 95834"). Two-letter parts never count: they collide with
// state codes ("Boston, MA").
func listCountry(text string) string {
	if code := locale.ExplicitCountry(text); code != "" {
		return code
	}
	parts := strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == '-' || r == '–' })
	if len(parts) < 2 {
		return ""
	}
	for _, p := range []string{parts[0], parts[len(parts)-1]} {
		if p = strings.TrimSpace(p); len(p) >= 3 {
			if code := locale.CountryCode(p); code != "" {
				return code
			}
		}
	}
	return ""
}

var remoteText = regexp.MustCompile(`(?i)\b(remote|anywhere|worldwide|home[- ]?based|virtual)\b`)

// africaFilteredBoards are the global Workday boards added for their
// African postings (tenant/site, lower case). Only their postings outside
// Africa are left out: the bulk of each board is elsewhere and was never
// crawled. Every other board, including the global boards crawled before
// this filter (World Vision, WFP, PATH, UNHCR, Absa), keeps all its
// postings, so listings already live keep being sighted (Africa first, not
// only).
var africaFilteredBoards = map[string]bool{
	"theirc/external_careers":            true, // International Rescue Committee
	"fhi/fhi_360_external_career_portal": true, // FHI 360
	"maersk/maersk_careers":              true, // Maersk
	"msd/searchjobs":                     true, // MSD
	// Sources batch 4 (2026-11-30).
	"diageo/diageo_careers":                       true, // Diageo and EABL
	"astrazeneca/emerging-talent":                 true, // AstraZeneca
	"astrazeneca/careers":                         true, // AstraZeneca
	"pwc/global_experienced_careers":              true, // PwC
	"pwc/global_campus_careers":                   true, // PwC
	"unilever/unilever_experienced_professionals": true, // Unilever
	"mastercard/corporatecareers":                 true, // Mastercard
	// Sector sources (2026-12-04): African boards of energy and engineering employers.
	"eacop/eacop":                            true, // EACOP (Uganda, Tanzania)
	"deepwater/westafricaexternalcareersite": true, // Transocean West Africa
	"deepwater/angolaexternalcareersite":     true, // Transocean Angola
	"surbanajurong/careersatsmec":            true, // SMEC (Surbana Jurong)
}

// worldwideSectorBoards are Workday boards added for a sector the owner
// asked for worldwide (aviation, shipping and logistics, oil and gas and
// offshore drilling, 2026-12-04: "crawl for ... airline opportunities, ...
// oil and gas, sea or marine opportunities, trucking or general
// logistics"): modest boards (well under 3,000
// postings) of employers that hire across borders, so every posting is
// kept and no market filter applies. Each entry is a deliberate exception
// to the rule that a Workday board added after the filter is
// Africa-filtered (pkg/seeds TestWorkdayAfricaFilterOnlyOnBoardsAddedForAfrica).
var worldwideSectorBoards = map[string]bool{
	"wilhelmsen/wilhelmsen":              true, // Wilhelmsen (ship management, ships agency, maritime services)
	"shell/shellcareers":                 true, // Shell
	"deepwater/globalexternalcareersite": true, // Transocean (offshore drilling)
}

// WorldwideSector reports whether the board was added worldwide for a
// sector (worldwideSectorBoards) rather than for its African postings.
func (b Board) WorldwideSector() bool {
	return worldwideSectorBoards[strings.ToLower(b.Tenant+"/"+b.Site)]
}

// AfricaFiltered reports whether the board keeps only postings someone in
// Africa can take (africaFilteredBoards).
func (b Board) AfricaFiltered() bool {
	return africaFilteredBoards[strings.ToLower(b.Tenant+"/"+b.Site)]
}

// africaEligible keeps the postings someone in Africa can take: located in
// an African country, or remote and open to Africa (locale.AfricaEligible),
// by the primary place or any additional one. The Workday tenants crawled
// include global boards (IRC, FHI 360) whose postings are mostly elsewhere;
// it applies to the boards in africaFilteredBoards only.
func africaEligible(opp domain.ExternalOpportunity) bool {
	country := ""
	if opp.AnchorLocation != nil {
		country = opp.AnchorLocation.Country
	}
	if locale.AfricaEligible(opp.LocationText, country) {
		return true
	}
	more, _ := opp.Attributes[additionalLocationsAttr].(string)
	for _, place := range strings.Split(more, "; ") {
		if strings.TrimSpace(place) != "" && locale.AfricaEligible(place, "") {
			return true
		}
	}
	return false
}
