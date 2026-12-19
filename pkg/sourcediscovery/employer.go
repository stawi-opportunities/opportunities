package sourcediscovery

import (
	"bufio"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/spec/schemaorgjsonld"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// SiteSeed is a candidate employer host.
type SiteSeed struct {
	Host     string
	FoundVia string
}

// genericCountryDomains are country domains used mostly by sites of no
// particular country (a ".io" start-up is not in the Chagos Islands), or
// with next to none of their own: they are not searched for employers and
// say nothing about where a job is.
var genericCountryDomains = map[string]bool{
	"ac": true, "ag": true, "ai": true, "as": true, "bz": true, "cc": true, "co": true, "cx": true,
	"fm": true, "gg": true, "io": true, "la": true, "ly": true, "me": true, "nu": true, "pw": true,
	"sh": true, "st": true, "tk": true, "to": true, "tv": true, "vc": true, "ws": true,
	"aq": true, "bv": true, "hm": true, "um": true, "eh": true, "bl": true, "mf": true,
}

// CountryTLDs are the country domains searched for employer career pages:
// every country's but the generic ones. The United Kingdom's is .uk.
var CountryTLDs = func() []string {
	var out []string
	for _, code := range locale.ValidCountryCodes() {
		tld := strings.ToLower(code)
		if code == "GB" {
			tld = "uk"
		}
		if !genericCountryDomains[tld] {
			out = append(out, tld)
		}
	}
	return out
}()

// careerPathFilter is the CDX filter for career-page URLs.
const careerPathFilter = `~url:.*/(careers?|jobs|vacanc(y|ies)|job-openings|work-with-us|join-us|recruitment)([/?#].*)?$`

// EmployerQuerier is the slice of CCIndex employer discovery reads.
type EmployerQuerier interface {
	Query(ctx context.Context, pattern string, opts QueryOpts) ([]string, error)
}

// boardHosts are job boards and ATS hosts: discovery looks for employers'
// own sites (boards are onboarded by hand, ATS boards by DiscoverATS).
var boardHostSuffixes = []string{
	"greenhouse.io", "lever.co", "ashbyhq.com", "workable.com", "recruitee.com", "breezy.hr",
	"teamtailor.com", "bamboohr.com", "zohorecruit.com", "myworkdayjobs.com", "careers-page.com",
	"smartrecruiters.com", "linkedin.com", "indeed.com", "glassdoor.com", "facebook.com",
	"brightermonday.co.ke", "brightermonday.co.ug", "brightermonday.co.tz", "fuzu.com", "myjobmag.co.ke",
	"jobwebkenya.com", "careerpointkenya.co.ke", "corporatestaffing.co.ke", "kenyajob.com",
}

// EmployerHosts lists hosts on African country domains with career-page
// URLs in the index: pagesPerTLD index pages picked at random per domain,
// so successive runs cover each domain.
func EmployerHosts(ctx context.Context, q EmployerQuerier, indexID string, tlds []string, pagesPerTLD int) ([]SiteSeed, error) {
	seen := map[string]bool{}
	var out []SiteSeed
	var errs []error
	for _, tld := range tlds {
		urls, err := q.Query(ctx, "*."+tld, QueryOpts{Filters: []string{careerPathFilter}, RandomPages: pagesPerTLD})
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if err != nil {
			errs = append(errs, err)
		}
		for _, raw := range urls {
			u, perr := url.Parse(raw)
			if perr != nil {
				continue
			}
			host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
			if host == "" || seen[host] || isBoardHost(host) {
				continue
			}
			seen[host] = true
			out = append(out, SiteSeed{Host: host, FoundVia: "commoncrawl:" + indexID})
		}
	}
	return out, errors.Join(errs...)
}

func isBoardHost(host string) bool {
	for _, s := range boardHostSuffixes {
		if host == s || strings.HasSuffix(host, "."+s) {
			return true
		}
	}
	for _, b := range boardBrands {
		if crawlpolicy.BrandHost(host, b) {
			return true
		}
	}
	return false
}

// boardBrands are job boards on a domain per country (jobberman.com,
// jobberman.com.gh): not employer career sites, whatever the country.
var boardBrands = []string{
	"jobberman", "brightermonday", "linkedin", "indeed", "fuzu", "zoomtanzania",
	"greatugandajobs", "jobinrwanda", "ethiojobs", "geezjobs", "theugandanjobline",
}

// SiteConfig tunes employer career-site discovery.
type SiteConfig struct {
	// Fetcher is the crawler's client (honest User-Agent, the opt-out list,
	// robots.txt Crawl-delay).
	Fetcher Fetcher
	// OptOuts is the owner-managed opt-out list (nil checks nothing): a
	// site on it is not proposed.
	OptOuts      crawlpolicy.OptOuts
	Limiter      *httpx.HostLimiter
	HostInterval time.Duration
	Concurrency  int // sites at once (default 4)
	MaxSites     int // sites checked per run (default 150)
	// MaxSitemaps caps the sitemap files read per site (default 6),
	// SamplePages the job pages read (default 4), MinJobPages how many must
	// carry a JobPosting (default 2).
	MaxSitemaps int
	SamplePages int
	MinJobPages int
	// MinShare of the sampled postings must name a country (default 0.5):
	// the sitemap engine crawls every listing.
	MinShare float64
	// Known reports a site already a source (by base URL).
	Known   func(platform, tenant, baseURL string) bool
	Rewrite func(string) string
}

func (c *SiteConfig) defaults() {
	if c.Concurrency <= 0 {
		c.Concurrency = 4
	}
	if c.MaxSites <= 0 {
		c.MaxSites = 150
	}
	if c.MaxSitemaps <= 0 {
		c.MaxSitemaps = 6
	}
	if c.SamplePages <= 0 {
		c.SamplePages = 4
	}
	if c.MinJobPages <= 0 {
		c.MinJobPages = 2
	}
	if c.MinShare <= 0 {
		c.MinShare = 0.5
	}
	if c.Rewrite == nil {
		c.Rewrite = func(s string) string { return s }
	}
	if c.Known == nil {
		c.Known = func(string, string, string) bool { return false }
	}
}

// SiteReport counts what employer discovery did.
type SiteReport struct {
	Hosts     int `json:"hosts"`
	Known     int `json:"known"`
	Checked   int `json:"checked"`
	NoSitemap int `json:"no_sitemap"`
	NoJobs    int `json:"no_jobs"`
	Blocked   int `json:"blocked"`
	NoCountry int `json:"no_country"`
	Qualified int `json:"qualified"`
}

// DiscoverSites checks each employer host for a sitemap whose job pages
// carry schema.org JobPosting JSON-LD for jobs that name their country.
func DiscoverSites(ctx context.Context, cfg SiteConfig, seeds []SiteSeed) ([]Candidate, SiteReport, error) {
	cfg.defaults()
	rep := SiteReport{Hosts: len(seeds)}
	var todo []SiteSeed
	for _, s := range seeds {
		if cfg.Known("", s.Host, "https://"+s.Host) {
			rep.Known++
			continue
		}
		todo = append(todo, s)
	}
	if len(todo) > cfg.MaxSites {
		// Curated hosts first; the index's hosts in random order, since
		// they arrive grouped by country domain and sorted, and a cut in
		// that order would check only the first domain's hosts.
		var curated, found []SiteSeed
		for _, s := range todo {
			if s.FoundVia == "curated" {
				curated = append(curated, s)
			} else {
				found = append(found, s)
			}
		}
		rand.Shuffle(len(found), func(i, j int) { found[i], found[j] = found[j], found[i] })
		todo = append(curated, found...)[:cfg.MaxSites]
	}

	var (
		mu  sync.Mutex
		out []Candidate
		wg  sync.WaitGroup
		sem = make(chan struct{}, cfg.Concurrency)
	)
	for _, s := range todo {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(seed SiteSeed) {
			defer wg.Done()
			defer func() { <-sem }()
			c, outcome := checkSite(ctx, cfg, seed)
			recordSampled(MethodSitemap, outcome)
			mu.Lock()
			defer mu.Unlock()
			rep.Checked++
			switch outcome {
			case outcomeQualified:
				rep.Qualified++
				out = append(out, c)
			case outcomeNoSitemap:
				rep.NoSitemap++
			case outcomeNoJobs:
				rep.NoJobs++
			case outcomeBlocked:
				rep.Blocked++
			case outcomeNoCountry:
				rep.NoCountry++
			}
		}(s)
	}
	wg.Wait()
	spreadCountries(out)
	return out, rep, ctx.Err()
}

// Employer-site outcomes, beside the shared ones.
const (
	outcomeNoSitemap = "no_sitemap"
	outcomeNoJobs    = "no_jobposting"
)

var jobURLRe = regexp.MustCompile(`(?i)/(jobs?|careers?|vacanc(y|ies)|positions?|openings?|job-openings|opportunit(y|ies)|recruitment|adverts?)(/|-|_)[^/]`)

// jobSitemapRe marks the job sitemaps of an index.
var jobSitemapRe = regexp.MustCompile(`(?i)(job|career|vacanc|position|opening|listing|recruit)`)

func checkSite(ctx context.Context, cfg SiteConfig, seed SiteSeed) (Candidate, string) {
	base := "https://" + seed.Host
	if crawlpolicy.CheckOptOut(ctx, cfg.OptOuts, base+"/") != nil {
		return Candidate{}, outcomeBlocked
	}
	if cfg.Limiter != nil {
		ctx = httpx.WithHostLimit(ctx, cfg.Limiter, cfg.HostInterval)
	}
	get := func(u string) ([]byte, int, error) {
		read := cfg.Rewrite(u)
		if cfg.Limiter != nil {
			if err := cfg.Limiter.Wait(ctx, read, cfg.HostInterval); err != nil {
				return nil, 0, err
			}
		}
		return cfg.Fetcher.Get(ctx, read, nil)
	}

	// The fetcher follows no redirects, so the www. form is tried in its
	// own right when the bare host serves no sitemap.
	var jobURLs []string
	disallowed := false
	for _, b := range []string{base, "https://www." + seed.Host} {
		urls, err := siteJobURLs(get, b, cfg.MaxSitemaps)
		disallowed = disallowed || errors.Is(err, crawlpolicy.ErrOptedOut)
		if len(urls) > 0 {
			jobURLs, base = urls, b
			break
		}
	}
	switch {
	case len(jobURLs) > 0:
	case disallowed:
		return Candidate{}, outcomeBlocked
	default:
		return Candidate{}, outcomeNoSitemap
	}

	var jobs []Job
	pages, name := 0, ""
	for _, u := range spread(jobURLs, cfg.SamplePages) {
		body, status, err := get(u)
		if errors.Is(err, crawlpolicy.ErrOptedOut) {
			return Candidate{}, outcomeBlocked
		}
		if err != nil || status != http.StatusOK {
			continue
		}
		postings := schemaorgjsonld.ExtractJobPostings(body)
		if len(postings) == 0 {
			continue
		}
		pages++
		for _, raw := range postings {
			opp, err := schemaorgjsonld.MapJobPosting(raw)
			if err != nil || opp == nil || strings.TrimSpace(opp.Title) == "" {
				continue
			}
			j := Job{Title: opp.Title, Location: opp.LocationText, URL: u}
			if opp.AnchorLocation != nil {
				j.Country = opp.AnchorLocation.Country
			}
			if j.CountryCode() == "" {
				// A posting that names no country is in the site's country.
				j.Country = tldCountry(seed.Host)
			}
			if name == "" {
				name = strings.TrimSpace(opp.IssuingEntity)
			}
			jobs = append(jobs, j)
		}
	}
	if pages < cfg.MinJobPages {
		return Candidate{}, outcomeNoJobs
	}
	s := Summarize(jobs)
	if s.Located == 0 || s.Share() < cfg.MinShare {
		return Candidate{}, outcomeNoCountry
	}
	if name == "" {
		name = seed.Host
	}
	return Candidate{
		Method: MethodSitemap, Tenant: seed.Host, FoundVia: seed.FoundVia,
		Proposal: Proposal{Type: domain.SourceSitemap, BaseURL: base, Name: name + " careers"},
		Sample:   s,
	}, outcomeQualified
}

// tldCountry is the country of a host's country domain, or "".
func tldCountry(host string) string {
	i := strings.LastIndex(host, ".")
	if i < 0 || len(host)-i-1 != 2 {
		return "" // country domains are two letters ("com" would read as Comoros)
	}
	tld := strings.ToLower(host[i+1:])
	if tld == "uk" {
		return "GB"
	}
	if genericCountryDomains[tld] {
		return ""
	}
	return locale.CountryCode(tld)
}

// spread picks n URLs spread over the list (sitemaps are often in date
// order: the first and the last entries alone would over-sample one era).
func spread(urls []string, n int) []string {
	if len(urls) <= n {
		return urls
	}
	out := make([]string, 0, n)
	step := float64(len(urls)-1) / float64(n-1)
	for i := range n {
		out = append(out, urls[int(float64(i)*step+0.5)])
	}
	return out
}

type sitemapDoc struct {
	XMLName  xml.Name
	Sitemaps []struct {
		Loc string `xml:"loc"`
	} `xml:"sitemap"`
	URLs []struct {
		Loc string `xml:"loc"`
	} `xml:"url"`
}

// maxJobURLs caps the job URLs collected from one site.
const maxJobURLs = 500

// siteJobURLs reads a site's sitemaps (robots.txt Sitemap: lines, else the
// usual locations) and returns its job-page URLs on the site's own host.
func siteJobURLs(get func(string) ([]byte, int, error), base string, maxSitemaps int) ([]string, error) {
	var queue []string
	if body, status, err := get(base + "/robots.txt"); err == nil && status == http.StatusOK {
		sc := bufio.NewScanner(bytes.NewReader(body))
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "sitemap") {
				queue = append(queue, strings.TrimSpace(v))
			}
		}
	}
	if len(queue) == 0 {
		queue = []string{base + "/sitemap.xml", base + "/sitemap_index.xml", base + "/wp-sitemap.xml"}
	}
	baseHost := hostOf(base)
	read := 0
	seen := map[string]bool{}
	var jobURLs []string
	for len(queue) > 0 && read < maxSitemaps && len(jobURLs) < maxJobURLs {
		sm := queue[0]
		queue = queue[1:]
		if seen[sm] || hostOf(sm) != baseHost || strings.HasSuffix(strings.ToLower(sm), ".gz") {
			continue
		}
		seen[sm] = true
		body, status, err := get(sm)
		if errors.Is(err, crawlpolicy.ErrOptedOut) && read == 0 && len(queue) == 0 {
			return nil, err
		}
		if err != nil || status != http.StatusOK {
			continue
		}
		read++
		var doc sitemapDoc
		if xml.Unmarshal(body, &doc) != nil {
			continue
		}
		// Job sitemaps of an index first.
		var jobMaps, other []string
		for _, s := range doc.Sitemaps {
			loc := strings.TrimSpace(s.Loc)
			if jobSitemapRe.MatchString(loc) {
				jobMaps = append(jobMaps, loc)
			} else {
				other = append(other, loc)
			}
		}
		queue = append(append(jobMaps, queue...), other...)
		for _, u := range doc.URLs {
			loc := strings.TrimSpace(u.Loc)
			if hostOf(loc) == baseHost && jobURLRe.MatchString(loc) {
				jobURLs = append(jobURLs, loc)
			}
		}
	}
	sort.Strings(jobURLs)
	return jobURLs, nil
}

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
}
