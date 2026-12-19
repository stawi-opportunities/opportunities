package sourcediscovery

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// fakeIndex lists fixed URLs per pattern.
type fakeIndex struct {
	urls map[string][]string
	err  error
}

func (f fakeIndex) URLs(_ context.Context, pattern string) ([]string, error) {
	return f.urls[pattern], f.err
}

func (f fakeIndex) IndexID(context.Context) (string, error) { return "CC-MAIN-2026-47", nil }

// boardServer serves Breezy boards by tenant: /{tenant}.breezy.hr/json.
type boardServer struct {
	mu     sync.Mutex
	robots string
	boards map[string]string // tenant → JSON body ("" = 404)
	asked  []string
}

func (b *boardServer) start(t *testing.T) func(string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			_, _ = w.Write([]byte(b.robots))
			return
		}
		b.mu.Lock()
		b.asked = append(b.asked, r.URL.Path)
		b.mu.Unlock()
		host, _, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		tenant := strings.TrimSuffix(host, ".breezy.hr")
		body, ok := b.boards[tenant]
		if !ok || body == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return func(raw string) string {
		u, _ := url.Parse(raw)
		return srv.URL + "/" + u.Host + u.Path
	}
}

const (
	kenyaBoard   = `[{"name":"Cook","url":"https://x/1","location":{"country":{"id":"KE"},"city":"Nairobi"}},{"name":"Guard","url":"https://x/2","location":{"country":{"id":"KE"},"city":"Thika"}}]`
	nigeriaBoard = `[{"name":"Driver","url":"https://x/3","location":{"country":{"id":"NG"},"city":"Lagos"}},{"name":"Nanny","url":"https://x/4","location":{"country":{"id":"NG"},"city":"Abuja"}},{"name":"Nurse","url":"https://x/5","location":{"country":{"id":"NG"},"city":"Kano"}}]`
	usBoard      = `[{"name":"Analyst","url":"https://x/6","location":{"country":{"id":"US"},"city":"Austin"}}]`
	mixedBoard   = `[{"name":"Clerk","url":"https://x/7","location":{"country":{"id":"KE"}}},{"name":"Dev","url":"https://x/8","location":{"country":{"id":"US"}}},{"name":"PM","url":"https://x/9","location":{"country":{"id":"DE"}}}]`
)

func TestDiscoverATSProposesBoardsOfAnyCountry(t *testing.T) {
	bs := &boardServer{
		robots: "User-agent: *\nDisallow: /\n", // does not gate discovery
		boards: map[string]string{
			"kenya": kenyaBoard, "nigeria": nigeriaBoard, "usonly": usBoard, "mixed": mixedBoard,
			"blocked": kenyaBoard, "known": kenyaBoard, "gone": "",
		},
	}
	rewrite := bs.start(t)
	var tenantURLs []string
	for _, tn := range []string{"kenya", "nigeria", "usonly", "mixed", "blocked", "known", "gone", "app"} {
		tenantURLs = append(tenantURLs, "https://"+tn+".breezy.hr/p/1", "https://"+tn+".breezy.hr/")
	}
	cfg := ATSConfig{
		Index:        fakeIndex{urls: map[string][]string{"*.breezy.hr": tenantURLs}},
		Fetcher:      testFetcher(),
		Limiter:      httpx.NewHostLimiter(time.Millisecond),
		HostInterval: time.Millisecond,
		Concurrency:  3,
		Known:        func(_, tenant, _ string) bool { return tenant == "known" },
		Rewrite:      rewrite,
		OptOuts: crawlpolicy.StaticOptOuts(crawlpolicy.NewOptOutList([]crawlpolicy.OptOutRule{
			{Kind: crawlpolicy.OptOutDomain, Value: "blocked.breezy.hr"},
		})),
	}

	cands, rep, err := DiscoverATS(context.Background(), cfg, platform(t, "breezy"))
	require.NoError(t, err)

	var got []string
	for _, c := range cands {
		got = append(got, c.Tenant)
		require.Equal(t, "ats:breezy", c.DiscoveredBy())
		require.Equal(t, "commoncrawl:CC-MAIN-2026-47", c.FoundVia)
	}

	require.ElementsMatch(t, []string{"nigeria", "mixed", "kenya", "usonly"}, got)
	require.Equal(t, PlatformReport{
		Platform: "breezy", IndexURLs: len(tenantURLs), Tenants: 7, Known: 1,
		Sampled: 4, NoBoard: 1, Blocked: 1, Qualified: 4,
	}, rep)
	for _, p := range bs.asked {
		require.NotContains(t, p, "blocked.breezy.hr", "a board on the opt-out list is never read")
		require.NotContains(t, p, "known.breezy.hr", "a known board is not sampled again")
	}
}

// A platform whose recipe opens gradually qualifies on any job that names its
// country; an engine that crawls every listing needs most of them to.
func TestDiscoverATSShareRuleOnlyForUnfilteredEngines(t *testing.T) {
	p := platform(t, "breezy")
	const placeless = `[{"name":"Clerk","url":"https://x/7","location":{"country":{"id":"DE"}}},{"name":"Dev","url":"https://x/8"},{"name":"PM","url":"https://x/9"}]`
	bs := &boardServer{robots: "User-agent: *\nDisallow:\n", boards: map[string]string{"mixed": placeless}}
	cfg := ATSConfig{
		Index:   fakeIndex{urls: map[string][]string{"*.breezy.hr": {"https://mixed.breezy.hr/"}}},
		Fetcher: testFetcher(),
		Rewrite: bs.start(t),
	}
	cands, _, err := DiscoverATS(context.Background(), cfg, p)
	require.NoError(t, err)
	require.Empty(t, cands)
	p.Filtered = true
	cands, _, err = DiscoverATS(context.Background(), cfg, p)
	require.NoError(t, err)
	require.Len(t, cands, 1)
	require.Equal(t, 1, cands[0].Sample.Located)
}

func TestDiscoverATSKeepsGoingOnAPartialIndex(t *testing.T) {
	bs := &boardServer{robots: "User-agent: *\nDisallow:\n", boards: map[string]string{"kenya": kenyaBoard}}
	cfg := ATSConfig{
		Index:   fakeIndex{urls: map[string][]string{"*.breezy.hr": {"https://kenya.breezy.hr/"}}, err: ErrCCUnavailable},
		Fetcher: testFetcher(),
		Rewrite: bs.start(t),
	}
	cands, rep, err := DiscoverATS(context.Background(), cfg, platform(t, "breezy"))
	require.NoError(t, err)
	require.Len(t, cands, 1)
	require.NotEmpty(t, rep.IndexError)
}

func TestDiscoverATSCapsBoardsPerRun(t *testing.T) {
	boards := map[string]string{}
	var urls []string
	for _, tn := range []string{"a1", "a2", "a3", "a4", "a5"} {
		boards[tn] = kenyaBoard
		urls = append(urls, "https://"+tn+".breezy.hr/")
	}
	bs := &boardServer{robots: "User-agent: *\nDisallow:\n", boards: boards}
	cfg := ATSConfig{
		Index:      fakeIndex{urls: map[string][]string{"*.breezy.hr": urls}},
		Fetcher:    testFetcher(),
		MaxTenants: 2,
		Rewrite:    bs.start(t),
	}
	cands, rep, err := DiscoverATS(context.Background(), cfg, platform(t, "breezy"))
	require.NoError(t, err)
	require.Len(t, cands, 2)
	require.Equal(t, 2, rep.Sampled)
}

func TestDiscoverATSStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cfg := ATSConfig{Index: fakeIndex{urls: map[string][]string{"*.breezy.hr": {"https://kenya.breezy.hr/"}}}, Fetcher: testFetcher()}
	_, _, err := DiscoverATS(ctx, cfg, platform(t, "breezy"))
	require.ErrorIs(t, err, context.Canceled)
}

func TestSummarizeCountsCountries(t *testing.T) {
	s := Summarize([]Job{
		{Title: "Cook", Country: "Kenya"},
		{Title: "Guard", Location: "Kampala"},
		{Title: "Nurse", Country: "KE"},
		{Title: "Remote role", Location: "Remote"},
		{Title: "Analyst", Country: "United States"},
		{Title: "Teacher", Location: "Lagos, Nigeria"},
	})
	require.Equal(t, 6, s.Jobs)
	require.Equal(t, 5, s.Located, "a remote role that names no country does not count")
	require.Equal(t, map[string]int{"KE": 2, "UG": 1, "NG": 1, "US": 1}, s.Countries)
	require.Equal(t, []string{"KE", "NG", "UG", "US"}, s.SortedCountries())
	require.Equal(t, "", s.OnlyCountry(), "several countries: the source gets none")
	require.Equal(t, "Cook", s.Titles[0])

	one := Summarize([]Job{{Country: "Germany"}, {Country: "Germany"}, {Location: "Remote"}})
	require.Equal(t, "DE", one.OnlyCountry())
	require.Zero(t, Summarize(nil).Share())
}

func TestCandidateSourceIsPausedPendingReview(t *testing.T) {
	prop, err := platform(t, "workable").Propose("acme")
	require.NoError(t, err)
	c := Candidate{
		Method: MethodATS, Platform: "workable", Tenant: "acme", FoundVia: "commoncrawl:X", Proposal: prop,
		Sample: Summarize([]Job{{Country: "KE", URL: "https://apply.workable.com/j/1"}, {Country: "KE"}}),
	}
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	src := c.Source(now)
	require.Equal(t, domain.SourcePaused, src.Status)
	require.Equal(t, domain.DiscoveryReviewPending, src.DiscoveryReview)
	require.Equal(t, "ats:workable", src.DiscoveredBy)
	require.Equal(t, domain.PriorityNormal, src.Priority, "no country is put first")
	require.Equal(t, "KE", src.Country)
	require.Equal(t, "https://apply.workable.com/acme", src.BaseURL)
	require.Equal(t, 2, src.DiscoveryEvidence.LocatedJobs)
	require.Equal(t, now, src.DiscoveryEvidence.DiscoveredAt)
	require.False(t, src.AutoApprove)
}

func TestKnownBoards(t *testing.T) {
	agg := &recipe.Recipe{List: recipe.ListRule{Endpoint: "https://boards-api.greenhouse.io/v1/boards/{tenant}/jobs", Tenants: []string{"Jumia"}}}
	known := KnownBoards([]*domain.Source{
		{BaseURL: "https://www.careers-page.com/acme/"},
		{BaseURL: "https://beta.breezy.hr"},
	}, map[string]*recipe.Recipe{"greenhouse-africa": agg, "other": {}})

	require.True(t, known("greenhouse", "jumia", "https://boards-api.greenhouse.io/v1/boards/jumia"))
	require.True(t, known("manatal", "acme", "https://careers-page.com/acme"))
	require.True(t, known("breezy", "beta", "https://beta.breezy.hr/"))
	require.False(t, known("breezy", "gamma", "https://gamma.breezy.hr"))
	require.False(t, known("lever", "jumia", "https://api.lever.co/v0/postings/jumia"), "a tenant is known per platform")
}

// A board is known by identity whatever URL the existing source uses.
func TestKnownBoardsMatchesBoardIdentity(t *testing.T) {
	gh, err := platform(t, "greenhouse").Propose("acme")
	require.NoError(t, err)
	wk, err := platform(t, "workable").Propose("beta")
	require.NoError(t, err)
	known := KnownBoards([]*domain.Source{
		{BaseURL: "https://boards.greenhouse.io/Acme/"},                // a board URL an operator added
		{BaseURL: wk.BaseURL},                                          // a stored proposal
		{BaseURL: "https://acme.wd3.myworkdayjobs.com/en-US/External"}, // workday, locale segment
		{BaseURL: "https://example.com/careers"},
	}, nil)

	require.True(t, known("greenhouse", "acme", gh.BaseURL), "boards.greenhouse.io/acme is the board the proposal names")
	require.True(t, known("greenhouse", "acme", "https://job-boards.greenhouse.io/acme"))
	require.True(t, known("workable", "beta", "https://apply.workable.com/beta/"))
	require.True(t, known("workday", "https://acme.wd3.myworkdayjobs.com/external", ""))
	require.False(t, known("greenhouse", "careers", ""), "an unrelated site names no board")
	require.False(t, known("lever", "acme", "https://jobs.lever.co/acme"))
}

// fakeStore records inserts and recipe activations.
type fakeStore struct {
	rows     map[string]*domain.Source
	recipes  map[string]string
	failNext error
}

func (f *fakeStore) InsertIfAbsent(_ context.Context, s *domain.Source) (bool, error) {
	if f.rows == nil {
		f.rows = map[string]*domain.Source{}
	}
	key := string(s.Type) + s.BaseURL
	if _, ok := f.rows[key]; ok {
		return false, nil
	}
	s.ID = "id-" + key
	f.rows[key] = s
	return true, nil
}

func (f *fakeStore) HardDelete(_ context.Context, id string) error {
	for k, s := range f.rows {
		if s.ID == id {
			delete(f.rows, k)
		}
	}
	return nil
}

func (f *fakeStore) Activate(_ context.Context, id string, _ *recipe.Recipe, _ float64, model string, _ any) error {
	if f.failNext != nil {
		return f.failNext
	}
	if f.recipes == nil {
		f.recipes = map[string]string{}
	}
	f.recipes[id] = model
	return nil
}

func TestRepoSinkInsertsOnceWithTheBoardRecipe(t *testing.T) {
	prop, err := platform(t, "recruitee").Propose("acme")
	require.NoError(t, err)
	c := Candidate{Method: MethodATS, Platform: "recruitee", Tenant: "acme", Proposal: prop, Sample: Summarize([]Job{{Country: "KE"}})}
	st := &fakeStore{}
	sink := RepoSink{Sources: st, Recipes: st}

	ok, err := sink.Propose(context.Background(), c)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = sink.Propose(context.Background(), c)
	require.NoError(t, err)
	require.False(t, ok, "an existing source is left alone")
	require.Len(t, st.rows, 1)
	require.Equal(t, map[string]string{"id-apihttps://acme.recruitee.com": "discovery:recruitee"}, st.recipes)

	// No recipe for engines that need none.
	sm, err := platform(t, "breezy").Propose("acme")
	require.NoError(t, err)
	ok, err = sink.Propose(context.Background(), Candidate{Method: MethodATS, Platform: "breezy", Proposal: sm})
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, st.recipes, 1)

	st.failNext = errors.New("db down")
	ok, err = sink.Propose(context.Background(), Candidate{Method: MethodATS, Platform: "recruitee", Proposal: Proposal{
		Type: domain.SourceAPI, BaseURL: "https://other.recruitee.com", Recipe: prop.Recipe}})
	require.Error(t, err)
	require.False(t, ok, "a proposal whose recipe failed is taken back out")
	require.Len(t, st.rows, 2, "so the next run proposes it again whole")

	st.failNext = nil
	ok, err = sink.Propose(context.Background(), Candidate{Method: MethodATS, Platform: "recruitee", Proposal: Proposal{
		Type: domain.SourceAPI, BaseURL: "https://other.recruitee.com", Recipe: prop.Recipe}})
	require.NoError(t, err)
	require.True(t, ok)
	require.Len(t, st.recipes, 2)
}

func TestPlatformsAreUniqueAndComplete(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range Platforms() {
		require.False(t, seen[p.Name], p.Name)
		seen[p.Name] = true
		require.NotEmpty(t, p.CCPatterns, p.Name)
		require.NotNil(t, p.Tenant, p.Name)
		require.NotNil(t, p.Sample, p.Name)
		require.NotNil(t, p.Propose, p.Name)
	}
	_, err := os.Stat("recipes")
	require.NoError(t, err)
}
