package sourcediscovery

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// site is one fake employer host.
type site struct {
	robots   string            // the host's robots.txt (Sitemap: lines)
	pages    map[string]string // path → body
	sitemaps map[string]string // path → XML
}

func jobPage(title, country, locality string) string {
	addr := ""
	if country != "" || locality != "" {
		addr = fmt.Sprintf(`,"jobLocation":{"@type":"Place","address":{"@type":"PostalAddress","addressLocality":%q,"addressCountry":%q}}`, locality, country)
	}
	return fmt.Sprintf(`<html><head><script type="application/ld+json">{"@context":"https://schema.org","@type":"JobPosting","title":%q,"description":"<p>A role with a long enough description for the posting.</p>","hiringOrganization":{"@type":"Organization","name":"Acme Kenya Ltd"}%s}</script></head><body>%s</body></html>`, title, addr, title)
}

const benignTerms = `<html><body><h1>Terms and Conditions</h1><p>By using this site you agree to these terms. We may update them. Content is provided as is.</p></body></html>`
const forbiddingTerms = `<html><body><h1>Terms of Use</h1><p>You agree not to use any robot, spider, scraper or other automated means to access the site for any purpose without our express written permission.</p></body></html>`

// siteServer serves several fake hosts under /{host}/...; the global
// robots.txt (what the crawler's robots check reads) is robotsTxt.
func siteServer(t *testing.T, robotsTxt string, sites map[string]site) (func(string) string, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			_, _ = w.Write([]byte(robotsTxt))
			return
		}
		mu.Lock()
		asked = append(asked, r.URL.Path)
		mu.Unlock()
		host, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		path = "/" + path
		s, ok := sites[host]
		if !ok {
			http.NotFound(w, r)
			return
		}
		switch {
		case path == "/robots.txt" && s.robots != "":
			_, _ = w.Write([]byte(s.robots))
		case s.sitemaps[path] != "":
			_, _ = w.Write([]byte(s.sitemaps[path]))
		case s.pages[path] != "":
			_, _ = w.Write([]byte(s.pages[path]))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil {
			return raw
		}
		return srv.URL + "/" + u.Host + u.Path
	}, &asked
}

func urlset(host string, paths ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
	for _, p := range paths {
		fmt.Fprintf(&b, "<url><loc>https://%s%s</loc></url>", host, p)
	}
	b.WriteString(`</urlset>`)
	return b.String()
}

func employerSite(host string, jobs map[string]string, terms string) site {
	paths := []string{"/about", "/contact"}
	pages := map[string]string{"/about": "<html>about</html>"}
	for p, body := range jobs {
		paths = append(paths, p)
		pages[p] = body
	}
	if terms != "" {
		pages["/terms-and-conditions"] = terms
	}
	return site{
		robots: "User-agent: *\nDisallow:\nSitemap: https://" + host + "/sitemap_index.xml\n",
		sitemaps: map[string]string{
			"/sitemap_index.xml": `<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">` +
				`<sitemap><loc>https://` + host + `/page-sitemap.xml</loc></sitemap>` +
				`<sitemap><loc>https://` + host + `/job_listing-sitemap.xml</loc></sitemap></sitemapindex>`,
			"/page-sitemap.xml":        urlset(host, "/about", "/contact"),
			"/job_listing-sitemap.xml": urlset(host, paths[2:]...),
		},
		pages: pages,
	}
}

func TestDiscoverSitesProposesAfricanCareerSites(t *testing.T) {
	sites := map[string]site{
		"acme.co.ke": employerSite("acme.co.ke", map[string]string{
			"/jobs/cook":    jobPage("Cook", "KE", "Nairobi"),
			"/jobs/guard":   jobPage("Security Guard", "", "Thika"),
			"/jobs/driver":  jobPage("Driver", "", ""), // no location: the .ke domain's country
			"/jobs/cleaner": jobPage("Cleaner", "Uganda", "Kampala"),
		}, benignTerms),
		"forbid.co.ke": employerSite("forbid.co.ke", map[string]string{
			"/jobs/a": jobPage("Nurse", "KE", "Kisumu"), "/jobs/b": jobPage("Clerk", "KE", "Kisumu"),
		}, forbiddingTerms),
		"blocked.co.ke": employerSite("blocked.co.ke", map[string]string{
			"/jobs/a": jobPage("Nurse", "KE", ""), "/jobs/b": jobPage("Clerk", "KE", ""),
		}, ""),
		"nojobs.co.ke": employerSite("nojobs.co.ke", map[string]string{
			"/jobs/a": "<html>apply by email</html>", "/jobs/b": "<html>closed</html>",
		}, ""),
		"foreign.co.ke": employerSite("foreign.co.ke", map[string]string{
			"/jobs/a": jobPage("Analyst", "US", "Austin"), "/jobs/b": jobPage("Engineer", "DE", "Berlin"),
			"/jobs/c": jobPage("Teller", "KE", "Nairobi"),
		}, ""),
		"nositemap.co.ke": {pages: map[string]string{"/": "<html>home</html>"}},
		"known.co.ke":     employerSite("known.co.ke", map[string]string{"/jobs/a": jobPage("Cook", "KE", "")}, ""),
	}
	rewrite, asked := siteServer(t, "User-agent: *\nDisallow: /blocked.co.ke/\n", sites)
	var seeds []SiteSeed
	for h := range sites {
		seeds = append(seeds, SiteSeed{Host: h, FoundVia: "commoncrawl:CC-MAIN-2026-47"})
	}
	cfg := SiteConfig{
		Fetcher:      testFetcher(),
		Limiter:      httpx.NewHostLimiter(time.Millisecond),
		HostInterval: time.Millisecond,
		Known:        func(_, _, base string) bool { return base == "https://known.co.ke" },
		Rewrite:      rewrite,
	}

	cands, rep, err := DiscoverSites(context.Background(), cfg, seeds)
	require.NoError(t, err)
	require.Equal(t, SiteReport{Hosts: 7, Known: 1, Checked: 6, NoSitemap: 1, NoJobs: 1, Blocked: 1, Terms: 1, Elsewhere: 1, Qualified: 1}, rep)
	require.Len(t, cands, 1)

	c := cands[0]
	require.Equal(t, "sitemap_jsonld", c.DiscoveredBy())
	require.Equal(t, "acme.co.ke", c.Tenant)
	require.Equal(t, domain.SourceSitemap, c.Proposal.Type)
	require.Equal(t, "https://acme.co.ke", c.Proposal.BaseURL)
	require.Equal(t, "Acme Kenya Ltd careers", c.Proposal.Name)
	require.Equal(t, 4, c.Sample.Jobs)
	require.Equal(t, map[string]int{"KE": 3, "UG": 1}, c.Sample.Countries, "postings with no country take the .ke domain's")
	require.Equal(t, TermsNoRestriction, c.TermsVerdict)
	require.Equal(t, "https://acme.co.ke/terms-and-conditions", c.TermsURL)

	for _, p := range *asked {
		require.False(t, strings.HasPrefix(p, "/blocked.co.ke/jobs"), "a disallowed site's pages are never read: %s", p)
		require.False(t, strings.HasPrefix(p, "/known.co.ke/"), "a known site is not checked again")
	}
}

func TestTermsForbidAutomation(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"You agree not to use any robot, spider, scraper or other automated means to access the Site.", true},
		{"Scraping of job listings is strictly prohibited.", true},
		{"You may not crawl this website without our prior written consent.", true},
		{"Data mining and harvesting of content is not permitted.", true},
		{"Use of automated systems to access the site is forbidden.", true},
		{"We use cookies. Content is provided as is. We may update these terms at any time.", false},
		{"Our robots welcome you. You may not post unlawful content.", false},
		{"You may not post unlawful content. We crawl the web to improve search.", false},
		{"Copying our logo is prohibited.", false},
	}
	for _, tc := range cases {
		t.Run(tc.text, func(t *testing.T) {
			require.Equal(t, tc.want, TermsForbidAutomation(tc.text))
		})
	}
}

func TestTermsCheckerSkipsSoft404sAndMissingPages(t *testing.T) {
	rewrite, _ := siteServer(t, "User-agent: *\nDisallow: /locked.co.ke/terms\n", map[string]site{
		"soft.co.ke":   {pages: map[string]string{"/terms": "<html>Welcome home</html>", "/tos": benignTerms}},
		"none.co.ke":   {},
		"locked.co.ke": {pages: map[string]string{"/terms": forbiddingTerms}},
	})
	tc := TermsChecker{Fetcher: testFetcher(), Rewrite: rewrite}
	page, verdict := tc.Check(context.Background(), "https://soft.co.ke")
	require.Equal(t, "https://soft.co.ke/tos", page)
	require.Equal(t, TermsNoRestriction, verdict)

	page, verdict = tc.Check(context.Background(), "https://none.co.ke/")
	require.Empty(t, page)
	require.Equal(t, TermsNotFound, verdict)

	_, verdict = tc.Check(context.Background(), "https://locked.co.ke")
	require.Equal(t, TermsNotFound, verdict, "a terms page robots.txt disallows is not read")
}

// fakeQuerier answers employer queries by pattern.
type fakeQuerier struct {
	urls  map[string][]string
	opts  []QueryOpts
	fails map[string]error
}

func (f *fakeQuerier) Query(_ context.Context, pattern string, opts QueryOpts) ([]string, error) {
	f.opts = append(f.opts, opts)
	return f.urls[pattern], f.fails[pattern]
}

func TestEmployerHostsFromTheIndex(t *testing.T) {
	q := &fakeQuerier{
		urls: map[string][]string{
			"*.ke": {
				"https://www.acme.co.ke/careers", "https://acme.co.ke/careers/cook",
				"https://www.brightermonday.co.ke/jobs", "https://www.jobberman.com/jobs",
				"https://beta.or.ke/vacancies/",
			},
			"*.ug": {"https://gamma.co.ug/jobs"},
		},
		fails: map[string]error{"*.ug": ErrCCUnavailable},
	}
	seeds, err := EmployerHosts(context.Background(), q, "CC-MAIN-2026-47", []string{"ke", "ug"}, 3)
	require.ErrorIs(t, err, ErrCCUnavailable, "a failed domain is reported")
	var hosts []string
	for _, s := range seeds {
		hosts = append(hosts, s.Host)
		require.Equal(t, "commoncrawl:CC-MAIN-2026-47", s.FoundVia)
	}
	require.Equal(t, []string{"acme.co.ke", "beta.or.ke", "gamma.co.ug"}, hosts, "boards and duplicates left out, www stripped")
	require.Equal(t, 3, q.opts[0].RandomPages)
	require.Equal(t, []string{careerPathFilter}, q.opts[0].Filters)
}

func TestSpreadPicksAcrossTheList(t *testing.T) {
	require.Equal(t, []string{"a", "b"}, spread([]string{"a", "b"}, 4))
	require.Equal(t, []string{"0", "3", "6", "9"}, spread([]string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}, 4))
}

func TestTLDCountry(t *testing.T) {
	require.Equal(t, "KE", tldCountry("acme.co.ke"))
	require.Equal(t, "UG", tldCountry("acme.ug"))
	require.Equal(t, "", tldCountry("acme.com"))
	require.Equal(t, "", tldCountry("acme.de"), "only African country domains")
	require.Equal(t, "", tldCountry("acme.org"), "a three-letter domain is not a country code")
}

// The fetcher follows no redirects, so a site served only on www. is found
// by trying that host in its own right.
func TestDiscoverSitesTriesTheWWWHost(t *testing.T) {
	rewrite, _ := siteServer(t, "User-agent: *\nDisallow:\n", map[string]site{
		"www.acme.co.ke": employerSite("www.acme.co.ke", map[string]string{
			"/jobs/a": jobPage("Cook", "KE", ""), "/jobs/b": jobPage("Guard", "KE", ""),
		}, ""),
	})
	cands, rep, err := DiscoverSites(context.Background(),
		SiteConfig{Fetcher: testFetcher(), Rewrite: rewrite},
		[]SiteSeed{{Host: "acme.co.ke", FoundVia: "curated"}})
	require.NoError(t, err)
	require.Equal(t, 1, rep.Qualified)
	require.Equal(t, "https://www.acme.co.ke", cands[0].Proposal.BaseURL)
}

// Past MaxSites, curated hosts are kept and the index's hosts are sampled
// at random rather than cut in index (country domain) order.
func TestDiscoverSitesSamplesIndexHostsAtRandom(t *testing.T) {
	seeds := []SiteSeed{{Host: "curated.co.ke", FoundVia: "curated"}}
	for i := range 40 {
		seeds = append(seeds, SiteSeed{Host: fmt.Sprintf("h%02d.co.ke", i), FoundVia: "commoncrawl:x"})
	}
	var mu sync.Mutex
	checked := map[string]int{}
	cfg := SiteConfig{MaxSites: 5, Known: func(_, host, _ string) bool { return false }}
	rewrite, asked := siteServer(t, "User-agent: *\nDisallow:\n", nil)
	cfg.Fetcher, cfg.Rewrite = testFetcher(), rewrite
	for range 20 {
		*asked = nil
		_, rep, err := DiscoverSites(context.Background(), cfg, seeds)
		require.NoError(t, err)
		require.Equal(t, 5, rep.Checked)
		mu.Lock()
		hosts := map[string]bool{}
		for _, p := range *asked {
			h, _, _ := strings.Cut(strings.TrimPrefix(p, "/"), "/")
			hosts[strings.TrimPrefix(h, "www.")] = true
		}
		require.True(t, hosts["curated.co.ke"], "curated hosts are always checked")
		for h := range hosts {
			checked[h]++
		}
		mu.Unlock()
	}
	require.Greater(t, len(checked), 10, "index hosts beyond the first few get checked across runs")
}
