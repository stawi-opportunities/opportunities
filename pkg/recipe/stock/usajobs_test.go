package stock

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

const (
	usajobsKey     = "test-usajobs-key"
	usajobsContact = "jobs-api@example.org"
	// Multiple codes are semicolon-delimited; the seed writes the semicolon
	// %3B, since Go drops a query pair holding a bare one.
	usajobsBase = "https://data.usajobs.gov/api/search?JobCategoryCode=0080%3B0083%3B1802%3B1811%3B2152"
)

// usajobsDoer stands in for data.usajobs.gov: robots.txt disallows every
// agent (as the real one does; it does not gate crawling, only its
// Crawl-delay would be read), and /api/search answers the recorded pages by
// their Page parameter.
type usajobsDoer struct {
	mu   sync.Mutex
	reqs []*http.Request
}

func (d *usajobsDoer) Do(r *http.Request) (*http.Response, error) {
	d.mu.Lock()
	d.reqs = append(d.reqs, r)
	d.mu.Unlock()
	body, status := "", http.StatusNotFound
	switch {
	case r.URL.Path == "/robots.txt":
		body, status = "User-agent: *\nDisallow: /\n", http.StatusOK
	case r.URL.Host == "data.usajobs.gov" && strings.EqualFold(r.URL.Path, "/api/search"):
		if r.Header.Get("Authorization-Key") != usajobsKey || r.Header.Get("User-Agent") != usajobsContact {
			body, status = `{"Message":"Authorization has been denied for this request."}`, http.StatusUnauthorized
			break
		}
		b, err := os.ReadFile("testdata/usajobs-search-page" + r.URL.Query().Get("Page") + ".json") //nolint:gosec // repo fixture
		if err != nil {
			break
		}
		body, status = string(b), http.StatusOK
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Request: r, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func usajobsRecipe(t *testing.T) *recipe.Recipe {
	t.Helper()
	require.NoError(t, LoadDir(repoDir))
	rec := *Get("usajobs-search")
	rec.List.Pagination.DelayMs = 0
	return &rec
}

func crawlAll(t *testing.T, e *recipe.Executor, src domain.Source) ([]domain.ExternalOpportunity, error) {
	t.Helper()
	var items []domain.ExternalOpportunity
	st := recipe.PageState{}
	for range 10 {
		got, _, _, next, done, err := e.Page(context.Background(), src, st)
		if err != nil {
			return items, err
		}
		items = append(items, got...)
		if done {
			return items, nil
		}
		st = next
	}
	t.Fatal("crawl did not end")
	return nil, nil
}

// The USAJOBS Search API (developer.usajobs.gov/api-reference/get-api-search),
// on pages built from its documented schema: three records on page 1, two
// on page 2, then an empty page. Requests carry the configured key and the
// registered contact email (USAJOBS' required User-Agent), and map pay (USD, per year or hour), closing dates and overseas posts.
func TestUSAJobsRecipeOnDocumentedSchema(t *testing.T) {
	rec := usajobsRecipe(t)
	require.Equal(t, "{{secret:usajobs_api_key}}", rec.List.Headers["Authorization-Key"], "the recipe names the key, never holds it")
	d := &usajobsDoer{}
	client := httpx.NewClientFromDoer(d, "opportunities-bot/2.0 (+https://stawicv.com)").
		HonourCrawlDelay().WithUSAJobs(usajobsKey, usajobsContact)
	e := recipe.NewExecutor(rec, recipe.NewHTTPFetcher(client))
	items, err := crawlAll(t, e, domain.Source{BaseURL: usajobsBase, Kinds: []string{"job"}})
	require.NoError(t, err)
	require.Len(t, items, 5)
	assert.Equal(t, recipe.TruncatedAmbiguousEnd, e.Truncation(), "a paginated API ending on an empty page is never vouched for")

	var search []*http.Request
	robotsReads := 0
	for _, r := range d.reqs {
		if r.URL.Path == "/robots.txt" {
			robotsReads++
			assert.Equal(t, "opportunities-bot/2.0 (+https://stawicv.com)", r.Header.Get("User-Agent"), "robots.txt is read as the bot")
			continue
		}
		search = append(search, r)
	}
	assert.Equal(t, 1, robotsReads, "robots.txt is read once, for its Crawl-delay")
	require.Len(t, search, 3, "three Search pages")
	for i, r := range search {
		q := r.URL.Query()
		assert.Equal(t, []string{string(rune('1' + i))}, q["Page"])
		assert.Equal(t, "500", q.Get("ResultsPerPage"))
		assert.Equal(t, "0080;0083;1802;1811;2152", q.Get("JobCategoryCode"))
		assert.Equal(t, usajobsKey, r.Header.Get("Authorization-Key"))
		assert.Equal(t, usajobsContact, r.Header.Get("User-Agent"))
	}

	by := map[string]domain.ExternalOpportunity{}
	for _, it := range items {
		by[it.Attributes["external_id"].(string)] = it
		assert.Equal(t, "USD", it.Currency)
		assert.Contains(t, it.ApplyURL, "https://www.usajobs.gov/job/")
		assert.NotNil(t, it.Deadline)
		assert.NotNil(t, it.PostedAt)
	}

	fbi := by["829514600"]
	assert.Equal(t, "Special Agent - Patent Law", fbi.Title)
	assert.Equal(t, "Federal Bureau of Investigation", fbi.IssuingEntity)
	assert.Equal(t, "https://www.usajobs.gov/job/829514600", fbi.ApplyURL)
	assert.Equal(t, "Department of Justice", fbi.Attributes["department"])
	assert.Equal(t, "Washington, District of Columbia; New York, New York", fbi.Attributes["locations"])
	assert.Equal(t, "US", fbi.AnchorLocation.Country)
	assert.InDelta(t, 99461, fbi.AmountMin, 0.01)
	assert.InDelta(t, 176300, fbi.AmountMax, 0.01)
	assert.Equal(t, "year", fbi.Attributes["salary_period"])
	assert.Equal(t, "2026-12-19", fbi.Deadline.Format("2006-01-02"))
	assert.Equal(t, "2026-11-20", fbi.PostedAt.Format("2006-01-02"))
	assert.Contains(t, fbi.Description, "The FBI is hiring Special Agents")
	assert.Contains(t, fbi.Description, "Physical Fitness Test", "qualification summary joined in")
	assert.Equal(t, []string{"Criminal Investigation"}, fbi.Categories)
	assert.Equal(t, "Top Secret", fbi.Attributes["security_clearance"])

	ds := by["830114200"]
	assert.Equal(t, "Bureau of Diplomatic Security", ds.IssuingEntity)
	assert.Equal(t, "Nairobi, Kenya", ds.LocationText)
	assert.Equal(t, "KE", ds.AnchorLocation.Country, "an overseas post anchors in its own country")
	assert.Equal(t, "2027-01-05", ds.Deadline.Format("2006-01-02"))
	assert.Equal(t, "Term", ds.Attributes["employment_type"])

	tsa := by["829900300"]
	assert.InDelta(t, 20.32, tsa.AmountMin, 0.001)
	assert.InDelta(t, 29.16, tsa.AmountMax, 0.001)
	assert.Equal(t, "hour", tsa.Attributes["salary_period"])
	assert.Equal(t, "Multiple Schedules", tsa.Attributes["schedule"])

	army := by["830020100"]
	assert.Equal(t, "DE", army.AnchorLocation.Country)
	assert.Equal(t, "Family of overseas employees", army.Attributes["who_may_apply"])
	assert.Equal(t, "U.S. Army Installation Management Command", army.IssuingEntity)
}

// Without the key the crawler sends nothing (not even robots.txt) and the
// source waits in authorization_pending; a key the API refuses (401) waits
// the same way. Requests to any other host keep the bot identity.
func TestUSAJobsRecipeWithoutAKeyWaits(t *testing.T) {
	rec := usajobsRecipe(t)

	d := &usajobsDoer{}
	client := httpx.NewClientFromDoer(d, "opportunities-bot/2.0 (+https://stawicv.com)").HonourCrawlDelay()
	_, err := crawlAll(t, recipe.NewExecutor(rec, recipe.NewHTTPFetcher(client)), domain.Source{BaseURL: usajobsBase, Kinds: []string{"job"}})
	require.ErrorIs(t, err, recipe.ErrAuthorizationPending)
	require.ErrorIs(t, err, httpx.ErrCredentialMissing)
	assert.Empty(t, d.reqs, "no request without the key")

	// Only the email: still unconfigured.
	client = httpx.NewClientFromDoer(d, "opportunities-bot/2.0 (+https://stawicv.com)").HonourCrawlDelay().WithUSAJobs("", usajobsContact)
	_, err = crawlAll(t, recipe.NewExecutor(rec, recipe.NewHTTPFetcher(client)), domain.Source{BaseURL: usajobsBase, Kinds: []string{"job"}})
	require.ErrorIs(t, err, recipe.ErrAuthorizationPending)
	assert.Empty(t, d.reqs)

	// A key USAJOBS does not accept: a 401, authorization_pending.
	client = httpx.NewClientFromDoer(d, "opportunities-bot/2.0 (+https://stawicv.com)").HonourCrawlDelay().WithUSAJobs("revoked", usajobsContact)
	_, err = crawlAll(t, recipe.NewExecutor(rec, recipe.NewHTTPFetcher(client)), domain.Source{BaseURL: usajobsBase, Kinds: []string{"job"}})
	require.ErrorIs(t, err, recipe.ErrAuthorizationPending)
	require.Len(t, d.reqs, 2, "robots.txt (its Crawl-delay) and the one refused Search request")
	assert.Equal(t, "/robots.txt", d.reqs[0].URL.Path)
}
