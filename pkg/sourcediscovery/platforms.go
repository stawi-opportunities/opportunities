package sourcediscovery

import (
	"context"
	"embed"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/workday"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
)

// Platform is a multi-tenant ATS whose boards discovery can find in the
// Common Crawl index and sample through the board's public job feed.
//
// Every platform here was checked on 2026-12-02: its robots.txt lets our
// user agent read the public job pages and the feed below (each tenant's
// robots.txt is still read before sampling), and the feed is the public,
// unauthenticated careers-site feed the platform serves its widgets and job
// pages from. SmartRecruiters is left out on purpose: api.smartrecruiters.com
// robots.txt disallows every agent but LinkedInBot.
type Platform struct {
	// Name is the platform key ("workable"); sources it proposes are
	// discovered_by "ats:<Name>".
	Name string
	// CCPatterns are Common Crawl CDX url patterns of the boards.
	CCPatterns []string
	// Tenant reads the board token from a URL; "" when the URL is not a
	// board (the platform's own pages, an API host).
	Tenant func(u *url.URL) string
	// SampleURL is the feed read to sample a tenant's jobs.
	SampleURL func(tenant string) string
	// Sample reads a tenant's jobs from its feed (through rewrite).
	Sample func(ctx context.Context, f Fetcher, rewrite func(string) string, tenant string) ([]Job, error)
	// Propose is the source a qualifying tenant becomes.
	Propose func(tenant string) (Proposal, error)
	// Filtered reports that the proposed source keeps only African
	// listings (its recipe's location filter): a tenant then qualifies on
	// any African job. An unfiltered engine (sitemap, workday, an HTML
	// recipe still to be generated) crawls every listing, so the tenant
	// must hire mainly in Africa.
	Filtered bool
}

// Proposal is the source a candidate becomes.
type Proposal struct {
	Type        domain.SourceType
	BaseURL     string
	Name        string
	ListingPath string
	// Recipe is installed on the source; nil when the engine needs none or
	// an operator generates one after approval.
	Recipe *recipe.Recipe
}

// ErrNoBoard marks a tenant token that names no live board (the platform
// redirects or 404s it).
var ErrNoBoard = errors.New("no board")

//go:embed recipes/*.json
var recipeFS embed.FS

// boardRecipe builds the per-board recipe of a platform from its template:
// {tenant}, {name} and {platform} are filled in.
func boardRecipe(platform, tenant, name string) (*recipe.Recipe, error) {
	raw, err := recipeFS.ReadFile("recipes/" + platform + ".json")
	if err != nil {
		return nil, fmt.Errorf("recipe template %s: %w", platform, err)
	}
	esc := func(s string) string {
		b, _ := json.Marshal(s)
		return string(b[1 : len(b)-1])
	}
	text := strings.NewReplacer("{tenant}", esc(tenant), "{name}", esc(name), "{platform}", esc(platform)).Replace(string(raw))
	var rec recipe.Recipe
	if err := json.Unmarshal([]byte(text), &rec); err != nil {
		return nil, fmt.Errorf("recipe template %s: %w", platform, err)
	}
	rec.Normalize()
	if err := rec.Validate(); err != nil {
		return nil, fmt.Errorf("recipe template %s: %w", platform, err)
	}
	return &rec, nil
}

// tokenRe is a plausible board token.
var tokenRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{1,62}$`)

// firstSegment is the board token in /{token}/... paths.
func firstSegment(skip ...string) func(u *url.URL) string {
	return func(u *url.URL) string {
		seg, _, _ := strings.Cut(strings.Trim(u.Path, "/"), "/")
		seg = strings.ToLower(seg)
		if !tokenRe.MatchString(seg) {
			return ""
		}
		for _, s := range skip {
			if seg == s {
				return ""
			}
		}
		return seg
	}
}

// subdomain is the board token in {token}.{suffix} hosts.
func subdomain(suffix string, skip ...string) func(u *url.URL) string {
	return func(u *url.URL) string {
		host := strings.ToLower(u.Hostname())
		tok, ok := strings.CutSuffix(host, "."+suffix)
		if !ok || strings.Contains(tok, ".") || !tokenRe.MatchString(tok) {
			return ""
		}
		for _, s := range skip {
			if tok == s {
				return ""
			}
		}
		return tok
	}
}

// displayName turns a board token into a readable employer name
// ("acme-group" → "Acme Group").
func displayName(tenant string) string {
	words := strings.FieldsFunc(tenant, func(r rune) bool { return r == '-' || r == '_' || r == '.' })
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// getJSON reads a JSON feed into v; a redirect away, a 404 or a non-JSON
// answer is ErrNoBoard.
func getJSON(ctx context.Context, f Fetcher, u string, v any) error {
	body, status, err := f.Get(ctx, u, map[string]string{"Accept": "application/json"})
	if err != nil {
		return err
	}
	if status == http.StatusNotFound || status == http.StatusGone || (status >= 300 && status < 400) {
		return ErrNoBoard
	}
	if status != http.StatusOK {
		return fmt.Errorf("%s: HTTP %d", u, status)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return fmt.Errorf("%w: %s is not JSON", ErrNoBoard, u)
	}
	return nil
}

func apiProposal(platform string, baseURL func(string) string) func(string) (Proposal, error) {
	return func(tenant string) (Proposal, error) {
		name := displayName(tenant)
		rec, err := boardRecipe(platform, tenant, name)
		if err != nil {
			return Proposal{}, err
		}
		return Proposal{Type: domain.SourceAPI, BaseURL: baseURL(tenant), Name: name + " (" + platform + ")", Recipe: rec}, nil
	}
}

// Platforms returns every ATS platform discovery knows.
func Platforms() []Platform {
	return []Platform{
		greenhouse(), lever(), ashby(), workable(), recruitee(), manatal(),
		breezy(), teamtailor(), bamboohr(), zohoRecruit(), workdayPlatform(),
	}
}

// PlatformByName returns the named platform.
func PlatformByName(name string) (Platform, bool) {
	for _, p := range Platforms() {
		if p.Name == strings.ToLower(strings.TrimSpace(name)) {
			return p, true
		}
	}
	return Platform{}, false
}

func greenhouse() Platform {
	sample := func(t string) string {
		return "https://boards-api.greenhouse.io/v1/boards/" + url.PathEscape(t) + "/jobs"
	}
	return Platform{
		Name:       "greenhouse",
		CCPatterns: []string{"boards.greenhouse.io/*", "job-boards.greenhouse.io/*"},
		Tenant:     firstSegment("embed", "v1"),
		SampleURL:  sample,
		Sample: func(ctx context.Context, f Fetcher, rw func(string) string, t string) ([]Job, error) {
			var b struct {
				Jobs []struct {
					Title    string `json:"title"`
					URL      string `json:"absolute_url"`
					Location struct {
						Name string `json:"name"`
					} `json:"location"`
				} `json:"jobs"`
			}
			if err := getJSON(ctx, f, rw(sample(t)), &b); err != nil {
				return nil, err
			}
			jobs := make([]Job, 0, len(b.Jobs))
			for _, j := range b.Jobs {
				jobs = append(jobs, Job{Title: j.Title, Location: j.Location.Name, URL: j.URL})
			}
			return jobs, nil
		},
		Propose:  apiProposal("greenhouse", func(t string) string { return "https://boards-api.greenhouse.io/v1/boards/" + t }),
		Filtered: true,
	}
}

func lever() Platform {
	sample := func(t string) string { return "https://api.lever.co/v0/postings/" + url.PathEscape(t) + "?mode=json" }
	return Platform{
		Name:       "lever",
		CCPatterns: []string{"jobs.lever.co/*"},
		Tenant:     firstSegment(),
		SampleURL:  sample,
		Sample: func(ctx context.Context, f Fetcher, rw func(string) string, t string) ([]Job, error) {
			var b []struct {
				Text       string `json:"text"`
				URL        string `json:"hostedUrl"`
				Country    string `json:"country"`
				Categories struct {
					Location string `json:"location"`
				} `json:"categories"`
			}
			if err := getJSON(ctx, f, rw(sample(t)), &b); err != nil {
				return nil, err
			}
			jobs := make([]Job, 0, len(b))
			for _, j := range b {
				jobs = append(jobs, Job{Title: j.Text, Country: j.Country, Location: j.Categories.Location, URL: j.URL})
			}
			return jobs, nil
		},
		Propose:  apiProposal("lever", func(t string) string { return "https://api.lever.co/v0/postings/" + t }),
		Filtered: true,
	}
}

func ashby() Platform {
	sample := func(t string) string { return "https://api.ashbyhq.com/posting-api/job-board/" + url.PathEscape(t) }
	return Platform{
		Name:       "ashby",
		CCPatterns: []string{"jobs.ashbyhq.com/*"},
		Tenant:     firstSegment("api"),
		SampleURL:  sample,
		Sample: func(ctx context.Context, f Fetcher, rw func(string) string, t string) ([]Job, error) {
			var b struct {
				Jobs []struct {
					Title    string `json:"title"`
					Location string `json:"location"`
					URL      string `json:"jobUrl"`
					Address  struct {
						Postal struct {
							Country string `json:"addressCountry"`
						} `json:"postalAddress"`
					} `json:"address"`
				} `json:"jobs"`
			}
			if err := getJSON(ctx, f, rw(sample(t)), &b); err != nil {
				return nil, err
			}
			jobs := make([]Job, 0, len(b.Jobs))
			for _, j := range b.Jobs {
				jobs = append(jobs, Job{Title: j.Title, Country: j.Address.Postal.Country, Location: j.Location, URL: j.URL})
			}
			return jobs, nil
		},
		Propose:  apiProposal("ashby", func(t string) string { return "https://api.ashbyhq.com/posting-api/job-board/" + t }),
		Filtered: true,
	}
}

func workable() Platform {
	sample := func(t string) string {
		return "https://apply.workable.com/api/v1/widget/accounts/" + url.PathEscape(t)
	}
	return Platform{
		Name:       "workable",
		CCPatterns: []string{"apply.workable.com/*"},
		Tenant:     firstSegment("j", "api", "careers", "assets"),
		SampleURL:  sample,
		Sample: func(ctx context.Context, f Fetcher, rw func(string) string, t string) ([]Job, error) {
			var b struct {
				Jobs []struct {
					Title     string `json:"title"`
					URL       string `json:"url"`
					Country   string `json:"country"`
					City      string `json:"city"`
					Locations []struct {
						CountryCode string `json:"countryCode"`
						City        string `json:"city"`
					} `json:"locations"`
				} `json:"jobs"`
			}
			if err := getJSON(ctx, f, rw(sample(t)), &b); err != nil {
				return nil, err
			}
			var jobs []Job
			for _, j := range b.Jobs {
				country := j.Country
				if len(j.Locations) > 0 && j.Locations[0].CountryCode != "" {
					country = j.Locations[0].CountryCode
				}
				jobs = append(jobs, Job{Title: j.Title, Country: country, Location: j.City, URL: j.URL})
			}
			return jobs, nil
		},
		Propose:  apiProposal("workable", func(t string) string { return "https://apply.workable.com/" + t }),
		Filtered: true,
	}
}

func recruitee() Platform {
	sample := func(t string) string { return "https://" + t + ".recruitee.com/api/offers/" }
	return Platform{
		Name:       "recruitee",
		CCPatterns: []string{"*.recruitee.com"},
		Tenant:     subdomain("recruitee.com", "www", "app", "api", "blog", "support", "help", "careers", "status", "docs"),
		SampleURL:  sample,
		Sample: func(ctx context.Context, f Fetcher, rw func(string) string, t string) ([]Job, error) {
			var b struct {
				Offers []struct {
					Title       string `json:"title"`
					Location    string `json:"location"`
					Country     string `json:"country"`
					CountryCode string `json:"country_code"`
					URL         string `json:"careers_url"`
				} `json:"offers"`
			}
			if err := getJSON(ctx, f, rw(sample(t)), &b); err != nil {
				return nil, err
			}
			jobs := make([]Job, 0, len(b.Offers))
			for _, o := range b.Offers {
				c := o.CountryCode
				if c == "" {
					c = o.Country
				}
				jobs = append(jobs, Job{Title: o.Title, Country: c, Location: o.Location, URL: o.URL})
			}
			return jobs, nil
		},
		Propose:  apiProposal("recruitee", func(t string) string { return "https://" + t + ".recruitee.com" }),
		Filtered: true,
	}
}

func manatal() Platform {
	sample := func(t string) string {
		return "https://www.careers-page.com/api/v1.0/c/" + url.PathEscape(t) + "/jobs/"
	}
	return Platform{
		Name:       "manatal",
		CCPatterns: []string{"www.careers-page.com/*", "careers-page.com/*"},
		Tenant:     firstSegment("api", "static", "media", "assets", "accounts", "admin", "en", "fr"),
		SampleURL:  sample,
		Sample: func(ctx context.Context, f Fetcher, rw func(string) string, t string) ([]Job, error) {
			var b struct {
				Results []struct {
					Name     string `json:"position_name"`
					Hash     string `json:"hash"`
					Country  string `json:"country"`
					City     string `json:"city"`
					Location string `json:"location_display"`
				} `json:"results"`
			}
			if err := getJSON(ctx, f, rw(sample(t)), &b); err != nil {
				return nil, err
			}
			jobs := make([]Job, 0, len(b.Results))
			for _, r := range b.Results {
				loc := r.Location
				if loc == "" {
					loc = r.City
				}
				jobs = append(jobs, Job{Title: r.Name, Country: r.Country, Location: loc,
					URL: "https://www.careers-page.com/" + t + "/job/" + r.Hash})
			}
			return jobs, nil
		},
		Propose:  apiProposal("manatal", func(t string) string { return "https://www.careers-page.com/" + t }),
		Filtered: true,
	}
}

// breezy boards carry a sitemap of job pages with JobPosting JSON-LD, so
// they crawl on the sitemap engine.
func breezy() Platform {
	sample := func(t string) string { return "https://" + t + ".breezy.hr/json" }
	return Platform{
		Name:       "breezy",
		CCPatterns: []string{"*.breezy.hr"},
		Tenant:     subdomain("breezy.hr", "www", "app", "api", "help", "developer", "assets-cdn", "marketplace"),
		SampleURL:  sample,
		Sample: func(ctx context.Context, f Fetcher, rw func(string) string, t string) ([]Job, error) {
			var b []struct {
				Name     string `json:"name"`
				URL      string `json:"url"`
				Location struct {
					Name    string `json:"name"`
					City    string `json:"city"`
					Country struct {
						ID   string `json:"id"`
						Name string `json:"name"`
					} `json:"country"`
				} `json:"location"`
			}
			if err := getJSON(ctx, f, rw(sample(t)), &b); err != nil {
				return nil, err
			}
			jobs := make([]Job, 0, len(b))
			for _, j := range b {
				c := j.Location.Country.ID
				if c == "" {
					c = j.Location.Country.Name
				}
				jobs = append(jobs, Job{Title: j.Name, Country: c, Location: j.Location.Name, URL: j.URL})
			}
			return jobs, nil
		},
		Propose: func(t string) (Proposal, error) {
			return Proposal{Type: domain.SourceSitemap, BaseURL: "https://" + t + ".breezy.hr", Name: displayName(t) + " (breezy)"}, nil
		},
	}
}

// teamtailor boards publish an RSS feed of jobs with their locations, and
// job pages with JobPosting JSON-LD listed in the board's sitemap.
func teamtailor() Platform {
	sample := func(t string) string { return "https://" + t + ".teamtailor.com/jobs.rss" }
	return Platform{
		Name:       "teamtailor",
		CCPatterns: []string{"*.teamtailor.com"},
		Tenant:     subdomain("teamtailor.com", "www", "app", "api", "career", "support", "docs", "partner", "status", "assets"),
		SampleURL:  sample,
		Sample: func(ctx context.Context, f Fetcher, rw func(string) string, t string) ([]Job, error) {
			body, status, err := f.Get(ctx, rw(sample(t)), nil)
			if err != nil {
				return nil, err
			}
			if status != http.StatusOK {
				return nil, ErrNoBoard
			}
			return parseTeamtailorRSS(body)
		},
		Propose: func(t string) (Proposal, error) {
			return Proposal{Type: domain.SourceSitemap, BaseURL: "https://" + t + ".teamtailor.com", Name: displayName(t) + " (teamtailor)"}, nil
		},
	}
}

func parseTeamtailorRSS(body []byte) ([]Job, error) {
	var feed struct {
		Items []struct {
			Title     string `xml:"title"`
			Link      string `xml:"link"`
			Locations []struct {
				City    string `xml:"city"`
				Country string `xml:"country"`
			} `xml:"locations>location"`
		} `xml:"channel>item"`
	}
	if err := xml.Unmarshal(body, &feed); err != nil {
		return nil, fmt.Errorf("%w: feed is not RSS", ErrNoBoard)
	}
	jobs := make([]Job, 0, len(feed.Items))
	for _, it := range feed.Items {
		j := Job{Title: strings.TrimSpace(it.Title), URL: strings.TrimSpace(it.Link)}
		if len(it.Locations) > 0 {
			j.Country, j.Location = it.Locations[0].Country, it.Locations[0].City
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

// bamboohr's careers list has no descriptions, so a board is proposed as an
// HTML source whose recipe an operator generates after approval.
func bamboohr() Platform {
	sample := func(t string) string { return "https://" + t + ".bamboohr.com/careers/list" }
	return Platform{
		Name:       "bamboohr",
		CCPatterns: []string{"*.bamboohr.com"},
		Tenant:     subdomain("bamboohr.com", "www", "app", "api", "help", "status", "marketplace", "partners", "documentation"),
		SampleURL:  sample,
		Sample: func(ctx context.Context, f Fetcher, rw func(string) string, t string) ([]Job, error) {
			var b struct {
				Result []struct {
					ID       any    `json:"id"`
					Name     string `json:"jobOpeningName"`
					Location struct {
						City  string `json:"city"`
						State string `json:"state"`
					} `json:"location"`
					ATS struct {
						City    string `json:"city"`
						Country string `json:"country"`
					} `json:"atsLocation"`
				} `json:"result"`
			}
			if err := getJSON(ctx, f, rw(sample(t)), &b); err != nil {
				return nil, err
			}
			jobs := make([]Job, 0, len(b.Result))
			for _, r := range b.Result {
				loc := strings.Trim(r.Location.City+", "+r.Location.State, ", ")
				if r.ATS.City != "" {
					loc = r.ATS.City
				}
				jobs = append(jobs, Job{Title: r.Name, Country: r.ATS.Country, Location: loc,
					URL: fmt.Sprintf("https://%s.bamboohr.com/careers/%v", t, r.ID)})
			}
			return jobs, nil
		},
		Propose: func(t string) (Proposal, error) {
			return Proposal{Type: domain.SourceGenericHTML, BaseURL: "https://" + t + ".bamboohr.com",
				ListingPath: "/careers", Name: displayName(t) + " (bamboohr)"}, nil
		},
	}
}

// zohoJobsRe finds the jobs JSON a Zoho Recruit careers page embeds in a
// hidden input.
var zohoJobsRe = regexp.MustCompile(`<input[^>]*value="(\[[^"]*\])"[^>]*id="jobs"`)

// zohoRecruit careers pages embed their jobs as JSON; job pages carry no
// JSON-LD, so a board is proposed as an HTML source whose recipe an
// operator generates after approval. robots.txt allows /jobs/.
func zohoRecruit() Platform {
	sample := func(t string) string { return "https://" + t + ".zohorecruit.com/jobs/Careers" }
	return Platform{
		Name:       "zoho_recruit",
		CCPatterns: []string{"*.zohorecruit.com"},
		Tenant:     subdomain("zohorecruit.com", "www", "recruit", "help", "api", "accounts"),
		SampleURL:  sample,
		Sample: func(ctx context.Context, f Fetcher, rw func(string) string, t string) ([]Job, error) {
			body, status, err := f.Get(ctx, rw(sample(t)), nil)
			if err != nil {
				return nil, err
			}
			if status != http.StatusOK {
				return nil, ErrNoBoard
			}
			return parseZohoJobs(body, "https://"+t+".zohorecruit.com")
		},
		Propose: func(t string) (Proposal, error) {
			return Proposal{Type: domain.SourceGenericHTML, BaseURL: "https://" + t + ".zohorecruit.com",
				ListingPath: "/jobs/Careers", Name: displayName(t) + " (zoho recruit)"}, nil
		},
	}
}

func parseZohoJobs(body []byte, origin string) ([]Job, error) {
	m := zohoJobsRe.FindSubmatch(body)
	if m == nil {
		return nil, fmt.Errorf("%w: no jobs list on the careers page", ErrNoBoard)
	}
	var rows []struct {
		Title   string `json:"Posting_Title"`
		Name    string `json:"Job_Opening_Name"`
		ID      string `json:"id"`
		City    string `json:"City"`
		Country string `json:"Country"`
		Publish *bool  `json:"Publish"`
	}
	if err := json.Unmarshal([]byte(html.UnescapeString(string(m[1]))), &rows); err != nil {
		return nil, fmt.Errorf("%w: unreadable jobs list", ErrNoBoard)
	}
	jobs := make([]Job, 0, len(rows))
	for _, r := range rows {
		if r.Publish != nil && !*r.Publish {
			continue
		}
		title := r.Title
		if title == "" {
			title = r.Name
		}
		jobs = append(jobs, Job{Title: title, Country: r.Country, Location: r.City, URL: origin + "/jobs/Careers/" + r.ID})
	}
	return jobs, nil
}

// workdaySiteRe is a plausible Workday career-site name.
var workdaySiteRe = regexp.MustCompile(`^[A-Za-z0-9_-]{2,80}$`)

// workdaySamplePages is how many pages of 20 postings a Workday board is
// sampled over: large global boards list African jobs past the first page.
const workdaySamplePages = 3

// workdayPlatform finds Workday career sites; the tenant is the site's base
// URL (https://absa.wd3.myworkdayjobs.com/ABSAcareersite), crawled by the
// workday engine.
func workdayPlatform() Platform {
	return Platform{
		Name:       "workday",
		CCPatterns: []string{"*.myworkdayjobs.com"},
		Tenant: func(u *url.URL) string {
			host := strings.ToLower(u.Hostname())
			if !strings.HasSuffix(host, ".myworkdayjobs.com") || strings.Count(host, ".") < 3 {
				return ""
			}
			var site string
			for _, s := range strings.Split(strings.Trim(u.Path, "/"), "/") {
				if s == "" || len(s) == 5 && s[2] == '-' { // locale segment (en-US)
					continue
				}
				site = s
				break
			}
			if site == "" || site == "wday" || site == "job" || !workdaySiteRe.MatchString(site) {
				return ""
			}
			return "https://" + host + "/" + site
		},
		SampleURL: func(t string) string {
			b, err := workday.ParseBoard(t)
			if err != nil {
				return t
			}
			return b.ListURL()
		},
		Sample: func(ctx context.Context, f Fetcher, rw func(string) string, t string) ([]Job, error) {
			b, err := workday.ParseBoard(t)
			if err != nil {
				return nil, fmt.Errorf("%w: %w", ErrNoBoard, err)
			}
			var jobs []Job
			for page := range workdaySamplePages {
				req := fmt.Appendf(nil, `{"appliedFacets":{},"limit":20,"offset":%d,"searchText":""}`, page*20)
				body, status, err := f.Post(ctx, rw(b.ListURL()), req, map[string]string{
					"Content-Type": "application/json", "Accept": "application/json"})
				if err != nil {
					return nil, err
				}
				if status != http.StatusOK {
					if page == 0 {
						return nil, ErrNoBoard
					}
					break
				}
				var r struct {
					Total    int `json:"total"`
					Postings []struct {
						Title    string `json:"title"`
						Path     string `json:"externalPath"`
						Location string `json:"locationsText"`
					} `json:"jobPostings"`
				}
				if err := json.Unmarshal(body, &r); err != nil {
					return nil, fmt.Errorf("%w: unreadable postings", ErrNoBoard)
				}
				for _, p := range r.Postings {
					jobs = append(jobs, Job{Title: p.Title, Location: p.Location, URL: b.PageURL(p.Path)})
				}
				if len(r.Postings) < 20 || (page+1)*20 >= r.Total {
					break
				}
			}
			return jobs, nil
		},
		Propose: func(t string) (Proposal, error) {
			b, err := workday.ParseBoard(t)
			if err != nil {
				return Proposal{}, err
			}
			return Proposal{Type: domain.SourceWorkday, BaseURL: t, Name: displayName(b.Tenant) + " careers (workday)"}, nil
		},
	}
}
