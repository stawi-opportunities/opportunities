package oracleorc

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opening"
)

const (
	botUA   = "opportunities-bot/2.0 (+https://stawicv.com)"
	siteURL = "https://ekum.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_2019"
)

var nrc = domain.Source{BaseURL: siteURL, Name: "Norwegian Refugee Council"}

func TestParseBoard(t *testing.T) {
	cases := []struct {
		in      string
		want    Board
		wantErr bool
	}{
		{in: siteURL, want: Board{Origin: "https://ekum.fa.em2.oraclecloud.com", Lang: "en", Site: "CX_2019"}},
		{in: siteURL + "/jobs?locationId=300000000480120&mode=location",
			want: Board{Origin: "https://ekum.fa.em2.oraclecloud.com", Lang: "en", Site: "CX_2019", LocationID: "300000000480120"}},
		{in: "https://FA-EVLJ-SAASFAPROD1.fa.ocs.oraclecloud.com/hcmUI/CandidateExperience/fr-FR/sites/CX_1001/",
			want: Board{Origin: "https://fa-evlj-saasfaprod1.fa.ocs.oraclecloud.com", Lang: "fr-FR", Site: "CX_1001"}},
		{in: "http://ekum.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_2019", wantErr: true},
		{in: "https://example.com/hcmUI/CandidateExperience/en/sites/CX_1", wantErr: true},
		{in: "https://ekum.fa.em2.oraclecloud.com:8443/hcmUI/CandidateExperience/en/sites/CX_1", wantErr: true},
		{in: "https://ekum.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites", wantErr: true},
		{in: "https://ekum.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1/job/22", wantErr: true},
		{in: "https://ekum.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX%2C1", wantErr: true},
		{in: siteURL + "?locationId=1,limit=5", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			got, err := ParseBoard(tc.in)
			if tc.wantErr {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestBoardURLs(t *testing.T) {
	b, err := ParseBoard(siteURL + "?locationId=42")
	require.NoError(t, err)
	assert.Equal(t, "https://ekum.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions"+
		"?onlyData=true&expand=requisitionList.secondaryLocations"+
		"&finder=findReqs;siteNumber=CX_2019,locationId=42,limit=100,offset=200,sortBy=POSTING_DATES_DESC", b.ListURL(200, 100))
	assert.Equal(t, "https://ekum.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitionDetails"+
		"?expand=all&onlyData=true&finder=ById;Id=%2222160%22,siteNumber=CX_2019", b.DetailURL("22160"))
	assert.Equal(t, siteURL+"/job/22160", b.JobURL("22160"))
}

// The recorded list page decodes into summaries, and the market filter
// keeps the Kenyan and Ugandan requisitions and drops the Chadian one.
func TestRecordedListPageAndMarketFilter(t *testing.T) {
	raw, err := os.ReadFile("testdata/iom-list.json")
	require.NoError(t, err)
	var page listResponse
	require.NoError(t, json.Unmarshal(raw, &page))
	require.Len(t, page.Items, 1)
	require.NotNil(t, page.Items[0].TotalJobsCount)
	assert.Equal(t, 3, *page.Items[0].TotalJobsCount)
	var kept []string
	for _, r := range page.Items[0].RequisitionList {
		if in, _ := marketStatus(r); in {
			kept = append(kept, r.ID)
		}
	}
	assert.Equal(t, []string{"24264", "24303"}, kept)
}

func TestInMarket(t *testing.T) {
	cases := []struct {
		name string
		r    summary
		want bool
	}{
		{"primary in market", summary{PrimaryLocationCountry: "ke"}, true},
		{"secondary in market", summary{PrimaryLocationCountry: "GB", SecondaryLocations: []location{{Name: "Abuja, Nigeria", CountryCode: "NG"}}}, true},
		{"outside the market", summary{PrimaryLocationCountry: "TD", PrimaryLocation: "Farchana, Chad"}, false},
		{"home based, open to Africa", summary{Title: "Programme Analyst, East and Southern Africa", PrimaryLocation: "Home Based", PrimaryLocationCountry: "U2"}, true},
		{"remote workplace naming a market country", summary{Title: "Data Analyst (Kenya nationals)", PrimaryLocation: "Anywhere", WorkplaceTypeCode: "ORA_REMOTE"}, true},
		{"home based elsewhere", summary{Title: "Consultant - Home Based - India", PrimaryLocation: "Home Based", PrimaryLocationCountry: "U2"}, false},
		{"Africa named but on site elsewhere", summary{Title: "Africa Desk Officer", PrimaryLocation: "Geneva, Switzerland", PrimaryLocationCountry: "CH"}, false},
		{"remote in the title but located elsewhere", summary{Title: "Remote Sensing Officer, Africa", PrimaryLocation: "Geneva, Switzerland", PrimaryLocationCountry: "CH"}, false},
		{"pseudo-code, country in the text", summary{PrimaryLocation: "Accra, Ghana", PrimaryLocationCountry: "U2"}, true},
		{"no code, country in the text", summary{PrimaryLocation: "Kampala, Uganda"}, true},
		{"South Sudan", summary{PrimaryLocation: "Juba, South Sudan", PrimaryLocationCountry: "SS"}, true},
		{"Somalia", summary{PrimaryLocation: "Mogadishu, Somalia", PrimaryLocationCountry: "SO"}, true},
		{"Burundi", summary{PrimaryLocation: "Bujumbura, Burundi", PrimaryLocationCountry: "BI"}, true},
		{"DR Congo", summary{PrimaryLocation: "Goma, Democratic Republic of the Congo", PrimaryLocationCountry: "CD"}, true},
		{"Republic of the Congo is not DR Congo", summary{PrimaryLocation: "Brazzaville, Congo", PrimaryLocationCountry: "CG"}, false},
		{"home based, open to South Sudan nationals", summary{Title: "Consultant (South Sudan)", PrimaryLocation: "Home Based", PrimaryLocationCountry: "U2"}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			in, known := marketStatus(tc.r)
			assert.Equal(t, tc.want, in)
			assert.True(t, known)
		})
	}
	_, known := marketStatus(summary{Title: "Driver", PrimaryLocation: "Field office"})
	assert.False(t, known, "no country and not remote: cannot tell")
	_, known = marketStatus(summary{Title: "Remote Sensing Officer", PrimaryLocation: "Field office"})
	assert.False(t, known, "remote only by its title, no location: cannot tell")
}

// fakeORC serves a board of generated requisitions the way ORC does: the
// paging inside the finder, TotalJobsCount on every page, one detail per id
// built from a recorded detail.
type fakeORC struct {
	t      *testing.T
	mu     sync.Mutex
	rows   []summary
	detail map[string]any // recorded detail, Id/Title/location rewritten per row

	total        *int           // reported TotalJobsCount (len(rows) when nil)
	totalOnPage  map[int]int    // offset → TotalJobsCount override
	pageRows     map[int][]int  // offset → row indexes served instead
	listStatus   map[int]int    // offset → status
	detailStatus map[string]int // id → status
	emptyDetail  map[string]bool
	detailAs     map[string]string // id → id the detail answers with
	rawList      map[int]string    // offset → raw list body
	robots       string
	// closedQuery: a request whose decoded URL contains it answers as the
	// opt-out list would (crawlpolicy.ErrOptedOut), unrecorded.
	closedQuery string
	// afterList runs after the n-th list request is served (1-based).
	afterList func(f *fakeORC, n int)

	lists   []string // offsets requested
	details []string // ids requested
	uas     map[string]bool
}

var (
	finderOffset = regexp.MustCompile(`offset=(\d+)`)
	finderLimit  = regexp.MustCompile(`limit=(\d+)`)
	finderID     = regexp.MustCompile(`Id="([^"]+)"`)
)

func newFake(t *testing.T, n int, market func(i int) bool) *fakeORC {
	t.Helper()
	raw, err := os.ReadFile("testdata/iom-detail.json")
	require.NoError(t, err)
	var d struct {
		Items []map[string]any `json:"items"`
	}
	require.NoError(t, json.Unmarshal(raw, &d))
	f := &fakeORC{t: t, detail: d.Items[0], uas: map[string]bool{}}
	for i := range n {
		r := summary{ID: strconv.Itoa(10000 + i), Title: fmt.Sprintf("Role %d", i), PrimaryLocation: "Farchana, Chad", PrimaryLocationCountry: "TD",
			SecondaryLocations: []location{}}
		if market(i) {
			r.PrimaryLocation, r.PrimaryLocationCountry = "Nairobi, Kenya", "KE"
		}
		f.rows = append(f.rows, r)
	}
	return f
}

func everyOther(i int) bool { return i%2 == 0 }

func (f *fakeORC) respond(status int, v any) (*http.Response, error) {
	var b []byte
	switch x := v.(type) {
	case []byte:
		b = x
	case string:
		b = []byte(x)
	default:
		b, _ = json.Marshal(v)
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b))}, nil
}

func (f *fakeORC) Do(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.uas[req.Header.Get("User-Agent")] = true
	// The finder holds ';', which url.ParseQuery rejects: read it raw.
	finder, _ := url.QueryUnescape(req.URL.RawQuery)
	if f.closedQuery != "" && strings.Contains(req.URL.Path+"?"+finder, f.closedQuery) {
		return nil, fmt.Errorf("%s: %w", req.URL, crawlpolicy.ErrOptedOut)
	}
	switch {
	case req.URL.Path == "/robots.txt":
		if f.robots == "" {
			return f.respond(404, "")
		}
		return f.respond(200, f.robots)
	case strings.HasSuffix(req.URL.Path, "/recruitingCEJobRequisitions"):
		off, _ := strconv.Atoi(finderOffset.FindStringSubmatch(finder)[1])
		lim, _ := strconv.Atoi(finderLimit.FindStringSubmatch(finder)[1])
		f.lists = append(f.lists, strconv.Itoa(off))
		if f.afterList != nil {
			defer f.afterList(f, len(f.lists))
		}
		if s, ok := f.listStatus[off]; ok {
			return f.respond(s, "")
		}
		if b, ok := f.rawList[off]; ok {
			return f.respond(200, b)
		}
		total := len(f.rows)
		if f.total != nil {
			total = *f.total
		}
		if v, ok := f.totalOnPage[off]; ok {
			total = v
		}
		var rows []summary
		if idx, ok := f.pageRows[off]; ok {
			for _, i := range idx {
				rows = append(rows, f.rows[i])
			}
		} else {
			for i := off; i < min(off+lim, len(f.rows)); i++ {
				rows = append(rows, f.rows[i])
			}
		}
		return f.respond(200, map[string]any{
			"items":   []any{map[string]any{"TotalJobsCount": total, "Limit": lim, "Offset": off, "requisitionList": rows}},
			"count":   1,
			"hasMore": false,
		})
	case strings.HasSuffix(req.URL.Path, "/recruitingCEJobRequisitionDetails"):
		id := finderID.FindStringSubmatch(finder)[1]
		f.details = append(f.details, id)
		if s, ok := f.detailStatus[id]; ok {
			return f.respond(s, "")
		}
		if f.emptyDetail[id] {
			return f.respond(200, `{"items":[],"count":0,"hasMore":false}`)
		}
		d := map[string]any{}
		for k, v := range f.detail {
			d[k] = v
		}
		for _, r := range f.rows {
			if r.ID == id {
				d["Id"], d["Title"], d["PrimaryLocation"], d["PrimaryLocationCountry"] = r.ID, r.Title, r.PrimaryLocation, r.PrimaryLocationCountry
			}
		}
		if other, ok := f.detailAs[id]; ok {
			d["Id"] = other
		}
		return f.respond(200, map[string]any{"items": []any{d}, "count": 1})
	}
	return f.respond(404, "")
}

func (f *fakeORC) counts() (lists, details int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.lists), len(f.details)
}

func newConnector(f *fakeORC, optOuts ...crawlpolicy.OptOutRule) *Connector {
	return New(httpx.NewClientFromDoer(f, botUA).HonourCrawlDelay().
		WithOptOuts(crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList(optOuts))))
}

func drain(ctx context.Context, it connectors.CrawlIterator, pages int) []domain.ExternalOpportunity {
	var out []domain.ExternalOpportunity
	for range pages {
		if !it.Next(ctx) {
			break
		}
		out = append(out, it.Items()...)
	}
	return out
}

// The recorded IOM detail maps onto a complete listing: the requisition id
// as external id, the career-site job page as apply URL, the HTML body, the
// Kenyan anchor and the posting window.
func TestCrawlMapsTheRecordedDetail(t *testing.T) {
	f := newFake(t, 1, func(int) bool { return true })
	f.rows[0] = summary{ID: "24264", Title: "x", PrimaryLocation: "Nairobi - SO11, Kenya", PrimaryLocationCountry: "KE", SecondaryLocations: []location{}}
	f.detail["Id"] = "24264"
	it := newConnector(f).Crawl(context.Background(), nrc)
	got := drain(context.Background(), it, 3)
	require.NoError(t, it.Err())
	require.Len(t, got, 1)
	j := got[0]
	assert.Equal(t, "job", j.Kind)
	assert.Equal(t, "24264", j.ExternalID)
	assert.Equal(t, siteURL+"/job/24264", j.ApplyURL)
	assert.Equal(t, j.ApplyURL, j.SourceURL)
	assert.Equal(t, "Norwegian Refugee Council", j.IssuingEntity)
	assert.Contains(t, j.Description, "<p>")
	assert.Contains(t, j.Description, "Required Qualifications", "qualifications section joined into the body")
	require.NotNil(t, j.AnchorLocation)
	assert.Equal(t, "KE", j.AnchorLocation.Country)
	assert.Equal(t, "Nairobi - SO11", j.AnchorLocation.City)
	require.NotNil(t, j.PostedAt)
	assert.Equal(t, "2026-11-26T06:55:14Z", j.PostedAt.Format("2006-01-02T15:04:05Z07:00"))
	require.NotNil(t, j.Deadline)
	assert.Equal(t, "2026-12-09", j.Deadline.Format("2006-01-02"))
	assert.Equal(t, domain.SourceOracleORC, j.Source)
	assert.Equal(t, "oracle_orc", j.Attributes["ats_platform"])
	assert.False(t, j.Remote, "\"(Homebased)\" in the title, but the role has a concrete location")
	assert.Equal(t, map[string]bool{botUA: true}, f.uas, "only the bot's own User-Agent is sent")
}

// Mr Price splits the body across description, responsibilities and
// qualifications; all three are kept, in order.
func TestDescriptionJoinsTheSections(t *testing.T) {
	raw, err := os.ReadFile("testdata/mrprice-detail.json")
	require.NoError(t, err)
	var d detailResponse
	require.NoError(t, json.Unmarshal(raw, &d))
	require.Len(t, d.Items, 1)
	desc := description(d.Items[0])
	r := d.Items[0]
	for _, part := range []string{r.ExternalDescriptionStr, r.ExternalResponsibilitiesStr, r.ExternalQualificationsStr} {
		require.NotEmpty(t, part)
		assert.Contains(t, desc, strings.TrimSpace(part))
	}
	assert.Less(t, strings.Index(desc, strings.TrimSpace(r.ExternalResponsibilitiesStr)), strings.Index(desc, strings.TrimSpace(r.ExternalQualificationsStr)))
	it := &iter{board: Board{Origin: "https://fa-etyi-saasfaprod1.fa.ocs.oraclecloud.com", Lang: "en", Site: "CX_1001"}}
	opp := it.mapDetail(r)
	require.NotNil(t, opp.AnchorLocation)
	assert.Equal(t, "ZA", opp.AnchorLocation.Country)
	assert.Nil(t, opp.Deadline, "no closing date posted")
}

// The list is read once per pass across every page; details follow a
// batch per page; a slice's checkpoint resumes with the remaining details
// and no new list read; the full pass is complete.
func TestCrawlPagesResumesAndCompletes(t *testing.T) {
	f := newFake(t, 250, everyOther) // 125 in the market, 3 list pages
	c := newConnector(f)
	ctx := context.Background()

	first := c.Crawl(ctx, nrc)
	got := drain(ctx, first, 2)
	require.NoError(t, first.Err())
	assert.Len(t, got, 2*detailBatch)
	assert.False(t, connectors.Exhausted(first))
	lists, details := f.counts()
	assert.Equal(t, 3, lists, "the whole list in the first page of the pass")
	assert.Equal(t, 2*detailBatch, details)
	complete, reason := connectors.Completeness(first)
	assert.False(t, complete)
	assert.Equal(t, "not_exhausted", reason)

	cp := first.(connectors.CheckpointableIterator).Checkpoint()
	require.NotNil(t, cp)
	var cur cursor
	require.NoError(t, json.Unmarshal(cp.Cursor, &cur))
	assert.True(t, cur.Listed)
	assert.Len(t, cur.Pending, 125-2*detailBatch)
	assert.Equal(t, 250, cur.Total)
	assert.Equal(t, 3+2, cp.PageIdx, "three list pages, then two detail batches")

	second := c.CrawlResume(ctx, nrc, cp)
	rest := drain(ctx, second, 100)
	require.NoError(t, second.Err())
	assert.Len(t, rest, 125-2*detailBatch)
	assert.True(t, connectors.Exhausted(second))
	assert.False(t, second.Next(ctx))
	lists, details = f.counts()
	assert.Equal(t, 3, lists, "no list read on resume")
	assert.Equal(t, 125, details, "every market requisition's detail fetched exactly once")
	complete, reason = connectors.Completeness(second)
	assert.True(t, complete, reason)

	seen := map[string]bool{}
	for _, j := range append(got, rest...) {
		require.False(t, seen[j.ExternalID], "duplicate %s", j.ExternalID)
		seen[j.ExternalID] = true
		assert.Equal(t, "KE", j.AnchorLocation.Country)
	}
}

// A board with no requisition in the market is a complete pass with no
// listings (it observed the whole board), and fetches no detail.
func TestNoMarketRequisitionsIsCompleteAndEmpty(t *testing.T) {
	f := newFake(t, 30, func(int) bool { return false })
	it := newConnector(f).Crawl(context.Background(), nrc)
	require.True(t, it.Next(context.Background()))
	assert.Empty(t, it.Items())
	assert.True(t, connectors.Exhausted(it))
	complete, reason := connectors.Completeness(it)
	assert.True(t, complete, reason)
	_, details := f.counts()
	assert.Zero(t, details)
}

func intp(v int) *int { return &v }

// Anything short of a whole, consistent read of the board truncates the
// pass, whatever was emitted.
func TestCompletenessTruncations(t *testing.T) {
	cases := []struct {
		name   string
		rows   int
		setup  func(f *fakeORC)
		reason string
		ended  bool // the pass ended before every market detail was tried
		// noDetails: the pass ends without any detail request.
		noDetails bool
	}{
		{name: "a detail fails", rows: 30, reason: TruncatedDetailFetch,
			setup: func(f *fakeORC) { f.detailStatus = map[string]int{"10002": 500} }},
		{name: "a detail answers 404", rows: 30, reason: TruncatedDetailFetch,
			setup: func(f *fakeORC) { f.detailStatus = map[string]int{"10002": 404} }},
		{name: "a detail answers without the requisition", rows: 30, reason: TruncatedDetailMissing,
			setup: func(f *fakeORC) { f.emptyDetail = map[string]bool{"10004": true} }},
		{name: "a detail is rate-limited", rows: 30, reason: TruncatedRateLimited, ended: true,
			setup: func(f *fakeORC) { f.detailStatus = map[string]int{"10002": 429} }},
		{name: "the total moves between list pages", rows: 150, reason: TruncatedListChanged,
			setup: func(f *fakeORC) { f.totalOnPage = map[int]int{99: 151} }},
		{name: "a requisition closes between list pages", rows: 150, reason: TruncatedListChanged,
			setup: func(f *fakeORC) {
				f.afterList = func(f *fakeORC, n int) {
					if n == 1 {
						f.rows = append(f.rows[:5:5], f.rows[6:]...)
					}
				}
			}},
		{name: "one closes and one opens between list pages (total unchanged)", rows: 150, reason: TruncatedListUnstable,
			setup: func(f *fakeORC) {
				f.afterList = func(f *fakeORC, n int) {
					if n == 1 {
						// Row 5 closes; a requisition posted with an older
						// date lands below the page boundary. Row 100 slides
						// up to offset 99, which page two would not read.
						rows := append(f.rows[:5:5], f.rows[6:130]...)
						rows = append(rows, summary{ID: "late", Title: "Late", PrimaryLocation: "Nairobi, Kenya", PrimaryLocationCountry: "KE", SecondaryLocations: []location{}})
						f.rows = append(rows, f.rows[130:]...)
					}
				}
			}},
		{name: "a requisition opens above the boundary between list pages (total unchanged by a close below)", rows: 150, reason: TruncatedListUnstable,
			setup: func(f *fakeORC) {
				f.afterList = func(f *fakeORC, n int) {
					if n == 1 {
						rows := append([]summary{{ID: "new", Title: "New", PrimaryLocation: "Nairobi, Kenya", PrimaryLocationCountry: "KE", SecondaryLocations: []location{}}}, f.rows[:140]...)
						f.rows = append(rows, f.rows[141:]...)
					}
				}
			}},
		{name: "a requisition repeats across list pages", rows: 150, reason: TruncatedListUnstable,
			setup: func(f *fakeORC) {
				idx := []int{99, 99} // overlap row, then page one's last row again
				for i := 101; i < 150; i++ {
					idx = append(idx, i)
				}
				f.pageRows = map[int][]int{99: idx} // row 100 never listed
			}},
		{name: "a later list page is unreadable", rows: 150, reason: TruncatedListFailed,
			setup: func(f *fakeORC) { f.rawList = map[int]string{99: `{"items":[]}`} }},
		{name: "a row without any country", rows: 30, reason: TruncatedLocationUnknown,
			setup: func(f *fakeORC) { f.rows[3].PrimaryLocation, f.rows[3].PrimaryLocationCountry = "Field office", "" }},
		{name: "a detail answers with another requisition", rows: 30, reason: TruncatedDetailMissing,
			setup: func(f *fakeORC) { f.detailAs = map[string]string{"10002": "10003"} }},
		{name: "a market row with an unusable id", rows: 30, reason: TruncatedBadID,
			setup: func(f *fakeORC) { f.rows[2].ID = `1",x` }},
		{name: "fewer requisitions than the total", rows: 40, reason: TruncatedCountMismatch,
			setup: func(f *fakeORC) { f.total = intp(41) }},
		{name: "a short page before the total", rows: 150, reason: TruncatedCountMismatch,
			setup: func(f *fakeORC) { f.total = intp(250) }},
		{name: "an empty board", rows: 0, reason: TruncatedEmptyBoard},
		{name: "a later list page is rate-limited", rows: 150, reason: TruncatedRateLimited, noDetails: true,
			setup: func(f *fakeORC) { f.listStatus = map[int]int{99: 429} }},
		{name: "a later list page is on the opt-out list", rows: 150, reason: TruncatedPageClosed,
			setup: func(f *fakeORC) { f.closedQuery = "offset=99," }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, tc.rows, everyOther)
			if tc.setup != nil {
				tc.setup(f)
			}
			it := newConnector(f).Crawl(context.Background(), nrc)
			got := drain(context.Background(), it, 100)
			require.NoError(t, it.Err())
			assert.True(t, connectors.Exhausted(it))
			complete, reason := connectors.Completeness(it)
			assert.False(t, complete)
			assert.Equal(t, tc.reason, reason)
			_, details := f.counts()
			if tc.ended {
				assert.Less(t, details, (tc.rows+1)/2, "no detail after the rate limit")
			}
			if tc.noDetails {
				assert.Zero(t, details, "no detail after the list was rate-limited")
			}
			assert.LessOrEqual(t, len(got), details)
		})
	}
}

// A requisition listed twice on one page (ORC does this) is read once and
// does not break completeness when the total counts it once.
func TestRepeatWithinAPageIsTolerated(t *testing.T) {
	f := newFake(t, 5, func(int) bool { return true })
	f.pageRows = map[int][]int{0: {0, 1, 2, 2, 3, 4}}
	it := newConnector(f).Crawl(context.Background(), nrc)
	got := drain(context.Background(), it, 5)
	require.NoError(t, it.Err())
	assert.Len(t, got, 5)
	complete, reason := connectors.Completeness(it)
	assert.True(t, complete, reason)
}

// The list snapshot stops at the cap; the pass is then truncated.
func TestListStopsAtTheCap(t *testing.T) {
	f := newFake(t, maxRequisitions+50, func(int) bool { return false })
	it := newConnector(f).Crawl(context.Background(), nrc)
	drain(context.Background(), it, 10)
	lists, _ := f.counts()
	assert.Equal(t, maxRequisitions/listPageSize, lists)
	complete, reason := connectors.Completeness(it)
	assert.False(t, complete)
	assert.Equal(t, TruncatedMaxItems, reason)
}

// The truncation survives a resume: a later slice cannot report the pass
// complete after an earlier slice lost a detail.
func TestTruncationSurvivesResume(t *testing.T) {
	f := newFake(t, 60, everyOther)
	f.detailStatus = map[string]int{"10000": 500}
	c := newConnector(f)
	ctx := context.Background()
	first := c.Crawl(ctx, nrc)
	drain(ctx, first, 1)
	cp := first.(connectors.CheckpointableIterator).Checkpoint()
	second := c.CrawlResume(ctx, nrc, cp)
	drain(ctx, second, 10)
	require.NoError(t, second.Err())
	complete, reason := connectors.Completeness(second)
	assert.False(t, complete)
	assert.Equal(t, TruncatedDetailFetch, reason)
}

// An unreadable cursor starts a new pass, never a complete one.
func TestBadCursorStartsATruncatedPass(t *testing.T) {
	for _, raw := range []string{`{"page":3}`, `not json`, `{"v":1,"listed":true,"pending":["1\",x"]}`} {
		f := newFake(t, 10, everyOther)
		it := newConnector(f).CrawlResume(context.Background(), nrc, &connectors.CheckpointState{Cursor: json.RawMessage(raw)})
		got := drain(context.Background(), it, 5)
		require.NoError(t, it.Err())
		assert.Len(t, got, 5)
		complete, reason := connectors.Completeness(it)
		assert.False(t, complete, raw)
		assert.Equal(t, TruncatedBadCursor, reason)
	}
}

// The first list page failing fails the run (it retries later); nothing is
// claimed about the board.
func TestFirstListPageFailureIsAnError(t *testing.T) {
	f := newFake(t, 10, everyOther)
	f.listStatus = map[int]int{0: 503}
	it := newConnector(f).Crawl(context.Background(), nrc)
	assert.False(t, it.Next(context.Background()))
	require.Error(t, it.Err())
	complete, _ := connectors.Completeness(it)
	assert.False(t, complete)
}

func TestCrawlRejectsANonORCBaseURL(t *testing.T) {
	it := newConnector(newFake(t, 1, everyOther)).Crawl(context.Background(), domain.Source{BaseURL: "https://example.com/careers"})
	assert.False(t, it.Next(context.Background()))
	require.Error(t, it.Err())
}

// The opt-out list is checked on every fetch through the shared client.
// Closing the API closes the board (the opted_out wait, no request made);
// closing every detail is the same wait; closing one detail skips it and
// truncates the pass. robots.txt closing everything changes nothing.
func TestOptedOut(t *testing.T) {
	const api = "https://ekum.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/"
	cases := []struct {
		name     string
		optOut   string
		closed   string
		wantWait bool
		kept     int
		lists    int
		details  int
	}{
		{name: "the whole API", optOut: api, wantWait: true},
		{name: "every detail", optOut: api + "recruitingCEJobRequisitionDetails", wantWait: true, lists: 1},
		{name: "one detail", closed: `Id="10002"`, kept: 4, lists: 1, details: 4},
		{name: "robots.txt disallowing everything does not block", kept: 5, lists: 1, details: 5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, 10, everyOther)
			f.robots = "User-agent: *\nDisallow: /"
			f.closedQuery = tc.closed
			var rules []crawlpolicy.OptOutRule
			if tc.optOut != "" {
				rules = append(rules, crawlpolicy.OptOutRule{Kind: crawlpolicy.OptOutURLPrefix, Value: tc.optOut})
			}
			it := newConnector(f, rules...).Crawl(context.Background(), nrc)
			got := drain(context.Background(), it, 5)
			assert.Len(t, got, tc.kept)
			lists, details := f.counts()
			assert.Equal(t, tc.lists, lists, "no opted-out list request")
			assert.Equal(t, tc.details, details, "no opted-out detail request")
			if tc.wantWait {
				require.ErrorIs(t, it.Err(), crawlpolicy.ErrOptedOut)
				return
			}
			require.NoError(t, it.Err())
			complete, reason := connectors.Completeness(it)
			if tc.closed == "" {
				assert.True(t, complete, reason)
				return
			}
			assert.False(t, complete)
			assert.Equal(t, TruncatedDetailClosed, reason)
		})
	}
}

// A board whose total is a whole number of pages ends on the overlapping
// last page and is complete.
func TestTotalOnAPageBoundaryIsComplete(t *testing.T) {
	f := newFake(t, 2*listPageSize, func(int) bool { return false })
	it := newConnector(f).Crawl(context.Background(), nrc)
	drain(context.Background(), it, 2)
	require.NoError(t, it.Err())
	complete, reason := connectors.Completeness(it)
	assert.True(t, complete, reason)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, []string{"0", "99", "199"}, f.lists, "page two overlaps page one by a row; a full last page is followed by one more request")
}

// A row listed twice in one page that the total also counts twice leaves
// fewer distinct requisitions than the total: not a full view.
func TestRepeatCountedInTheTotalIsAMismatch(t *testing.T) {
	f := newFake(t, 5, func(int) bool { return true })
	f.pageRows = map[int][]int{0: {0, 1, 2, 2, 3, 4}}
	f.total = intp(6)
	it := newConnector(f).Crawl(context.Background(), nrc)
	drain(context.Background(), it, 5)
	complete, reason := connectors.Completeness(it)
	assert.False(t, complete)
	assert.Equal(t, TruncatedCountMismatch, reason)
}

// cancelOnDetail cancels the crawl's context when the n-th detail is asked.
type cancelOnDetail struct {
	*fakeORC
	n      int
	cancel context.CancelFunc
}

func (c *cancelOnDetail) Do(req *http.Request) (*http.Response, error) {
	if strings.HasSuffix(req.URL.Path, "/recruitingCEJobRequisitionDetails") {
		c.n--
		if c.n == 0 {
			c.cancel()
			return nil, context.Canceled
		}
	}
	return c.fakeORC.Do(req)
}

// A slice cancelled mid-batch fails without dropping the requisition it was
// fetching: the batch is fetched again from the last checkpoint, and the
// iterator never reports the pass complete.
func TestCancelMidBatchKeepsTheRequisition(t *testing.T) {
	f := newFake(t, 40, everyOther) // 20 in the market
	c := newConnector(f)
	first := c.Crawl(context.Background(), nrc)
	require.True(t, first.Next(context.Background()))
	cp := first.(connectors.CheckpointableIterator).Checkpoint()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cd := &cancelOnDetail{fakeORC: f, n: 3, cancel: cancel}
	resumed := New(httpx.NewClientFromDoer(cd, botUA).HonourCrawlDelay()).CrawlResume(ctx, nrc, cp)
	assert.False(t, resumed.Next(ctx))
	require.Error(t, resumed.Err())
	complete, _ := connectors.Completeness(resumed)
	assert.False(t, complete)
	var cur cursor
	require.NoError(t, json.Unmarshal(resumed.(*iter).Cursor(), &cur))
	assert.Len(t, cur.Pending, 10-2, "the two fetched are done; the cancelled one is still pending")

	// The handler resumes from the last persisted checkpoint: the whole
	// batch again, and the pass completes.
	again := c.CrawlResume(context.Background(), nrc, cp)
	got := drain(context.Background(), again, 5)
	require.NoError(t, again.Err())
	assert.Len(t, got, 10)
	complete, reason := connectors.Completeness(again)
	assert.True(t, complete, reason)
}

// After a detail answers 429 the pass has ended: a resumed slice fetches
// nothing more and still reports the truncation.
func TestRateLimitStopSurvivesResume(t *testing.T) {
	f := newFake(t, 60, everyOther)
	f.detailStatus = map[string]int{"10002": 429}
	c := newConnector(f)
	it := c.Crawl(context.Background(), nrc)
	require.True(t, it.Next(context.Background()))
	assert.True(t, connectors.Exhausted(it))
	cp := it.(connectors.CheckpointableIterator).Checkpoint()
	_, before := f.counts()
	resumed := c.CrawlResume(context.Background(), nrc, cp)
	drain(context.Background(), resumed, 5)
	_, after := f.counts()
	assert.Equal(t, before, after)
	complete, reason := connectors.Completeness(resumed)
	assert.False(t, complete)
	assert.Equal(t, TruncatedRateLimited, reason)
}

// The opt-out list refusing every detail is the opted_out wait even when
// the pass spans slices.
func TestEveryDetailOptedOutAcrossSlices(t *testing.T) {
	f := newFake(t, 40, everyOther)
	c := newConnector(f, crawlpolicy.OptOutRule{Kind: crawlpolicy.OptOutURLPrefix,
		Value: "https://ekum.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitionDetails"})
	first := c.Crawl(context.Background(), nrc)
	require.True(t, first.Next(context.Background()))
	require.NoError(t, first.Err())
	cp := first.(connectors.CheckpointableIterator).Checkpoint()
	second := c.CrawlResume(context.Background(), nrc, cp)
	drain(context.Background(), second, 5)
	require.ErrorIs(t, second.Err(), crawlpolicy.ErrOptedOut)
}

// A full last page is followed by one more request; rows found there that
// the reported total did not count leave the pass truncated.
func TestRowsBeyondTheReportedTotalAreAMismatch(t *testing.T) {
	f := newFake(t, 2*listPageSize+1, func(int) bool { return false })
	f.total = intp(2 * listPageSize)
	it := newConnector(f).Crawl(context.Background(), nrc)
	drain(context.Background(), it, 3)
	require.NoError(t, it.Err())
	complete, reason := connectors.Completeness(it)
	assert.False(t, complete)
	assert.Equal(t, TruncatedCountMismatch, reason)
}

// A board larger than one list step is listed over several pages of the
// run, each a page with no listings and a checkpoint; a slice that stops
// mid-list resumes the list where it was, and the pass completes.
func TestListSpansSteps(t *testing.T) {
	f := newFake(t, 2500, func(i int) bool { return i%100 == 0 }) // 25 in the market
	c := newConnector(f)
	ctx := context.Background()

	first := c.Crawl(ctx, nrc)
	require.True(t, first.Next(ctx))
	assert.Empty(t, first.Items())
	assert.False(t, connectors.Exhausted(first))
	lists, details := f.counts()
	assert.Equal(t, listPagesPerStep, lists)
	assert.Zero(t, details)
	cp := first.(connectors.CheckpointableIterator).Checkpoint()
	var cur cursor
	require.NoError(t, json.Unmarshal(cp.Cursor, &cur))
	assert.False(t, cur.Listed)
	assert.Equal(t, 1000, cur.Offset)
	assert.Len(t, cur.Seen, 1000)
	assert.Len(t, cur.Pending, 10)

	second := c.CrawlResume(ctx, nrc, cp)
	got := drain(ctx, second, 20)
	require.NoError(t, second.Err())
	assert.Len(t, got, 25)
	lists, details = f.counts()
	assert.Equal(t, 26, lists, "every page read once, plus the request after the full last page")
	assert.Equal(t, 25, details)
	complete, reason := connectors.Completeness(second)
	assert.True(t, complete, reason)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Equal(t, "999", f.lists[10], "the resumed list overlaps the last page read")
}

// The list step also stops on its time budget, so slow pages cannot hold
// one Next past the slice.
func TestListStepStopsOnItsBudget(t *testing.T) {
	f := newFake(t, 1000, func(int) bool { return false })
	it := newConnector(f).Crawl(context.Background(), nrc).(*iter)
	clock := time.Unix(0, 0)
	it.now = func() time.Time {
		clock = clock.Add(listStepBudget / 2)
		return clock
	}
	require.True(t, it.Next(context.Background()))
	lists, _ := f.counts()
	assert.Less(t, lists, listPagesPerStep)
	assert.False(t, it.cur.Listed)
}

// A list row without secondaryLocations (the expand not honoured) could
// hide a market location: the pass is truncated.
func TestMissingSecondaryLocationsTruncates(t *testing.T) {
	f := newFake(t, 3, func(int) bool { return true })
	f.rawList = map[int]string{0: `{"items":[{"TotalJobsCount":3,"requisitionList":[
		{"Id":"10000","Title":"A","PrimaryLocation":"Nairobi, Kenya","PrimaryLocationCountry":"KE","secondaryLocations":[]},
		{"Id":"10001","Title":"B","PrimaryLocation":"Farchana, Chad","PrimaryLocationCountry":"TD"},
		{"Id":"10002","Title":"C","PrimaryLocation":"Kampala, Uganda","PrimaryLocationCountry":"UG","secondaryLocations":null}]}]}`}
	it := newConnector(f).Crawl(context.Background(), nrc)
	got := drain(context.Background(), it, 3)
	require.NoError(t, it.Err())
	assert.Len(t, got, 2)
	complete, reason := connectors.Completeness(it)
	assert.False(t, complete)
	assert.Equal(t, TruncatedLocationsMissing, reason)
}

// A pod on the opt-out list is refused by the shared client before any
// request: the run ends in the opted_out wait. A site whose employer's terms
// once excluded it (UNDP) is crawled like any other.
func TestOptedOutSiteIsNeverFetched(t *testing.T) {
	f := newFake(t, 3, func(int) bool { return true })
	undp := domain.Source{BaseURL: "https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1"}
	it := newConnector(f).Crawl(context.Background(), undp)
	require.True(t, it.Next(context.Background()), "terms no longer gate crawling")
	require.NoError(t, it.Err())

	f = newFake(t, 3, func(int) bool { return true })
	it = newConnector(f, crawlpolicy.OptOutRule{Kind: crawlpolicy.OptOutDomain, Value: "estm.fa.em2.oraclecloud.com"}).
		Crawl(context.Background(), undp)
	assert.False(t, it.Next(context.Background()))
	require.ErrorIs(t, it.Err(), crawlpolicy.ErrOptedOut)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Empty(t, f.lists)
	assert.Empty(t, f.uas, "no request at all, robots.txt included")
}

// Sites on one host (one Oracle pod) share one pace; another pod has its
// own.
func TestSitesOnAPodSharePacing(t *testing.T) {
	lim := httpx.NewHostLimiter(0)
	var mu sync.Mutex
	hosts := map[string]int{}
	lim.OnGrant(func(host string, _ time.Time) {
		mu.Lock()
		hosts[host]++
		mu.Unlock()
	})
	for _, base := range []string{siteURL, "https://ekum.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_7",
		"https://abcd.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_7"} {
		f := newFake(t, 1, func(int) bool { return true })
		c := New(httpx.NewClientFromDoer(f, botUA), WithHostLimiter(lim))
		drain(context.Background(), c.Crawl(context.Background(), domain.Source{BaseURL: base}), 2)
	}
	mu.Lock()
	defer mu.Unlock()
	assert.Equal(t, map[string]int{"ekum.fa.em2.oraclecloud.com": 4, "abcd.fa.em2.oraclecloud.com": 2}, hosts)
}

// A transient failure on a later list page fails the slice (the run retries
// from its last checkpoint) instead of ending the pass truncated; the retry
// reads the list on from that page and the pass completes.
func TestLaterListPageFailureRetriesFromTheCheckpoint(t *testing.T) {
	f := newFake(t, 1500, func(i int) bool { return i%100 == 0 })
	c := newConnector(f)
	ctx := context.Background()
	first := c.Crawl(ctx, nrc)
	require.True(t, first.Next(ctx)) // pages 0-9
	cp := first.(connectors.CheckpointableIterator).Checkpoint()
	assert.Equal(t, listPagesPerStep, cp.PageIdx, "PageIdx counts list pages while listing")

	f.mu.Lock()
	f.listStatus = map[int]int{1099: 503}
	f.mu.Unlock()
	failing := c.CrawlResume(ctx, nrc, cp)
	assert.False(t, failing.Next(ctx))
	require.Error(t, failing.Err())
	complete, _ := connectors.Completeness(failing)
	assert.False(t, complete)

	f.mu.Lock()
	f.listStatus = nil
	f.mu.Unlock()
	retry := c.CrawlResume(ctx, nrc, cp)
	got := drain(ctx, retry, 10)
	require.NoError(t, retry.Err())
	assert.Len(t, got, 15)
	complete, reason := connectors.Completeness(retry)
	assert.True(t, complete, reason)
}

// A list spread over more wall-clock time than listMaxSpan is not trusted
// as a full view.
func TestSlowListIsTruncated(t *testing.T) {
	f := newFake(t, 1500, func(int) bool { return false })
	c := newConnector(f)
	ctx := context.Background()
	first := c.Crawl(ctx, nrc)
	require.True(t, first.Next(ctx))
	cp := first.(connectors.CheckpointableIterator).Checkpoint()
	later := c.CrawlResume(ctx, nrc, cp).(*iter)
	later.now = func() time.Time { return time.Now().Add(listMaxSpan + time.Minute) }
	drain(ctx, later, 5)
	require.NoError(t, later.Err())
	complete, reason := connectors.Completeness(later)
	assert.False(t, complete)
	assert.Equal(t, TruncatedListSlow, reason)
}

// Cursors from the previous version, or naming an unusable id in Seen,
// start a new, truncated pass.
func TestOldOrBadCursorsAreTruncated(t *testing.T) {
	for _, raw := range []string{
		`{"v":1,"listed":true,"pending":["10000","10002"],"total":10}`,
		`{"v":2,"listed":false,"offset":100,"page":1,"seen":{"1\",x":0}}`,
	} {
		f := newFake(t, 10, everyOther)
		it := newConnector(f).CrawlResume(context.Background(), nrc, &connectors.CheckpointState{Cursor: json.RawMessage(raw)})
		drain(context.Background(), it, 5)
		require.NoError(t, it.Err())
		complete, reason := connectors.Completeness(it)
		assert.False(t, complete, raw)
		assert.Equal(t, TruncatedBadCursor, reason, raw)
	}
}

// Sites on worldwideSites keep every requisition, whatever its country.
func TestBoardWorldwide(t *testing.T) {
	cases := []struct {
		base string
		want bool
	}{
		{"https://eiby.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1", true},
		{"https://EIBY.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1/jobs", true},
		{"https://hcdtgccprod-iayeqy.fa.ocs.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX", true},
		{"https://eiby.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1001", false},
		{"https://eiby.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/cx_1", true},
		{"https://hcdtgccprod-iayeqy.fa.ocs.oraclecloud.com/hcmUI/CandidateExperience/en/sites/Cx", true},
		{siteURL, false},
	}
	for _, tc := range cases {
		b, err := ParseBoard(tc.base)
		require.NoError(t, err, tc.base)
		assert.Equal(t, tc.want, b.Worldwide(), tc.base)
	}
}

// A worldwide site fetches and emits every requisition: Gulf postings (out
// of the launch market) and rows with no location at all, which on a
// market-filtered site would truncate the pass as location_unknown.
func TestWorldwideSiteKeepsEveryRequisition(t *testing.T) {
	const nmc = "https://eiby.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1"
	f := newFake(t, 12, func(int) bool { return false })
	for i := range f.rows {
		switch i % 3 {
		case 0:
			f.rows[i].PrimaryLocation, f.rows[i].PrimaryLocationCountry = "Abu Dhabi, United Arab Emirates", "AE"
		case 1:
			f.rows[i].PrimaryLocation, f.rows[i].PrimaryLocationCountry = "Nairobi, Kenya", "KE"
		default:
			f.rows[i].PrimaryLocation, f.rows[i].PrimaryLocationCountry = "", ""
		}
	}
	// A row listed without its secondaryLocations: on a market site that
	// truncates the pass (locations_missing); here every row is wanted.
	f.rows[1].SecondaryLocations = nil
	ctx := context.Background()
	it := newConnector(f).Crawl(ctx, domain.Source{BaseURL: nmc, Name: "NMC Healthcare"})
	got := drain(ctx, it, 10)
	require.NoError(t, it.Err())
	require.Len(t, got, 12, "every requisition emitted")
	_, details := f.counts()
	assert.Equal(t, 12, details)
	complete, reason := connectors.Completeness(it)
	assert.True(t, complete, reason)

	countries := map[string]int{}
	for _, j := range got {
		if j.AnchorLocation != nil {
			countries[j.AnchorLocation.Country]++
		}
	}
	assert.Equal(t, map[string]int{"AE": 4, "KE": 4}, countries)
}

// The same rows on a market-filtered site keep only the Kenyan ones.
func TestMarketSiteDropsGulfRequisitions(t *testing.T) {
	f := newFake(t, 6, everyOther)
	for i := range f.rows {
		if i%2 == 1 {
			f.rows[i].PrimaryLocation, f.rows[i].PrimaryLocationCountry = "Dubai, United Arab Emirates", "AE"
		}
	}
	ctx := context.Background()
	it := newConnector(f).Crawl(ctx, nrc)
	got := drain(ctx, it, 10)
	require.NoError(t, it.Err())
	require.Len(t, got, 3)
	for _, j := range got {
		assert.Equal(t, "KE", j.AnchorLocation.Country)
	}
}

// With a worldwide share a market site queues its other requisitions too,
// each anchored to its own country.
func TestMarketSiteOpensByShare(t *testing.T) {
	f := newFake(t, 6, everyOther)
	for i := range f.rows {
		if i%2 == 1 {
			f.rows[i].PrimaryLocation, f.rows[i].PrimaryLocationCountry = "Dubai, United Arab Emirates", "AE"
		}
	}
	ctx := opening.WithShare(context.Background(), 100)
	it := newConnector(f).Crawl(ctx, nrc)
	got := drain(ctx, it, 10)
	require.NoError(t, it.Err())
	countries := map[string]int{}
	for _, j := range got {
		countries[j.AnchorLocation.Country]++
	}
	assert.Equal(t, map[string]int{"AE": 3, "KE": 3}, countries)
}
