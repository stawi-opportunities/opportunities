package workday

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opening"
)

func TestParseBoard(t *testing.T) {
	cases := []struct {
		in      string
		want    Board
		wantErr bool
	}{
		{in: "https://absa.wd3.myworkdayjobs.com/ABSAcareersite",
			want: Board{Origin: "https://absa.wd3.myworkdayjobs.com", Tenant: "absa", Site: "ABSAcareersite", pagePrefix: "/ABSAcareersite"}},
		{in: "https://microsoft.wd5.myworkdayjobs.com/en-US/microsoft_careers/",
			want: Board{Origin: "https://microsoft.wd5.myworkdayjobs.com", Tenant: "microsoft", Site: "microsoft_careers", pagePrefix: "/microsoft_careers"}},
		{in: "https://wd1.myworkdaysite.com/recruiting/abinbev/SAB",
			want: Board{Origin: "https://wd1.myworkdaysite.com", Tenant: "abinbev", Site: "SAB", pagePrefix: "/recruiting/abinbev/SAB"}},
		{in: "https://wd1.myworkdaysite.com/abinbev/SAB", wantErr: true},
		{in: "https://absa.wd3.myworkdayjobs.com", wantErr: true},
		{in: "https://absa.wd3.myworkdayjobs.com/a/b", wantErr: true},
		{in: "https://example.com/careers", wantErr: true},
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
			assert.Equal(t, tc.want.Origin+"/wday/cxs/"+tc.want.Tenant+"/"+tc.want.Site+"/jobs", got.ListURL())
		})
	}
}

// fakeWorkday serves the recorded Absa responses: a board of `total`
// postings, every detail answered with the recorded posting.
type fakeWorkday struct {
	t      *testing.T
	total  int
	detail []byte
	posts  []string // request bodies of list calls
	gets   []string // detail paths
	mu     sync.Mutex
	broken string // detail path answered 500
	// hideTotal reports total 0 on every page.
	hideTotal bool
	// ignoreOffset answers every list request with the first page.
	ignoreOffset bool
	// robots is served as /robots.txt (404 when empty).
	robots string
	// rateLimitDetail answers every posting detail with 429.
	rateLimitDetail bool
	// locations names posting i's list location (default Johannesburg).
	locations func(i int) string
	// board is the tenant/site served ("absa/ABSAcareersite" when empty).
	board string
}

func (f *fakeWorkday) api() string {
	if f.board == "" {
		return "/wday/cxs/absa/ABSAcareersite"
	}
	return "/wday/cxs/" + f.board
}

func (f *fakeWorkday) Do(req *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ok := func(b []byte) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(b))}, nil
	}
	switch {
	case req.URL.Path == "/robots.txt" && f.robots != "":
		return ok([]byte(f.robots))
	case req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, f.api()+"/jobs"):
		b, _ := io.ReadAll(req.Body)
		f.posts = append(f.posts, string(b))
		var q struct{ Limit, Offset int }
		require.NoError(f.t, json.Unmarshal(b, &q))
		if f.ignoreOffset {
			q.Offset = 0
		}
		var page listResponse
		// Like Workday, only the first page carries the total.
		if q.Offset == 0 && !f.hideTotal {
			page.Total = f.total
		}
		for i := q.Offset; i < min(q.Offset+q.Limit, f.total); i++ {
			loc := "Johannesburg"
			if f.locations != nil {
				loc = f.locations(i)
			}
			page.JobPostings = append(page.JobPostings, struct {
				Title         string   `json:"title"`
				ExternalPath  string   `json:"externalPath"`
				LocationsText string   `json:"locationsText"`
				BulletFields  []string `json:"bulletFields"`
			}{Title: fmt.Sprintf("Role %d", i), ExternalPath: fmt.Sprintf("/job/Johannesburg/Role_R-%d", i), LocationsText: loc})
		}
		out, _ := json.Marshal(page)
		return ok(out)
	case req.Method == http.MethodGet && strings.Contains(req.URL.Path, f.api()+"/job/"):
		path := strings.TrimPrefix(req.URL.Path, f.api())
		f.gets = append(f.gets, path)
		if f.rateLimitDetail {
			return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		if path == f.broken {
			return &http.Response{StatusCode: 500, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
		}
		return ok(f.detail)
	}
	return &http.Response{StatusCode: 404, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(""))}, nil
}

func newFake(t *testing.T, total int) *fakeWorkday {
	t.Helper()
	detail, err := os.ReadFile("testdata/absa-job.json")
	require.NoError(t, err)
	return &fakeWorkday{t: t, total: total, detail: detail}
}

var absa = domain.Source{BaseURL: "https://absa.wd3.myworkdayjobs.com/ABSAcareersite", Name: "Absa"}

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

// The recorded posting maps onto a complete listing: title, HTML
// description, employer without Workday's company code, the career-site
// apply URL, ISO country, closing date.
func TestCrawlMapsTheRecordedPosting(t *testing.T) {
	f := newFake(t, 1)
	c := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0"))
	it := c.Crawl(context.Background(), absa)
	got := drain(context.Background(), it, 3)
	require.NoError(t, it.Err())
	require.Len(t, got, 1)
	j := got[0]
	assert.Equal(t, "Group Executive Head: Advocacy and Regulatory Affairs", j.Title)
	assert.Equal(t, "Absa Bank", j.IssuingEntity)
	assert.True(t, strings.HasPrefix(j.ApplyURL, "https://absa.wd3.myworkdayjobs.com/ABSAcareersite/job/"), j.ApplyURL)
	assert.Contains(t, j.Description, "<")
	assert.Greater(t, len(j.Description), 500)
	require.NotNil(t, j.AnchorLocation)
	assert.Equal(t, "ZA", j.AnchorLocation.Country)
	assert.Equal(t, "Johannesburg", j.AnchorLocation.City)
	require.NotNil(t, j.Deadline)
	assert.Equal(t, "2026-12-04", j.Deadline.Format("2006-01-02"))
	assert.Equal(t, "R-15993048", j.ExternalID)
	assert.Equal(t, "Full time", j.Attributes["employment_type"])
	assert.True(t, connectors.Exhausted(it))
}

// The list is paged with POST offset/limit until the first page's total is
// reached, and a slice's checkpoint resumes at the next offset.
func TestCrawlPagesAndResumes(t *testing.T) {
	f := newFake(t, 45)
	c := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0"))
	ctx := context.Background()

	first := c.Crawl(ctx, absa)
	got := drain(ctx, first, 1)
	assert.Len(t, got, pageSize)
	assert.False(t, connectors.Exhausted(first))
	cp := first.(connectors.CheckpointableIterator).Checkpoint()
	require.NotNil(t, cp)
	assert.JSONEq(t, `{"offset":20,"total":45}`, string(cp.Cursor))

	second := c.CrawlResume(ctx, absa, cp)
	rest := drain(ctx, second, 5)
	require.NoError(t, second.Err())
	assert.Len(t, rest, 25)
	assert.True(t, connectors.Exhausted(second))
	assert.False(t, second.Next(ctx), "no request past the total")

	f.mu.Lock()
	defer f.mu.Unlock()
	require.Len(t, f.posts, 3)
	assert.JSONEq(t, `{"appliedFacets":{},"limit":20,"offset":40,"searchText":""}`, f.posts[2])
	assert.Len(t, f.gets, 45, "every posting's detail fetched exactly once")
}

// A posting without a location of its own takes the requisition's country.
func TestCrawlFallsBackToTheRequisitionCountry(t *testing.T) {
	f := newFake(t, 1)
	var d map[string]any
	require.NoError(t, json.Unmarshal(f.detail, &d))
	info := d["jobPostingInfo"].(map[string]any)
	delete(info, "country")
	info["location"] = ""
	info["jobRequisitionLocation"] = map[string]any{"country": map[string]any{"descriptor": "Botswana"}}
	f.detail, _ = json.Marshal(d)
	c := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0"))
	got := drain(context.Background(), c.Crawl(context.Background(), absa), 1)
	require.Len(t, got, 1)
	require.NotNil(t, got[0].AnchorLocation)
	assert.Equal(t, "BW", got[0].AnchorLocation.Country)
	assert.Equal(t, "Johannesburg, Botswana", got[0].LocationText, "the list location is kept as the city")
}

// A posting whose detail fails is skipped; the rest of the page is kept.
func TestCrawlSkipsABrokenPosting(t *testing.T) {
	f := newFake(t, 3)
	f.broken = "/job/Johannesburg/Role_R-1"
	c := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0"))
	it := c.Crawl(context.Background(), absa)
	got := drain(context.Background(), it, 2)
	require.NoError(t, it.Err())
	assert.Len(t, got, 2)
}

// A first page reporting total 0 means "not reported": paging continues
// until an empty page instead of stopping after the first.
func TestCrawlZeroTotalPagesUntilEmpty(t *testing.T) {
	f := newFake(t, 25)
	f.hideTotal = true
	c := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0"))
	it := c.Crawl(context.Background(), absa)
	got := drain(context.Background(), it, 5)
	require.NoError(t, it.Err())
	assert.Len(t, got, 25)
}

// The old connector's {"page":N} checkpoint starts the board over.
func TestCrawlResumeIgnoresLegacyCursor(t *testing.T) {
	f := newFake(t, 2)
	c := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0"))
	it := c.CrawlResume(context.Background(), absa, &connectors.CheckpointState{Cursor: json.RawMessage(`{"page":3}`)})
	assert.Len(t, drain(context.Background(), it, 2), 2)
}

func TestCrawlRejectsANonWorkdayBaseURL(t *testing.T) {
	c := New(httpx.NewClientFromDoer(newFake(t, 1), "opportunities-bot/2.0"))
	it := c.Crawl(context.Background(), domain.Source{BaseURL: "https://example.com/careers"})
	assert.False(t, it.Next(context.Background()))
	require.Error(t, it.Err())
}

// A site that ignores the offset (the same page again) ends the crawl
// instead of being re-read up to the offset cap.
func TestCrawlStopsOnARepeatedPage(t *testing.T) {
	f := newFake(t, 100)
	f.hideTotal = true
	f.ignoreOffset = true
	c := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0"))
	got := drain(context.Background(), c.Crawl(context.Background(), absa), 50)
	assert.Len(t, got, pageSize)
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Len(t, f.posts, 2, "the repeat is detected on the second page")
}

// Paging stops at the offset cap whatever the reported total.
func TestCrawlStopsAtTheOffsetCap(t *testing.T) {
	f := newFake(t, 1)
	c := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0"))
	cur, _ := json.Marshal(cursor{Offset: maxOffset, Total: maxOffset * 2})
	it := c.CrawlResume(context.Background(), absa, &connectors.CheckpointState{Cursor: cur})
	assert.False(t, it.Next(context.Background()))
	assert.True(t, connectors.Exhausted(it))
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Empty(t, f.posts)
}

// A later page closed to the crawler ends the pass there (truncated), and
// the board is not closed: no error.
func TestLaterClosedPageTruncatesThePass(t *testing.T) {
	f := newFake(t, 45)
	c := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0"))
	it := c.Crawl(context.Background(), absa).(*iter)
	require.True(t, it.Next(context.Background()))
	// Simulate the gate refusing the next list page.
	it.client = httpx.NewClientFromDoer(denyAll{}, "opportunities-bot/2.0")
	assert.False(t, it.Next(context.Background()))
	require.NoError(t, it.Err())
	complete, reason := it.Completeness()
	assert.False(t, complete)
	assert.Equal(t, "page_closed", reason)
}

type denyAll struct{}

func (denyAll) Do(req *http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("%s: %w", req.URL, crawlpolicy.ErrOptedOut)
}

// The opt-out list refusing every posting detail closes the board to the
// crawler: the pass ends in the opted_out wait, as the sitemap connector's
// does, not as an empty healthy pass. One refused posting among others is
// only skipped. robots.txt disallowing the postings changes nothing.
func TestEveryDetailOptedOutIsAWait(t *testing.T) {
	const jobs = "https://absa.wd3.myworkdayjobs.com/wday/cxs/absa/ABSAcareersite/job"
	for _, tc := range []struct {
		name    string
		total   int
		optOut  string
		wantErr bool
		kept    int
	}{
		{"every posting, one page", 3, jobs, true, 0},
		{"every posting, two pages", 25, jobs, true, 0},
		{"one posting", 3, jobs + "/Johannesburg/Role_R-1", false, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, tc.total)
			f.robots = "User-agent: *\nDisallow: /"
			optOuts := crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList([]crawlpolicy.OptOutRule{
				{Kind: crawlpolicy.OptOutURLPrefix, Value: tc.optOut},
			}))
			c := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0").HonourCrawlDelay().WithOptOuts(optOuts))
			it := c.Crawl(context.Background(), absa)
			got := drain(context.Background(), it, 10)
			assert.Len(t, got, tc.kept)
			f.mu.Lock()
			gets := len(f.gets)
			f.mu.Unlock()
			assert.Equal(t, tc.kept, gets, "no opted-out detail is fetched")
			if tc.wantErr {
				require.ErrorIs(t, it.Err(), crawlpolicy.ErrOptedOut)
				return
			}
			require.NoError(t, it.Err())
		})
	}
}

// Workday answers a burst with 429. A posting detail still 429 after the
// client's retries ends the slice as rate-limited (crawlpolicy.ErrRateLimited,
// a back-off, not a failure), without advancing past the page or emitting a
// partial page, so its postings are read when the run resumes.
func TestDetailRateLimitEndsTheSliceWithoutAdvancing(t *testing.T) {
	f := newFake(t, 3)
	f.rateLimitDetail = true
	c := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0"))
	it := c.Crawl(context.Background(), absa).(*iter)
	require.False(t, it.Next(context.Background()))
	require.ErrorIs(t, it.Err(), crawlpolicy.ErrRateLimited)
	assert.Empty(t, it.Items())
	assert.Zero(t, it.offset, "the page is read again when the run resumes")
}

// irc is a global board added for its African postings (africaFilteredBoards).
var irc = domain.Source{BaseURL: "https://theirc.wd1.myworkdayjobs.com/External_Careers", Name: "International Rescue Committee"}

// inNewYork rewrites the recorded posting to a place outside Africa.
var inNewYork = strings.NewReplacer(`"South Africa"`, `"United States of America"`, `"ZA"`, `"US"`, `"Johannesburg"`, `"New York"`)

// A global board added for Africa (IRC, FHI 360) posts mostly elsewhere:
// only postings someone in Africa can take are kept.
func TestCrawlKeepsAfricaEligiblePostingsOfABoardAddedForAfrica(t *testing.T) {
	f := newFake(t, 3)
	f.board = "theirc/External_Careers"
	f.detail = []byte(inNewYork.Replace(string(f.detail)))
	it := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0")).Crawl(context.Background(), irc)
	got := drain(context.Background(), it, 2)
	require.NoError(t, it.Err())
	assert.Empty(t, got, "postings in New York are dropped")

	f = newFake(t, 3)
	f.board = "theirc/External_Careers"
	it = New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0")).Crawl(context.Background(), irc)
	assert.Len(t, drain(context.Background(), it, 2), 3, "postings in Johannesburg are kept")
}

// Africa first, not only: a board crawled before the Africa filter (Absa,
// World Vision, WFP, PATH, UNHCR) keeps every posting, so its listings
// elsewhere, already live, keep being sighted and are not aged out.
func TestCrawlKeepsEveryPostingOfABoardCrawledBefore(t *testing.T) {
	cases := []struct {
		name, board, base string
	}{
		{"absa", "absa/ABSAcareersite", "https://absa.wd3.myworkdayjobs.com/ABSAcareersite"},
		{"world vision", "worldvision/WorldVisionInternational", "https://worldvision.wd1.myworkdayjobs.com/WorldVisionInternational"},
		{"wfp", "wfp/job_openings", "https://wd3.myworkdaysite.com/recruiting/wfp/job_openings"},
		{"path", "path/External", "https://path.wd1.myworkdayjobs.com/External"},
		{"unhcr", "unhcr/External", "https://unhcr.wd3.myworkdayjobs.com/External"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, 3)
			f.board = tc.board
			f.detail = []byte(inNewYork.Replace(string(f.detail)))
			it := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0")).Crawl(context.Background(), domain.Source{BaseURL: tc.base})
			got := drain(context.Background(), it, 2)
			require.NoError(t, it.Err())
			require.Len(t, got, 3, "postings in New York are kept")
			assert.Equal(t, "US", got[0].AnchorLocation.Country)
		})
	}
}

// Only the boards added for Africa are filtered, matched by tenant and site
// whatever the case or base-URL form.
func TestGradualBoards(t *testing.T) {
	cases := map[string]bool{
		"https://theirc.wd1.myworkdayjobs.com/External_Careers":              true,
		"https://theirc.wd1.myworkdayjobs.com/en-US/External_Careers":        true,
		"https://fhi.wd1.myworkdayjobs.com/FHI_360_External_Career_Portal":   true,
		"https://absa.wd3.myworkdayjobs.com/ABSAcareersite":                  false,
		"https://worldvision.wd1.myworkdayjobs.com/WorldVisionInternational": false,
		"https://wd3.myworkdaysite.com/recruiting/wfp/job_openings":          false,
		"https://unhcr.wd3.myworkdayjobs.com/External":                       false,
		"https://microsoft.wd5.myworkdayjobs.com/en-US/microsoft_careers":    false,
		"https://maersk.wd3.myworkdayjobs.com/Maersk_Careers":                true,
		"https://msd.wd5.myworkdayjobs.com/SearchJobs":                       true,
		"https://theirc.wd1.myworkdayjobs.com/Other_Site":                    false,
		"https://eacop.wd3.myworkdayjobs.com/EACOP":                          true,
		"https://shell.wd3.myworkdayjobs.com/ShellCareers":                   false,
	}
	for base, want := range cases {
		b, err := ParseBoard(base)
		require.NoError(t, err, base)
		assert.Equal(t, want, b.Gradual(), base)
	}
}

// On a board added for Africa, a posting whose primary place is elsewhere
// but which also lists an African location (additionalLocations) is kept.
func TestCrawlKeepsPostingsWithAnAdditionalAfricanLocation(t *testing.T) {
	f := newFake(t, 2)
	f.board = "theirc/External_Careers"
	f.detail = []byte(strings.Replace(inNewYork.Replace(string(f.detail)), `"jobPostingInfo": {`, `"jobPostingInfo": {"additionalLocations": ["Geneva, Switzerland", "Nairobi, Kenya"],`, 1))
	require.Contains(t, string(f.detail), "additionalLocations")
	it := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0")).Crawl(context.Background(), irc)
	got := drain(context.Background(), it, 2)
	require.NoError(t, it.Err())
	require.Len(t, got, 2)
	assert.Equal(t, "Geneva, Switzerland; Nairobi, Kenya", got[0].Attributes["additional_locations"])
}

// A list row that names a country outside Africa outright is not read in
// full; a bare city, several places, a remote row or an African country
// is.
func TestCrawlSkipsTheDetailOfAPostingListedOutsideAfrica(t *testing.T) {
	locs := []string{"London, United Kingdom", "Antalya, Turkey", "2 Locations", "Nairobi, Kenya",
		"Remote, United Kingdom", "Espírito Santo", "Johannesburg"}
	f := newFake(t, len(locs))
	f.board = "maersk/Maersk_Careers"
	f.locations = func(i int) string { return locs[i] }
	it := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0")).Crawl(context.Background(),
		domain.Source{BaseURL: "https://maersk.wd3.myworkdayjobs.com/Maersk_Careers"})
	got := drain(context.Background(), it, 2)
	require.NoError(t, it.Err())
	assert.Len(t, got, 5, "every posting read is the recorded Johannesburg one")
	f.mu.Lock()
	defer f.mu.Unlock()
	assert.Len(t, f.gets, 5, "the London and Antalya rows cost no detail request")
}

// Africa first, not only: a board crawled before the Africa filter reads
// and keeps a row listed outside Africa ("Berlin, Germany"); a board added
// for Africa skips it without a detail request.
func TestBerlinRowKeptOnlyOnABoardCrawledBefore(t *testing.T) {
	berlin := strings.NewReplacer(`"South Africa"`, `"Germany"`, `"ZA"`, `"DE"`, `"Johannesburg"`, `"Berlin"`)
	cases := []struct {
		name, board, base string
		kept              int
	}{
		{"existing seed (Absa)", "absa/ABSAcareersite", "https://absa.wd3.myworkdayjobs.com/ABSAcareersite", 2},
		{"existing seed (World Vision)", "worldvision/WorldVisionInternational", "https://worldvision.wd1.myworkdayjobs.com/WorldVisionInternational", 2},
		{"Africa-only seed (Maersk)", "maersk/Maersk_Careers", "https://maersk.wd3.myworkdayjobs.com/Maersk_Careers", 0},
		{"Africa-only seed (MSD)", "msd/SearchJobs", "https://msd.wd5.myworkdayjobs.com/SearchJobs", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(t, 2)
			f.board = tc.board
			f.locations = func(int) string { return "Berlin, Germany" }
			f.detail = []byte(berlin.Replace(string(f.detail)))
			it := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0")).Crawl(context.Background(), domain.Source{BaseURL: tc.base})
			got := drain(context.Background(), it, 2)
			require.NoError(t, it.Err())
			require.Len(t, got, tc.kept)
			f.mu.Lock()
			defer f.mu.Unlock()
			assert.Len(t, f.gets, tc.kept, "detail requests")
		})
	}
}

func TestListedOutsideAfrica(t *testing.T) {
	for in, want := range map[string]bool{
		"London, United Kingdom":             true,
		"Paris, France":                      true,
		"Nairobi, Kenya":                     false,
		"Cairo, Egypt":                       false,
		"2 Locations":                        false,
		"Bangalore":                          false,
		"Remote, United States":              false,
		"Home-based, Germany":                false,
		"USA - Kansas - Lenexa":              true,
		"BEL - Brussels":                     true,
		"USA, California, Sacramento, 95834": true,
		"KEN - Nairobi":                      false,
		"Kenya - Nairobi":                    false,
		"Boston, MA":                         false, // a state code is not read as Morocco
		"Dar es Salaam - TZA":                false,
		"":                                   false,
	} {
		assert.Equal(t, want, listedOutsideAfrica(in), in)
	}
}

// A worldwide sector board (aviation, shipping, logistics, oil and gas; owner,
// 2026-12-04) keeps every posting: it is never also Africa-filtered, and
// the match is by tenant and site, any case.
func TestWorldwideSectorBoards(t *testing.T) {
	cases := map[string]bool{
		"https://wilhelmsen.wd3.myworkdayjobs.com/Wilhelmsen":                  true,
		"https://wilhelmsen.wd3.myworkdayjobs.com/wilhelmsen":                  true,
		"https://wilhelmsen.wd3.myworkdayjobs.com/Norsea":                      false,
		"https://maersk.wd3.myworkdayjobs.com/Maersk_Careers":                  false,
		"https://shell.wd3.myworkdayjobs.com/ShellCareers":                     true,
		"https://shell.wd3.myworkdayjobs.com/en-US/shellcareers":               true,
		"https://deepwater.wd1.myworkdayjobs.com/GlobalExternalCareerSite":     true,
		"https://deepwater.wd1.myworkdayjobs.com/WestAfricaExternalCareerSite": false,
		"https://shell.wd3.myworkdayjobs.com/Fasttrack":                        false,
	}
	for base, want := range cases {
		b, err := ParseBoard(base)
		require.NoError(t, err, base)
		assert.Equal(t, want, b.WorldwideSector(), base)
		if want {
			assert.False(t, b.Gradual(), base)
		}
	}
	for board := range worldwideSectorBoards {
		assert.False(t, gradualBoards[board], "%s is on both lists", board)
	}
}

// With a worldwide share, a gradually opened board keeps its postings in
// other countries too, each with its own country; at 100 every row is read.
func TestGradualBoardOpensByShare(t *testing.T) {
	const n = 40
	crawl := func(ctx context.Context) ([]domain.ExternalOpportunity, *fakeWorkday) {
		f := newFake(t, n)
		f.board = "maersk/Maersk_Careers"
		f.detail = []byte(inNewYork.Replace(string(f.detail)))
		f.locations = func(int) string { return "New York, United States of America" }
		it := New(httpx.NewClientFromDoer(f, "opportunities-bot/2.0")).Crawl(ctx,
			domain.Source{BaseURL: "https://maersk.wd3.myworkdayjobs.com/Maersk_Careers"})
		got := drain(ctx, it, 5)
		require.NoError(t, it.Err())
		return got, f
	}
	none, f := crawl(context.Background())
	assert.Empty(t, none)
	assert.Empty(t, f.gets)

	some, f := crawl(opening.WithShare(context.Background(), 50))
	assert.Greater(t, len(some), 8)
	assert.Less(t, len(some), 32)
	assert.Len(t, f.gets, len(some), "a posting outside the share costs no detail request")

	all, _ := crawl(opening.WithShare(context.Background(), 100))
	require.Len(t, all, n)
	require.NotNil(t, all[0].AnchorLocation)
	assert.Equal(t, "US", all[0].AnchorLocation.Country)
}
