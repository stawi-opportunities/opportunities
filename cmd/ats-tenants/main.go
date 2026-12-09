// ats-tenants discovers boards ("tenants") of multi-tenant ATS platforms
// whose jobs are in Africa and proposes them as sources for review.
//
// No platform publishes a list of its boards, so candidate tokens come from
// the Common Crawl URL index (read politely: one request at a time, paced,
// with backoff on the 5xx the index serves under load). Each new board's
// public job feed is sampled (robots.txt for our user agent is read first;
// a disallowed board is never read) and kept when its jobs are located in
// Africa. Candidates are printed as JSON, East Africa first; with -insert
// they are inserted PAUSED, discovery_review=pending, for an operator to
// approve in the admin "Discovered · pending review" queue.
//
// Usage:
//
//	go run ./cmd/ats-tenants -platform workable,recruitee > candidates.json
//	go run ./cmd/ats-tenants -platform all -max-tenants 100
//	go run ./cmd/ats-tenants -platform greenhouse -format tokens   # tenant list only
//	DATABASE_URL=... go run ./cmd/ats-tenants -platform all -insert
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/pitabwire/frame/v3"
	fconfig "github.com/pitabwire/frame/v3/config"
	"github.com/pitabwire/frame/v3/datastore"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/outbound"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
	"github.com/stawi-opportunities/opportunities/pkg/recipe/stock"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/pkg/sourcediscovery"
)

const userAgent = "opportunities-bot/2.0 (+https://stawicv.com)"

func main() {
	plat := flag.String("platform", "all", "comma-separated platforms, or all: "+strings.Join(platformNames(), ", "))
	pages := flag.Int("pages", 10, "Common Crawl index pages to read per url pattern (each ~15k urls)")
	maxTenants := flag.Int("max-tenants", 200, "boards sampled per platform")
	conc := flag.Int("concurrency", 4, "boards sampled at once")
	hostInterval := flag.Duration("host-interval", 2*time.Second, "minimum spacing of requests to one host")
	ccInterval := flag.Duration("cc-interval", 3*time.Second, "minimum spacing of Common Crawl index requests")
	format := flag.String("format", "candidates", "candidates (JSON with evidence) | tokens (qualifying tenant tokens only)")
	insert := flag.Bool("insert", false, "insert candidates paused for review (needs DATABASE_URL)")
	outPath := flag.String("out", "", "write the JSON output to this file instead of stdout (logs go to stdout)")
	flag.Parse()

	ctx := context.Background()
	log := util.Log(ctx)

	platforms, err := selectPlatforms(*plat)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	if err := stock.LoadDefault(); err != nil {
		log.WithError(err).Warn("stock recipes not loaded; aggregate tenants are not skipped")
	}

	var sink *sourcediscovery.RepoSink
	known := knownFromStock()
	if *insert {
		cfg, cerr := fconfig.FromEnv[fconfig.ConfigurationDefault]()
		if cerr != nil {
			log.WithError(cerr).Fatal("config parse failed")
		}
		var svc *frame.Service
		ctx, svc = frame.NewServiceWithContext(ctx, frame.WithConfig(&cfg), frame.WithDatastore())
		defer svc.Stop(ctx)
		pool := svc.DatastoreManager().GetPool(ctx, datastore.DefaultPoolName)
		if pool == nil {
			log.Fatal("-insert needs DATABASE_URL")
		}
		sources := repository.NewSourceRepository(pool.DB)
		all, lerr := sources.ListAll(ctx)
		if lerr != nil {
			log.WithError(lerr).Fatal("list sources")
		}
		known = sourcediscovery.KnownBoards(all, aggregateRecipes())
		sink = &sourcediscovery.RepoSink{Sources: sources, Recipes: repository.NewRecipeRepository(pool.DB)}
	}

	cc := &sourcediscovery.CCIndex{
		Fetcher:     sourcediscovery.NewHTTPFetcher(outbound.NewClient(3*time.Minute), userAgent),
		MinInterval: *ccInterval,
		MaxPages:    *pages,
	}
	runCfg := sourcediscovery.ATSConfig{
		Index: cc,
		// No redirects: robots.txt is checked on the requested URL only, so
		// a redirect hop would be fetched unchecked (a feed that redirects
		// is no board). The public client refuses private addresses.
		Fetcher:      httpx.NewClientFromDoer(httpx.NewPublicNoRedirectClient(30*time.Second), userAgent).HonourCrawlDelay(),
		Limiter:      httpx.NewHostLimiter(*hostInterval),
		HostInterval: *hostInterval,
		Concurrency:  *conc,
		MaxTenants:   *maxTenants,
		Known:        known,
	}

	var all []sourcediscovery.Candidate
	for _, p := range platforms {
		cands, rep, derr := sourcediscovery.DiscoverATS(ctx, runCfg, p)
		if derr != nil {
			log.WithError(derr).WithField("platform", p.Name).Error("discovery failed")
		}
		b, _ := json.Marshal(rep)
		fmt.Fprintln(os.Stderr, string(b))
		all = append(all, cands...)
	}

	inserted := 0
	if sink != nil {
		for _, c := range all {
			ok, perr := sink.Propose(ctx, c)
			if perr != nil {
				log.WithError(perr).WithField("tenant", c.Tenant).Error("propose failed")
				continue
			}
			if ok {
				inserted++
			}
		}
		fmt.Fprintf(os.Stderr, "inserted %d of %d candidates paused for review\n", inserted, len(all))
	}

	var out any
	switch *format {
	case "tokens":
		toks := make([]string, 0, len(all))
		for _, c := range all {
			toks = append(toks, c.Tenant)
		}
		sort.Strings(toks)
		out = toks
	default:
		rows := make([]candidateRow, 0, len(all))
		now := time.Now().UTC()
		for _, c := range all {
			s := c.Source(now)
			rows = append(rows, candidateRow{
				Platform: c.Platform, Tenant: c.Tenant, Type: string(s.Type), BaseURL: s.BaseURL,
				Name: s.Name, Country: s.Country, Evidence: s.DiscoveryEvidence,
			})
		}
		out = rows
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	if *outPath != "" {
		if werr := os.WriteFile(*outPath, append(b, '\n'), 0o600); werr != nil {
			log.WithError(werr).Fatal("write output")
		}
		return
	}
	fmt.Println(string(b))
}

type candidateRow struct {
	Platform string `json:"platform"`
	Tenant   string `json:"tenant"`
	Type     string `json:"source_type"`
	BaseURL  string `json:"base_url"`
	Name     string `json:"name"`
	Country  string `json:"country,omitempty"`
	Evidence any    `json:"evidence"`
}

func platformNames() []string {
	var n []string
	for _, p := range sourcediscovery.Platforms() {
		n = append(n, p.Name)
	}
	return n
}

func selectPlatforms(spec string) ([]sourcediscovery.Platform, error) {
	if strings.TrimSpace(spec) == "all" {
		return sourcediscovery.Platforms(), nil
	}
	var out []sourcediscovery.Platform
	for _, name := range strings.Split(spec, ",") {
		p, ok := sourcediscovery.PlatformByName(name)
		if !ok {
			return nil, fmt.Errorf("unknown platform %q (known: %s)", name, strings.Join(platformNames(), ", "))
		}
		out = append(out, p)
	}
	return out, nil
}

func aggregateRecipes() map[string]*recipe.Recipe {
	out := map[string]*recipe.Recipe{}
	for _, n := range stock.Names() {
		out[n] = stock.Get(n)
	}
	return out
}

func knownFromStock() func(platform, tenant, baseURL string) bool {
	return sourcediscovery.KnownBoards(nil, aggregateRecipes())
}
