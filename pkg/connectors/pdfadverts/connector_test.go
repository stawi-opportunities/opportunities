package pdfadverts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/pdftext"
	"github.com/stawi-opportunities/opportunities/pkg/robots"
)

const (
	dpsaIndex    = "https://www.dpsa.gov.za/newsroom/psvc/"
	dpsaC43      = "https://www.dpsa.gov.za/newsroom/psvc/circular-43-of-2026/"
	dpsaC42      = "https://www.dpsa.gov.za/newsroom/psvc/circular-42-of-2026/"
	dpsaC41      = "https://www.dpsa.gov.za/newsroom/psvc/circular-41-of-2026/"
	dpsaC40      = "https://www.dpsa.gov.za/newsroom/psvc/circular-40-of-2026/"
	dpsaPDF43    = "https://www.dpsa.gov.za/dpsa2g/documents/vacancies/2026/PSV%20CIRCULAR%2043%20of%202026.pdf"
	dpsaPDF42    = "https://www.dpsa.gov.za/dpsa2g/documents/vacancies/2026/PSV%20CIRCULAR%2042%20of%202026.pdf"
	knhIndex     = "https://knh.or.ke/index.php/careers/"
	nandiIndex   = "https://nandi.go.ke/jobs/"
	nandiAdvert  = "https://nandi.go.ke/wp-content/uploads/2026/INDENT%20HEALTH%202026.pdf"
	meruIndex    = "https://meru.go.ke/jobs-vacancies"
	meruPage     = "https://meru.go.ke/resource/2203-external-job-advertisement-in-meru-county-public-service-board"
	meruAdvert   = "https://meru.go.ke/assets/file/ed86b155-external-job-advertisement-in-meru-c.pdf"
	knhAdvertPDF = "https://knh.or.ke/wp-content/uploads/2026/08/READVERTISEMENT-MEDICAL-SPECIALISTS-INDENT-July-2026.pdf"
	kutrrhIndex  = "https://www.kutrrh.go.ke/careers/"
	kutrrhAdvert = "https://www.kutrrh.go.ke/wp-content/uploads/2026/11/Job-Person-Specifications-for-Advertised-Empannelled-positions-Nov-2026.pdf"
)

type response struct {
	body   []byte
	status int
	err    error
}

// fakeWeb answers the connector's requests from recorded pages.
type fakeWeb struct {
	mu        sync.Mutex
	responses map[string]response
	requests  []string
}

func (f *fakeWeb) Get(_ context.Context, u string, _ map[string]string) ([]byte, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, u)
	r, ok := f.responses[u]
	if !ok {
		return nil, http.StatusNotFound, nil
	}
	return r.body, r.status, r.err
}

func (f *fakeWeb) set(u string, r response) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.responses[u] = r
}

func (f *fakeWeb) count(u string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r == u {
			n++
		}
	}
	return n
}

type ConnectorSuite struct {
	suite.Suite
	web     *fakeWeb
	kinds   *opportunity.Registry
	pages43 []string
}

func TestConnectorSuite(t *testing.T) { suite.Run(t, new(ConnectorSuite)) }

func (s *ConnectorSuite) SetupSuite() {
	reg, err := opportunity.LoadFromDir("../../../definitions/opportunity-kinds")
	s.Require().NoError(err)
	s.kinds = reg
	pages, err := pdftext.Extract(context.Background(), s.fixture("dpsa-psvc-43-2026.pdf"), documentLimits(mustProfile(s.T(), "dpsa-psvc")))
	s.Require().NoError(err)
	s.pages43 = pages
}

func (s *ConnectorSuite) fixture(name string) []byte {
	b, err := os.ReadFile(filepath.Join("testdata", name))
	s.Require().NoError(err)
	return b
}

func (s *ConnectorSuite) SetupTest() {
	ok := func(name string) response { return response{body: s.fixture(name), status: http.StatusOK} }
	c42 := strings.ReplaceAll(string(s.fixture("dpsa-circular-43-of-2026.html")), "43", "42")
	s.web = &fakeWeb{responses: map[string]response{
		dpsaIndex:    ok("dpsa-index.html"),
		dpsaC43:      ok("dpsa-circular-43-of-2026.html"),
		dpsaC42:      {body: []byte(c42), status: http.StatusOK},
		dpsaPDF43:    ok("dpsa-psvc-43-2026.pdf"),
		dpsaPDF42:    ok("dpsa-psvc-42-2026.pdf"),
		knhIndex:     ok("knh-careers.html"),
		knhAdvertPDF: ok("knh-medical-specialists-2026-08.pdf"),
		nandiIndex:   ok("nandi-jobs.html"),
		nandiAdvert:  ok("nandi-cgn-ncpsb-02-2026.pdf"),
		meruIndex:    ok("meru-jobs-vacancies.html"),
		meruPage:     ok("meru-resource-2203.html"),
		meruAdvert:   ok("meru-mcpsb-07-2026.pdf"),
		kutrrhIndex:  ok("kutrrh-careers.html"),
		kutrrhAdvert: ok("kutrrh-empanelled-specialists-2026-11.pdf"),
	}}
}

func (s *ConnectorSuite) connector(now time.Time, opts ...Option) *Connector {
	c, err := New(s.web, append([]Option{WithClock(func() time.Time { return now })}, opts...)...)
	s.Require().NoError(err)
	return c
}

func source(base string) domain.Source {
	src := domain.Source{Type: domain.SourcePDFAdverts, BaseURL: base, Kinds: []string{"job"}, Status: domain.SourceActive}
	src.ID = "src-" + strings.Split(strings.TrimPrefix(base, "https://"), "/")[0]
	switch {
	case strings.Contains(base, "dpsa"):
		src.Country = "ZA"
	default:
		src.Country = "KE"
	}
	return src
}

type pass struct {
	pages int
	jobs  []domain.ExternalOpportunity
	it    connectors.CrawlIterator
}

func drain(ctx context.Context, it connectors.CrawlIterator) pass {
	p := pass{it: it}
	for it.Next(ctx) {
		p.pages++
		p.jobs = append(p.jobs, it.Items()...)
	}
	return p
}

var publication43 = time.Date(2026, 11, 28, 6, 0, 0, 0, time.UTC)

// A DPSA pass: the index's four newest circulars, the circular PDF of
// each, one page per document, every open post emitted (circulars 41 and
// 40 are not recorded: their PDFs answer 404 and are counted).
func (s *ConnectorSuite) TestCrawl_DPSAReadsTheNewestCirculars() {
	ctx := context.Background()
	c42 := string(s.web.responses[dpsaC42].body)
	s.web.set(dpsaC41, response{body: []byte(strings.ReplaceAll(c42, "42", "41")), status: http.StatusOK})
	s.web.set(dpsaC40, response{body: []byte(strings.ReplaceAll(c42, "42", "40")), status: http.StatusOK})
	c := s.connector(publication43)

	p := drain(ctx, c.Crawl(ctx, source(dpsaIndex)))

	s.Require().NoError(p.it.Err())
	s.Equal(5, p.pages, "the index, then one page per circular")
	s.Equal(1, s.web.count(dpsaPDF43))
	s.Equal(1, s.web.count(dpsaPDF42))
	// The four newest circulars are read, so a missed week is not lost.
	s.Equal(1, s.web.count(dpsaC41))
	s.Equal(1, s.web.count(dpsaC40))
	ids := map[string]bool{}
	for _, j := range p.jobs {
		s.False(ids[j.ExternalID], "duplicate %s", j.ExternalID)
		ids[j.ExternalID] = true
	}
	s.True(ids["dpsa-psvc:43-2026:43/01"])
	s.True(ids["dpsa-psvc:42-2026:42/01"])
	s.Len(p.jobs, 432+509, "every post of both circulars is open on 28 November")

	complete, reason := connectors.Completeness(p.it)
	s.False(complete, "an index of the newest circulars never vouches for the publisher")
	s.Equal(TruncatedFeedWindow, reason)
	s.True(connectors.Exhausted(p.it))
}

// The listing an emitted post becomes, and the accept gate it must pass.
func (s *ConnectorSuite) TestCrawl_ListingsPassTheAcceptGate() {
	ctx := context.Background()
	c := s.connector(publication43)
	src := source(dpsaIndex)

	p := drain(ctx, c.Crawl(ctx, src))

	s.Require().NotEmpty(p.jobs)
	var first domain.ExternalOpportunity
	for _, j := range p.jobs {
		if j.ExternalID == "dpsa-psvc:43-2026:43/01" {
			first = j
		}
		res := crawlaccept.Accept(crawlaccept.Input{Opp: j, Source: &src, Kinds: s.kinds, Now: func() time.Time { return publication43 }})
		s.Require().Nil(res.Rejected, "post %s rejected: %+v", j.ExternalID, res.Rejected)
		s.Equal("ZA", res.Accepted.AnchorCountry)
	}
	s.Equal(dpsaPDF43+"#page=4", first.ApplyURL)
	s.Equal(first.ApplyURL, first.SourceURL)
	s.Equal("STATE ACCOUNTANT", first.Title)
	s.Equal("Centre for Public Service Innovation", first.IssuingEntity)
	s.Equal("Pretoria", first.AnchorLocation.City)
	s.Equal("ZA", first.AnchorLocation.Country)
	s.Equal(time.Date(2026, 12, 11, 21, 59, 0, 0, time.UTC), *first.Deadline)
	s.Equal(domain.SourcePDFAdverts, first.Source)
	s.Equal("job", first.Kind)
	s.Equal(dpsaPDF43, first.Attributes["advert_document"])
	s.Equal("43-2026", first.Attributes["advert_ref"])
	s.Equal("43/01", first.Attributes["post_number"])
	s.Equal("Level 06", first.Attributes["grade"])
	s.Contains(first.HowToApply, "erecruitment.cpsi.co.za")
}

func (s *ConnectorSuite) TestCrawl_KNHAfterTheClosingDateEmitsNothing() {
	ctx := context.Background()

	open := drain(ctx, s.connector(time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)).Crawl(ctx, source(knhIndex)))
	closed := drain(ctx, s.connector(time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)).Crawl(ctx, source(knhIndex)))

	s.Require().NoError(open.it.Err())
	s.Len(open.jobs, 8)
	s.Zero(s.web.count("https://knh.or.ke/wp-content/uploads/2022/01/KNH_Applicational_Form-rev.pdf"), "the application form is excluded")
	s.Require().NoError(closed.it.Err())
	s.Empty(closed.jobs)
	var cur cursor
	s.Require().NoError(json.Unmarshal(closed.it.Cursor(), &cur))
	s.Equal(map[string]int{ProblemExpired: 8}, cur.Posts)
	s.Equal(map[string]int{DocParsed: 1}, cur.Docs)
}

// The index refusing the crawler stops the pass with the refusal, which
// the crawl handler turns into a waiting source or a back-off.
func (s *ConnectorSuite) TestCrawl_IndexRefusalsStopThePass() {
	cases := map[string]error{
		"robots.txt disallows": fmt.Errorf("x: %w", robots.ErrDisallowed),
		"terms forbid":         fmt.Errorf("x: %w", crawlpolicy.ErrTermsForbidden),
		"rate limited":         fmt.Errorf("x: %w", crawlpolicy.ErrRateLimited),
	}
	for name, err := range cases {
		s.Run(name, func() {
			s.SetupTest()
			s.web.set(dpsaIndex, response{err: err})
			ctx := context.Background()

			p := drain(ctx, s.connector(publication43).Crawl(ctx, source(dpsaIndex)))

			s.Zero(p.pages)
			s.ErrorIs(p.it.Err(), err)
			s.Zero(s.web.count(dpsaPDF43))
		})
	}
}

func (s *ConnectorSuite) TestCrawl_IndexServerErrorFailsThePass() {
	s.web.set(dpsaIndex, response{status: http.StatusBadGateway})
	ctx := context.Background()

	p := drain(ctx, s.connector(publication43).Crawl(ctx, source(dpsaIndex)))

	s.Error(p.it.Err())
	s.Zero(p.pages)
}

// A document that cannot be used is skipped and counted; the pass goes on.
func (s *ConnectorSuite) TestCrawl_SkipsUnusableDocuments() {
	cases := []struct {
		name    string
		resp    response
		extract Extractor
		outcome string
	}{
		{name: "server error", resp: response{status: http.StatusInternalServerError}, outcome: DocFetchFailed},
		{name: "robots.txt disallows", resp: response{err: fmt.Errorf("x: %w", robots.ErrDisallowed)}, outcome: DocClosed},
		{name: "over the client's body cap", resp: response{err: fmt.Errorf("x: %w", httpx.ErrBodyTooLarge)}, outcome: DocTooLarge},
		{name: "html, not a pdf", resp: response{body: []byte("<html>moved</html>"), status: http.StatusOK}, outcome: DocNotPDF},
		{name: "over the size cap", resp: response{body: append([]byte("%PDF-1.4\n"), make([]byte, maxDocumentBytes)...), status: http.StatusOK}, outcome: DocTooLarge},
		{name: "malformed", resp: response{body: []byte("%PDF-1.4\nnot really"), status: http.StatusOK}, outcome: DocMalformed},
		{
			name: "over the parse limits", resp: response{body: []byte("%PDF-1.4\n"), status: http.StatusOK}, outcome: DocTooLarge,
			extract: func(context.Context, []byte, pdftext.Limits) ([]string, error) { return nil, pdftext.ErrTooLarge },
		},
		{
			name: "scanned", resp: response{body: []byte("%PDF-1.4\n"), status: http.StatusOK}, outcome: DocScanned,
			extract: func(context.Context, []byte, pdftext.Limits) ([]string, error) { return []string{"", " "}, nil },
		},
		{
			name: "layout the profile does not match", resp: response{body: []byte("%PDF-1.4\n"), status: http.StatusOK}, outcome: DocNoPosts,
			extract: func(context.Context, []byte, pdftext.Limits) ([]string, error) {
				return []string{strings.Repeat("Minutes of the board meeting held on Tuesday. ", 20)}, nil
			},
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.web.set(dpsaPDF42, tc.resp)
			ctx := context.Background()
			c := s.connector(publication43)
			real := c.extract
			c.extract = func(ctx context.Context, b []byte, l pdftext.Limits) ([]string, error) {
				switch {
				case len(b) == len(s.fixture("dpsa-psvc-43-2026.pdf")):
					return s.pages43, nil // read once in SetupSuite
				case tc.extract != nil && len(b) < 64:
					return tc.extract(ctx, b, l)
				}
				return real(ctx, b, l)
			}

			p := drain(ctx, c.Crawl(ctx, source(dpsaIndex)))

			s.Require().NoError(p.it.Err())
			var cur cursor
			s.Require().NoError(json.Unmarshal(p.it.Cursor(), &cur))
			s.Equal(map[string]int{DocParsed: 1, tc.outcome: 1}, cur.Docs)
			s.Equal(432, cur.Posts[PostEmitted], "circular 43 is still read")
		})
	}
}

// A 429 on a document stops the pass with the document still pending: the
// run backs off and resumes there, without re-reading the index.
func (s *ConnectorSuite) TestCrawl_RateLimitedDocumentResumesFromTheCursor() {
	ctx := context.Background()
	s.web.set(dpsaPDF43, response{err: fmt.Errorf("x: %w", crawlpolicy.ErrRateLimited), status: http.StatusTooManyRequests})
	c := s.connector(publication43)

	first := drain(ctx, c.Crawl(ctx, source(dpsaIndex)))

	s.ErrorIs(first.it.Err(), crawlpolicy.ErrRateLimited)
	s.Empty(first.jobs)
	cp := first.it.(connectors.CheckpointableIterator).Checkpoint()

	s.web.set(dpsaPDF43, response{body: s.fixture("dpsa-psvc-43-2026.pdf"), status: http.StatusOK})
	s.web.requests = nil
	resumed := drain(ctx, c.CrawlResume(ctx, source(dpsaIndex), cp))

	s.Require().NoError(resumed.it.Err())
	s.Zero(s.web.count(dpsaIndex), "the resumed pass does not read the index again")
	s.Equal(1, s.web.count(dpsaPDF43))
	s.Equal(1, s.web.count(dpsaPDF42))
	s.Greater(len(resumed.jobs), 432)
}

// A cursor naming a document the profile could not have chosen is not
// followed: the pass starts over from the index.
func (s *ConnectorSuite) TestCrawlResume_RejectsAForeignCursor() {
	ctx := context.Background()
	evil, err := json.Marshal(cursor{V: cursorVersion, Discovered: true, Pending: []string{"https://169.254.169.254/latest/meta-data.pdf"}})
	s.Require().NoError(err)
	c := s.connector(publication43)

	p := drain(ctx, c.CrawlResume(ctx, source(dpsaIndex), &connectors.CheckpointState{Cursor: evil}))

	s.Require().NoError(p.it.Err())
	s.Zero(s.web.count("https://169.254.169.254/latest/meta-data.pdf"))
	s.Equal(1, s.web.count(dpsaIndex))
}

func (s *ConnectorSuite) TestCrawl_UnknownBaseURLFails() {
	ctx := context.Background()

	p := drain(ctx, s.connector(publication43).Crawl(ctx, source("https://unknown.example/")))

	s.ErrorContains(p.it.Err(), "no profile")
	s.Empty(s.web.requests)
}

// No document on the index (no running adverts) ends the pass cleanly.
func (s *ConnectorSuite) TestCrawl_EmptyIndexEndsThePass() {
	s.web.set(knhIndex, response{body: []byte("<html><body>No vacancies right now</body></html>"), status: http.StatusOK})
	ctx := context.Background()

	p := drain(ctx, s.connector(publication43).Crawl(ctx, source(knhIndex)))

	s.Require().NoError(p.it.Err())
	s.Equal(1, p.pages)
	s.Empty(p.jobs)
	s.True(connectors.Exhausted(p.it))
	// Counted, so a hop that stopped matching (a page builder renaming the
	// element a scope names) shows on the dashboard, not only in logs.
	var cur cursor
	s.Require().NoError(json.Unmarshal(p.it.Cursor(), &cur))
	s.Equal(map[string]int{DocIndexEmpty: 1}, cur.Docs)
}

// Nandi's current-adverts tab is found by the page builder's element id;
// if the builder renames it, the pass finds nothing and says so.
func (s *ConnectorSuite) TestCrawl_NandiScopeThatNoLongerMatchesIsCounted() {
	page := strings.ReplaceAll(string(s.fixture("nandi-jobs.html")), "1557167629579-4ff39956-6d29", "renamed-tab")
	s.web.set(nandiIndex, response{body: []byte(page), status: http.StatusOK})
	ctx := context.Background()

	p := drain(ctx, s.connector(time.Date(2026, 5, 20, 6, 0, 0, 0, time.UTC)).Crawl(ctx, source(nandiIndex)))

	s.Require().NoError(p.it.Err())
	s.Empty(p.jobs)
	var cur cursor
	s.Require().NoError(json.Unmarshal(p.it.Cursor(), &cur))
	s.Equal(map[string]int{DocIndexEmpty: 1}, cur.Docs)
}

// A busy parser is not the document's fault: the pass stops and the
// document stays pending.
func (s *ConnectorSuite) TestCrawl_BusyParserKeepsTheDocumentPending() {
	ctx := context.Background()
	c := s.connector(publication43)
	c.extract = func(context.Context, []byte, pdftext.Limits) ([]string, error) { return nil, pdftext.ErrBusy }

	p := drain(ctx, c.Crawl(ctx, source(dpsaIndex)))

	s.ErrorIs(p.it.Err(), pdftext.ErrBusy)
	var cur cursor
	s.Require().NoError(json.Unmarshal(p.it.Cursor(), &cur))
	s.Equal([]string{dpsaPDF43, dpsaPDF42}, cur.Pending)
}

func (s *ConnectorSuite) TestCrawl_CancelledContextStops() {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	p := drain(ctx, s.connector(publication43).Crawl(ctx, source(dpsaIndex)))

	s.Error(p.it.Err())
	s.True(errors.Is(p.it.Err(), context.Canceled))
}

// Nandi lists current adverts, expired adverts and shortlists in tabs of
// one page: only the current tab is read, and its selection-panel notices
// are left out.
func (s *ConnectorSuite) TestCrawl_NandiReadsOnlyTheCurrentAdvertsTab() {
	ctx := context.Background()

	p := drain(ctx, s.connector(time.Date(2026, 5, 20, 6, 0, 0, 0, time.UTC)).Crawl(ctx, source(nandiIndex)))

	s.Require().NoError(p.it.Err())
	var pdfs []string
	for _, r := range s.web.requests {
		if strings.HasSuffix(r, ".pdf") {
			pdfs = append(pdfs, r)
		}
	}
	// The current tab also still lists two 2024 adverts; their posts are
	// long closed. No shortlist or selection notice is fetched.
	s.Equal([]string{
		nandiAdvert,
		"https://nandi.go.ke/wp-content/uploads/2024/11/Advert_No_CGN_NCPSB_05_2024%20-website_copy_Board.pdf",
		"https://nandi.go.ke/wp-content/uploads/2024/10/Advert_No_CGN_NCPSB_04_2024_Website_copy.pdf",
	}, pdfs)
	s.Len(p.jobs, 4)
}

// Meru lists advert pages; each shows its PDF embedded (object/embed),
// resolved against the page's <base href>. Notices and shortlists are not
// followed.
func (s *ConnectorSuite) TestCrawl_MeruFollowsAdvertPagesToTheirEmbeddedPDF() {
	ctx := context.Background()

	p := drain(ctx, s.connector(time.Date(2026, 7, 20, 6, 0, 0, 0, time.UTC)).Crawl(ctx, source(meruIndex)))

	s.Require().NoError(p.it.Err())
	s.Equal(1, s.web.count(meruPage))
	s.Equal(1, s.web.count(meruAdvert))
	for _, r := range s.web.requests {
		s.NotContains(r, "shortlist")
		s.NotContains(r, "notice")
	}
	s.Len(p.jobs, 8)
	s.Equal("meru-cpsb:MCPSB-07-2026:01", p.jobs[0].ExternalID)
}

// KUTRRH's careers page links the advert's job and person specifications;
// the booking form and quality policy in the page's footer are not read.
// After the closing date the same pass emits nothing.
func (s *ConnectorSuite) TestCrawl_KUTRRHReadsTheAdvertOnly() {
	ctx := context.Background()

	open := drain(ctx, s.connector(time.Date(2026, 11, 20, 6, 0, 0, 0, time.UTC)).Crawl(ctx, source(kutrrhIndex)))
	closed := drain(ctx, s.connector(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)).Crawl(ctx, source(kutrrhIndex)))

	s.Require().NoError(open.it.Err())
	s.Require().NoError(closed.it.Err())
	s.Equal(2, s.web.count(kutrrhAdvert))
	for _, r := range s.web.requests {
		s.NotContains(r, "Booking-Form")
		s.NotContains(r, "Quality_Policy")
	}
	s.Require().Len(open.jobs, 5)
	s.Equal("kutrrh:V-EMP-26-2026:1", open.jobs[0].ExternalID)
	s.Equal("Rheumatologist", open.jobs[0].Title)
	s.Equal("Kenyatta University Teaching, Referral and Research Hospital", open.jobs[0].IssuingEntity)
	s.Equal(kutrrhAdvert+"#page=2", open.jobs[0].ApplyURL, "page 1 is the cover")
	s.Empty(closed.jobs)
}

func TestSelectLinks_ReadsEmbeddedDocumentsAndBaseHref(t *testing.T) {
	page := []byte(`<html><head><base href="https://example.go.ke/"></head><body>
		<object data="assets/file/a.pdf#toolbar=0"></object><embed src="assets/file/a.pdf">
		<iframe src="/assets/file/b.pdf"></iframe><a href="resource/1-advert">x</a></body></html>`)
	hop := compiledHop{link: mustRe(`/assets/file/[^/]+\.pdf$`), max: 5}

	got, err := selectLinks(page, "https://example.go.ke/jobs/deep/page", hop)

	require.NoError(t, err)
	require.Equal(t, []string{"https://example.go.ke/assets/file/a.pdf", "https://example.go.ke/assets/file/b.pdf"}, got)
}

func TestSelectLinks_ScopeLimitsTheLinks(t *testing.T) {
	page := []byte(`<div id="current"><a href="/a.pdf">a</a></div><div id="expired"><a href="/b.pdf">b</a></div>`)
	hop := compiledHop{link: mustRe(`\.pdf$`), max: 5, scope: "#current"}

	got, err := selectLinks(page, "https://example.go.ke/", hop)

	require.NoError(t, err)
	require.Equal(t, []string{"https://example.go.ke/a.pdf"}, got)
}

func TestSelectLinks_KeepsPageOrderAndCap(t *testing.T) {
	page := []byte(`<a href="/a.pdf">a</a><a href="b.pdf#x">b</a><a href="/a.pdf">dup</a>
		<a href="mailto:x@y.z">m</a><a href="/form.pdf">form</a><a href="/c.pdf">c</a>`)
	hop := compiledHop{link: mustRe(`\.pdf$`), exclude: mustRe(`form`), max: 2}

	got, err := selectLinks(page, "https://example.go.ke/jobs/", hop)

	require.NoError(t, err)
	require.Equal(t, []string{"https://example.go.ke/a.pdf", "https://example.go.ke/jobs/b.pdf"}, got)
}

func mustRe(s string) *regexp.Regexp { return regexp.MustCompile(s) }

// KUTRRH's exclusion drops forms, shortlists and policies by a whole word
// of the file name, not a substring: an advert for a "Platform" or
// "Information" post is still read.
func TestKUTRRHDiscoveryExclusion(t *testing.T) {
	p := mustProfile(t, "kutrrh")
	link := regexp.MustCompile(p.Discover[0].LinkPattern)
	exclude := regexp.MustCompile(p.Discover[0].Exclude)
	const up = "https://www.kutrrh.go.ke/wp-content/uploads/2026/11/"
	cases := []struct {
		url  string
		read bool
	}{
		{up + "Job-Person-Specifications-for-Advertised-Empannelled-positions-Nov-2026.pdf", true},
		{up + "Advert-Platform-Informatics-Officer.pdf", true},
		{up + "Job-Advert-Health-Information-Officers.pdf", true},
		{up + "Job-Advert-Application-Form.pdf", false},
		{up + "Shortlisted-Candidates-for-Advertised-Positions.pdf", false},
		{up + "Interview-Schedule-Advertised-Positions.pdf", false},
		{"https://kutrrh.go.ke/wp-content/uploads/2021/01/Booking-Form-for-Counties-004.pdf", false},
	}
	for _, tc := range cases {
		read := link.MatchString(tc.url) && !exclude.MatchString(tc.url)
		require.Equal(t, tc.read, read, tc.url)
	}
}
