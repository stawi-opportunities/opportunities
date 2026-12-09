package main

import (
	"context"
	"time"

	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/crawler/config"
	"github.com/stawi-opportunities/opportunities/apps/crawler/service"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlpolicy"
	"github.com/stawi-opportunities/opportunities/pkg/outbound"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/sourcediscovery"
)

// ccIndexTimeout bounds one Common Crawl index request: the index answers
// a loaded domain query in a minute or two, or times out at its gateway.
const ccIndexTimeout = 3 * time.Minute

// newSourceDiscovery builds the scheduled source-discovery runner.
func newSourceDiscovery(ctx context.Context, svc *frame.Service, cfg config.CrawlerConfig,
	sources *repository.SourceRepository, recipes *repository.RecipeRepository, optOuts crawlpolicy.OptOuts,
) *service.SourceDiscovery {
	// The index paces and retries itself, so its client does neither.
	index := &sourcediscovery.CCIndex{
		Fetcher: sourcediscovery.NewHTTPFetcher(
			svc.HTTPClientManager().Client(ctx, outbound.Options(ccIndexTimeout)...), cfg.UserAgent),
		MinInterval: cfg.SourceDiscoveryCCInterval,
	}
	// Board feeds and career sites are third-party hosts from the index:
	// the public-only client (no private addresses), the opt-out list and
	// robots.txt Crawl-delay before every request. No redirects are
	// followed: the opt-out list is checked on the requested URL, so a
	// redirect hop would be fetched unchecked.
	fetcher := httpx.NewClientFromDoer(
		httpx.NewPublicNoRedirectClient(time.Duration(cfg.HTTPTimeoutSec)*time.Second), cfg.UserAgent).
		HonourCrawlDelay().WithOptOuts(optOuts)
	limiter := httpx.NewHostLimiter(cfg.SourceDiscoveryHostInterval)

	employers, err := sourcediscovery.LoadEmployers(cfg.SourceDiscoveryEmployers)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("source discovery: curated employers not loaded")
	}

	run := func(runCtx context.Context) (sourcediscovery.RunReport, error) {
		return sourcediscovery.Run(runCtx, sourcediscovery.RunConfig{
			Index: index,
			Sink:  sourcediscovery.RepoSink{Sources: sources, Recipes: recipes},
			Known: func(c context.Context) (func(platform, tenant, baseURL string) bool, error) {
				all, err := sources.ListAll(c)
				if err != nil {
					return nil, err
				}
				aggregates := map[string]*recipe.Recipe{}
				for _, n := range stock.Names() {
					aggregates[n] = stock.Get(n)
				}
				return sourcediscovery.KnownBoards(all, aggregates), nil
			},
			ATS: sourcediscovery.ATSConfig{
				Fetcher: fetcher, Limiter: limiter, HostInterval: cfg.SourceDiscoveryHostInterval,
				MaxTenants: cfg.SourceDiscoveryMaxTenants, OptOuts: optOuts,
			},
			Sites: sourcediscovery.SiteConfig{
				Fetcher: fetcher, Limiter: limiter, HostInterval: cfg.SourceDiscoveryHostInterval,
				MaxSites: cfg.SourceDiscoveryMaxSites, OptOuts: optOuts,
			},
			PlatformsPerRun:      cfg.SourceDiscoveryPlatformsPerRun,
			EastAfricaTLDsPerRun: cfg.SourceDiscoveryEATLDsPerRun,
			OtherTLDsPerRun:      cfg.SourceDiscoveryOtherTLDsPerRun,
			Employers:            employers,
		})
	}
	return service.NewSourceDiscovery(cfg.SourceDiscoveryEnabled, run)
}
