package sourcediscovery

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"sort"
	"sync"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Candidate is a source discovery proposes for review.
type Candidate struct {
	Method   string // "ats" or "sitemap_jsonld"
	Platform string
	Tenant   string
	FoundVia string
	Proposal Proposal
	Sample   Sample
}

// DiscoveredBy is the sources.discovered_by value of the candidate.
func (c Candidate) DiscoveredBy() string {
	if c.Method == MethodATS {
		return MethodATS + ":" + c.Platform
	}
	return c.Method
}

// Discovery methods.
const (
	MethodATS     = "ats"
	MethodSitemap = "sitemap_jsonld"
)

// country is the country most of the candidate's located jobs are in.
func (c Candidate) country() string {
	if cs := c.Sample.SortedCountries(); len(cs) > 0 {
		return cs[0]
	}
	return ""
}

// Source is the paused source row the candidate becomes, pending review.
func (c Candidate) Source(now time.Time) *domain.Source {
	return &domain.Source{
		Type:                     c.Proposal.Type,
		Name:                     c.Proposal.Name,
		BaseURL:                  c.Proposal.BaseURL,
		ListingPath:              c.Proposal.ListingPath,
		Country:                  c.Sample.OnlyCountry(),
		Language:                 "en",
		Status:                   domain.SourcePaused,
		Priority:                 domain.PriorityNormal,
		CrawlIntervalSec:         12 * 3600,
		HealthScore:              1.0,
		Config:                   "{}",
		NextCrawlAt:              now,
		Kinds:                    []string{"job"},
		RequiredAttributesByKind: map[string][]string{},
		DiscoveredBy:             c.DiscoveredBy(),
		DiscoveryReview:          domain.DiscoveryReviewPending,
		DiscoveryEvidence: &domain.DiscoveryEvidence{
			Method:       c.Method,
			Platform:     c.Platform,
			Tenant:       c.Tenant,
			FoundVia:     c.FoundVia,
			SampledJobs:  c.Sample.Jobs,
			LocatedJobs:  c.Sample.Located,
			Countries:    c.Sample.Countries,
			SampleTitles: c.Sample.Titles,
			SampleURLs:   c.Sample.URLs,
			DiscoveredAt: now.UTC(),
		},
	}
}

// ATSConfig tunes an ATS discovery run.
type ATSConfig struct {
	// Index lists board URLs.
	Index URLSource
	// Fetcher samples boards: the crawler's client (honest User-Agent, the
	// opt-out list, robots.txt Crawl-delay).
	Fetcher Fetcher
	// OptOuts is the owner-managed opt-out list (nil checks nothing): a
	// board on it is not sampled or proposed.
	OptOuts crawlpolicy.OptOuts
	// Limiter spaces requests to one host (HostInterval apart); boards of a
	// path-tenant platform share a host, so this is the platform's pace.
	Limiter      *httpx.HostLimiter
	HostInterval time.Duration
	// Concurrency is how many boards are sampled at once (default 4).
	Concurrency int
	// MaxTenants caps the boards sampled per platform per run (default 200).
	MaxTenants int
	// Known reports a board already crawled or already proposed (by its
	// platform and tenant, or the base URL of the source it would become),
	// which is not sampled again.
	Known func(platform, tenant, baseURL string) bool
	// MinLocatedJobs and MinShare qualify a board by the jobs that name a
	// country (defaults 1 and 0.5). MinShare applies only to platforms whose
	// engine is not location-filtered.
	MinLocatedJobs int
	MinShare       float64
	// Rewrite maps every sample URL before it is read (tests); identity
	// when nil.
	Rewrite func(string) string
}

// URLSource lists URLs matching a Common Crawl url pattern (CCIndex).
type URLSource interface {
	URLs(ctx context.Context, pattern string) ([]string, error)
	IndexID(ctx context.Context) (string, error)
}

// PlatformReport counts what one platform's discovery did.
type PlatformReport struct {
	Platform   string `json:"platform"`
	IndexURLs  int    `json:"index_urls"`
	Tenants    int    `json:"tenants"`
	Known      int    `json:"known"`
	Sampled    int    `json:"sampled"`
	NoBoard    int    `json:"no_board"`
	Blocked    int    `json:"blocked"`
	Failed     int    `json:"failed"`
	Qualified  int    `json:"qualified"`
	IndexError string `json:"index_error,omitempty"`
}

func (c *ATSConfig) defaults() {
	if c.Concurrency <= 0 {
		c.Concurrency = 4
	}
	if c.MaxTenants <= 0 {
		c.MaxTenants = 200
	}
	if c.MinLocatedJobs <= 0 {
		c.MinLocatedJobs = 1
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

// DiscoverATS finds the boards of one platform in the index, samples each
// new one and returns those whose jobs name their country, spread over the countries.
func DiscoverATS(ctx context.Context, cfg ATSConfig, p Platform) ([]Candidate, PlatformReport, error) {
	cfg.defaults()
	rep := PlatformReport{Platform: p.Name}
	log := util.Log(ctx).WithField("platform", p.Name)

	indexID, err := cfg.Index.IndexID(ctx)
	if err != nil {
		return nil, rep, fmt.Errorf("ats discovery %s: %w", p.Name, err)
	}
	tenants := map[string]struct{}{}
	for _, pat := range p.CCPatterns {
		urls, err := cfg.Index.URLs(ctx, pat)
		if ctx.Err() != nil {
			return nil, rep, ctx.Err()
		}
		if err != nil {
			// Keep what the index served; the next run reads again.
			rep.IndexError = err.Error()
			log.WithError(err).WithField("pattern", pat).Warn("ats discovery: index scan incomplete")
		}
		rep.IndexURLs += len(urls)
		for _, raw := range urls {
			u, perr := url.Parse(raw)
			if perr != nil {
				continue
			}
			if t := p.Tenant(u); t != "" {
				tenants[t] = struct{}{}
			}
		}
	}
	rep.Tenants = len(tenants)

	var todo []string
	for t := range tenants {
		base := ""
		if prop, err := p.Propose(t); err == nil {
			base = prop.BaseURL
		}
		if cfg.Known(p.Name, t, base) {
			rep.Known++
			continue
		}
		todo = append(todo, t)
	}
	// A run samples at most MaxTenants boards, picked at random so that
	// successive runs cover the whole index.
	sort.Strings(todo)
	if len(todo) > cfg.MaxTenants {
		rand.Shuffle(len(todo), func(i, j int) { todo[i], todo[j] = todo[j], todo[i] })
		todo = todo[:cfg.MaxTenants]
	}

	var (
		mu  sync.Mutex
		out []Candidate
		wg  sync.WaitGroup
		sem = make(chan struct{}, cfg.Concurrency)
	)
	for _, t := range todo {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(tenant string) {
			defer wg.Done()
			defer func() { <-sem }()
			c, outcome := sampleTenant(ctx, cfg, p, tenant, "commoncrawl:"+indexID)
			recordSampled(p.Name, outcome)
			mu.Lock()
			defer mu.Unlock()
			switch outcome {
			case outcomeNoBoard:
				rep.NoBoard++
			case outcomeBlocked:
				rep.Blocked++
			case outcomeFailed:
				rep.Failed++
			case outcomeQualified:
				out = append(out, c)
				rep.Qualified++
			}
			if outcome == outcomeQualified || outcome == outcomeNoCountry {
				rep.Sampled++ // the board's feed was read
			}
		}(t)
	}
	wg.Wait()
	spreadCountries(out)
	return out, rep, ctx.Err()
}

// Sampling outcomes, also the metric label.
const (
	outcomeQualified = "qualified"
	outcomeNoCountry = "no_country"
	outcomeNoBoard   = "no_board"
	outcomeBlocked   = "blocked"
	outcomeFailed    = "failed"
)

func sampleTenant(ctx context.Context, cfg ATSConfig, p Platform, tenant, foundVia string) (Candidate, string) {
	log := util.Log(ctx).WithField("platform", p.Name).WithField("tenant", tenant)
	sampleURL := p.SampleURL(tenant)
	if crawlpolicy.CheckOptOut(ctx, cfg.OptOuts, sampleURL) != nil {
		return Candidate{}, outcomeBlocked
	}
	read := cfg.Rewrite(sampleURL)
	if cfg.Limiter != nil {
		if err := cfg.Limiter.Wait(ctx, read, cfg.HostInterval); err != nil {
			return Candidate{}, outcomeFailed
		}
		ctx = httpx.WithHostLimit(ctx, cfg.Limiter, cfg.HostInterval)
	}
	jobs, err := p.Sample(ctx, cfg.Fetcher, cfg.Rewrite, tenant)
	switch {
	case errors.Is(err, crawlpolicy.ErrOptedOut):
		log.Debug("ats discovery: the board is on the opt-out list")
		return Candidate{}, outcomeBlocked
	case errors.Is(err, ErrNoBoard):
		return Candidate{}, outcomeNoBoard
	case err != nil:
		log.WithError(err).Warn("ats discovery: sample failed")
		return Candidate{}, outcomeFailed
	}
	s := Summarize(jobs)
	if s.Located < cfg.MinLocatedJobs || (!p.Filtered && s.Share() < cfg.MinShare) {
		return Candidate{}, outcomeNoCountry
	}
	prop, err := p.Propose(tenant)
	if err != nil {
		log.WithError(err).Warn("ats discovery: cannot build the source")
		return Candidate{}, outcomeFailed
	}
	if crawlpolicy.CheckOptOut(ctx, cfg.OptOuts, prop.BaseURL) != nil {
		return Candidate{}, outcomeBlocked
	}
	return Candidate{
		Method: MethodATS, Platform: p.Name, Tenant: tenant, FoundVia: foundVia,
		Proposal: prop, Sample: s,
	}, outcomeQualified
}
