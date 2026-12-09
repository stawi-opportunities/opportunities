// Package sourcedryrun crawls a source for a few pages without storing
// anything, so an operator can see what a crawl would produce (sample
// listings, field completeness, rejections) before activating the source.
//
// It is the server-side counterpart of cmd/recipe-verify's dry crawl, with
// the crawler's safety rules applied to every request:
//
//   - SSRF: the target must be http(s), off the platform blocklist and
//     resolve only to public addresses (pre-flight, for a clear refusal);
//     the HTTP client the caller supplies must also refuse non-public
//     addresses at dial time (httpx.NewPublicClient), which covers
//     redirects and DNS rebinding.
//   - robots.txt: the listing URL is checked before anything else, and every
//     page or API request the crawl makes is checked again; a disallowed URL
//     is never fetched. The robots checker is the crawler's own
//     (sourceverify.RobotsHTTPChecker); this package never bypasses it.
package sourcedryrun

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/connectors"
	"github.com/stawi-opportunities/opportunities/pkg/connectors/httpx"
	"github.com/stawi-opportunities/opportunities/pkg/crawlaccept"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
	"github.com/stawi-opportunities/opportunities/pkg/sourceverify"
)

// Refusal codes.
const (
	RefusedBadURL          = "bad_url"
	RefusedBlockedHost     = "blocked_host"
	RefusedNonPublic       = "non_public_address"
	RefusedRobots          = "robots_disallowed"
	RefusedRobotsUnchecked = "robots_unavailable"
	RefusedPort            = "port_not_allowed"
)

// DefaultPorts are the only ports a dry run connects to (the web's).
var DefaultPorts = []string{"80", "443"}

// Limits of one dry run.
const (
	MaxPages    = 5
	maxSamples  = 10
	hostSpacing = time.Second
)

// ErrRobotsDisallowed is returned for a request robots.txt forbids.
var ErrRobotsDisallowed = errors.New("sourcedryrun: robots.txt disallows this URL")

// RobotsChecker answers whether the crawler may fetch a URL.
type RobotsChecker interface {
	Allowed(ctx context.Context, rawURL, userAgent string) (bool, error)
}

// Resolver resolves a host to its addresses (net.DefaultResolver in
// production; a stub in tests).
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Config wires a Runner.
type Config struct {
	// HTTP must refuse non-public addresses at dial time in production
	// (httpx.NewPublicClient).
	HTTP      httpx.HTTPDoer
	Robots    RobotsChecker
	UserAgent string
	// ReliefWebAppName is set on requests to ReliefWeb's jobs API
	// (httpx.Client.WithReliefWebAppName); unset, they are not sent.
	ReliefWebAppName string
	Kinds            *opportunity.Registry
	// Connectors builds the connector registry over the given client (the
	// robots-gated one), for sources without a recipe.
	Connectors func(*httpx.Client) *connectors.Registry
	// Resolver and IsPublic are the pre-flight address check (defaults:
	// net.DefaultResolver and httpx.IsPublicAddr).
	Resolver Resolver
	IsPublic func(netip.Addr) bool
	// Ports a request may connect to (default DefaultPorts). A URL without
	// a port uses its scheme's (80 or 443).
	Ports []string
}

// Runner runs dry crawls.
type Runner struct{ cfg Config }

// New builds a Runner.
func New(cfg Config) *Runner {
	if cfg.Resolver == nil {
		cfg.Resolver = net.DefaultResolver
	}
	if cfg.IsPublic == nil {
		cfg.IsPublic = httpx.IsPublicAddr
	}
	if len(cfg.Ports) == 0 {
		cfg.Ports = DefaultPorts
	}
	return &Runner{cfg: cfg}
}

// Request is one dry run: the source as it would be crawled, and optionally a
// recipe to use instead of its active one.
type Request struct {
	Source domain.Source
	Recipe *recipe.Recipe
	Pages  int
}

// RobotsDecision is one robots.txt answer.
type RobotsDecision struct {
	URL     string `json:"url"`
	Allowed bool   `json:"allowed"`
	Error   string `json:"error,omitempty"`
}

// Page is what one crawled page produced.
type Page struct {
	Index  int    `json:"index"`
	Status int    `json:"status,omitempty"`
	Items  int    `json:"items"`
	Error  string `json:"error,omitempty"`
}

// Sample is one accepted listing.
type Sample struct {
	Kind          string `json:"kind"`
	Title         string `json:"title"`
	IssuingEntity string `json:"issuing_entity"`
	Country       string `json:"country"`
	Location      string `json:"location"`
	Remote        bool   `json:"remote"`
	PostedAt      string `json:"posted_at,omitempty"`
	Deadline      string `json:"deadline,omitempty"`
	ApplyURL      string `json:"apply_url"`
	Description   string `json:"description"`
}

// Report is the outcome of a dry run.
type Report struct {
	Mode    string `json:"mode"` // recipe | connector
	Refused string `json:"refused,omitempty"`
	Detail  string `json:"detail,omitempty"`
	// Verdict: ok (accepted listings found), no_listings, refused, failed.
	Verdict       string           `json:"verdict"`
	Robots        []RobotsDecision `json:"robots"`
	Pages         []Page           `json:"pages"`
	Found         int              `json:"found"`
	Accepted      int              `json:"accepted"`
	Rejected      int              `json:"rejected"`
	RejectReasons map[string]int   `json:"reject_reasons"`
	// Completeness is, per field, the share of accepted listings carrying it.
	Completeness map[string]float64 `json:"completeness"`
	Truncated    string             `json:"truncated,omitempty"`
	Samples      []Sample           `json:"samples"`
}

func newReport() *Report {
	return &Report{RejectReasons: map[string]int{}, Completeness: map[string]float64{}, Robots: []RobotsDecision{}, Pages: []Page{}, Samples: []Sample{}}
}

// ListingURL is the URL a source's crawl starts from.
func ListingURL(src domain.Source) string {
	if src.ListingPath == "" {
		return src.BaseURL
	}
	return strings.TrimSuffix(src.BaseURL, "/") + "/" + strings.TrimPrefix(src.ListingPath, "/")
}

// Run dry-crawls req. It returns an error only for a caller mistake; every
// crawl outcome (refusals included) is in the report.
func (r *Runner) Run(ctx context.Context, req Request) (*Report, error) {
	if r.cfg.HTTP == nil || r.cfg.Robots == nil {
		return nil, errors.New("sourcedryrun: HTTP client and robots checker are required")
	}
	pages := req.Pages
	if pages <= 0 {
		pages = 1
	}
	pages = min(pages, MaxPages)
	rep := newReport()
	src := req.Source
	listing := ListingURL(src)

	if code, detail := r.preflight(ctx, listing); code != "" {
		rep.Refused, rep.Detail, rep.Verdict = code, detail, "refused"
		return rep, nil
	}
	gate := &robotsGate{robots: r.cfg.Robots, ua: r.cfg.UserAgent, decisions: &rep.Robots, ports: r.cfg.Ports}
	gate.next = gate.followingRedirects(r.cfg.HTTP)
	allowed, err := gate.check(ctx, listing)
	switch {
	case err != nil:
		rep.Refused, rep.Detail, rep.Verdict = RefusedRobotsUnchecked, err.Error(), "refused"
		return rep, nil
	case !allowed:
		rep.Refused, rep.Detail, rep.Verdict = RefusedRobots, "robots.txt disallows "+listing, "refused"
		return rep, nil
	}
	client := httpx.NewClientFromDoer(gate, r.cfg.UserAgent).WithReliefWebAppName(r.cfg.ReliefWebAppName)

	var accepted []domain.ExternalOpportunity
	collect := func(items []domain.ExternalOpportunity) {
		for _, it := range items {
			rep.Found++
			res := crawlaccept.Accept(crawlaccept.Input{Opp: it, Source: &src, Kinds: r.cfg.Kinds})
			switch {
			case res.Rejected != nil:
				rep.Rejected++
				key := res.Rejected.Reason
				if len(res.Rejected.Missing) > 0 {
					key += ": " + strings.Join(res.Rejected.Missing, ",")
				}
				rep.RejectReasons[key]++
			case res.Accepted != nil:
				rep.Accepted++
				accepted = append(accepted, it)
			default:
				rep.Rejected++
				rep.RejectReasons["not accepted"]++
			}
		}
	}

	if req.Recipe != nil {
		rep.Mode = "recipe"
		r.runRecipe(ctx, req.Recipe, client, src, pages, rep, collect)
	} else {
		rep.Mode = "connector"
		if err := r.runConnector(ctx, client, src, pages, rep, collect); err != nil {
			rep.Verdict, rep.Detail = "failed", err.Error()
			return rep, nil
		}
	}
	summarise(rep, accepted)
	return rep, nil
}

// preflight refuses a URL that is malformed, blocklisted or resolves to a
// non-public address.
func (r *Runner) preflight(ctx context.Context, raw string) (code, detail string) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return RefusedBadURL, "the URL must be an absolute http(s) URL"
	}
	if !portAllowed(u, r.cfg.Ports) {
		return RefusedPort, "only ports " + strings.Join(r.cfg.Ports, ", ") + " are allowed"
	}
	if sourceverify.IsBlockedURL(raw) {
		return RefusedBlockedHost, u.Hostname() + " is on the platform blocklist"
	}
	host := u.Hostname()
	if ip, perr := netip.ParseAddr(host); perr == nil {
		if !r.cfg.IsPublic(ip) {
			return RefusedNonPublic, host + " is not a public address"
		}
		return "", ""
	}
	addrs, err := r.cfg.Resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return RefusedBadURL, "cannot resolve " + host
	}
	for _, a := range addrs {
		if !r.cfg.IsPublic(a) {
			return RefusedNonPublic, host + " resolves to a non-public address"
		}
	}
	return "", ""
}

func (r *Runner) runRecipe(ctx context.Context, rec *recipe.Recipe, client *httpx.Client, src domain.Source, pages int, rep *Report, collect func([]domain.ExternalOpportunity)) {
	ex := recipe.NewExecutor(rec, recipe.NewHTTPFetcher(client),
		recipe.WithHostLimiter(recipe.NewHostLimiter(hostSpacing)))
	var st recipe.PageState
	for i := 0; i < pages; i++ {
		items, _, status, next, done, err := ex.Page(ctx, src, st)
		p := Page{Index: i + 1, Status: status, Items: len(items)}
		if err != nil {
			p.Error = err.Error()
		}
		rep.Pages = append(rep.Pages, p)
		collect(items)
		if err != nil || done {
			break
		}
		st = next
	}
	rep.Truncated = ex.Truncation()
}

func (r *Runner) runConnector(ctx context.Context, client *httpx.Client, src domain.Source, pages int, rep *Report, collect func([]domain.ExternalOpportunity)) error {
	if r.cfg.Connectors == nil {
		return errors.New("no recipe and no connector registry")
	}
	conn, ok := r.cfg.Connectors(client).Get(src.Type)
	if !ok {
		return fmt.Errorf("no recipe, and no connector handles type %q: install or generate a recipe first", src.Type)
	}
	iter := conn.Crawl(ctx, src)
	for i := 0; i < pages && iter.Next(ctx); i++ {
		items := iter.Items()
		rep.Pages = append(rep.Pages, Page{Index: i + 1, Items: len(items)})
		collect(items)
	}
	if err := iter.Err(); err != nil {
		rep.Pages = append(rep.Pages, Page{Index: len(rep.Pages) + 1, Error: err.Error()})
	}
	return nil
}

// summarise fills the verdict, completeness and samples.
func summarise(rep *Report, accepted []domain.ExternalOpportunity) {
	switch {
	case rep.Accepted > 0:
		rep.Verdict = "ok"
	case pageFailed(rep):
		rep.Verdict = "failed"
	default:
		rep.Verdict = "no_listings"
	}
	if len(accepted) == 0 {
		return
	}
	n := float64(len(accepted))
	share := func(f func(domain.ExternalOpportunity) bool) float64 {
		c := 0
		for _, a := range accepted {
			if f(a) {
				c++
			}
		}
		return float64(c) / n
	}
	rep.Completeness["title"] = share(func(a domain.ExternalOpportunity) bool { return strings.TrimSpace(a.Title) != "" })
	rep.Completeness["employer"] = share(func(a domain.ExternalOpportunity) bool {
		return a.IssuingEntity != "" && !strings.EqualFold(a.IssuingEntity, "unknown")
	})
	rep.Completeness["apply_url"] = share(func(a domain.ExternalOpportunity) bool { return a.ApplyURL != "" })
	rep.Completeness["country"] = share(func(a domain.ExternalOpportunity) bool { return country(a) != "" })
	rep.Completeness["location"] = share(func(a domain.ExternalOpportunity) bool { return a.LocationText != "" || a.Remote })
	rep.Completeness["posted_at"] = share(func(a domain.ExternalOpportunity) bool { return a.PostedAt != nil })
	rep.Completeness["deadline"] = share(func(a domain.ExternalOpportunity) bool { return a.Deadline != nil })
	rep.Completeness["description"] = share(func(a domain.ExternalOpportunity) bool { return len(a.Description) > 200 })
	for _, a := range accepted {
		if len(rep.Samples) >= maxSamples {
			break
		}
		rep.Samples = append(rep.Samples, toSample(a))
	}
}

func pageFailed(rep *Report) bool {
	for _, p := range rep.Pages {
		if p.Error != "" {
			return true
		}
	}
	return len(rep.Pages) == 0
}

func country(a domain.ExternalOpportunity) string {
	if a.AnchorLocation != nil {
		return a.AnchorLocation.Country
	}
	return ""
}

func toSample(a domain.ExternalOpportunity) Sample {
	s := Sample{
		Kind: a.Kind, Title: a.Title, IssuingEntity: a.IssuingEntity, Country: country(a),
		Location: a.LocationText, Remote: a.Remote, ApplyURL: a.ApplyURL,
		Description: truncate(a.Description, 400),
	}
	if a.PostedAt != nil {
		s.PostedAt = a.PostedAt.UTC().Format(time.RFC3339)
	}
	if a.Deadline != nil {
		s.Deadline = a.Deadline.UTC().Format(time.RFC3339)
	}
	return s
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// SortedReasons lists reject reasons, most frequent first (for display).
func (rep *Report) SortedReasons() []string {
	keys := make([]string, 0, len(rep.RejectReasons))
	for k := range rep.RejectReasons {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return rep.RejectReasons[keys[i]] > rep.RejectReasons[keys[j]] })
	return keys
}

// robotsGate is an httpx.HTTPDoer that asks robots.txt before every request
// and refuses a disallowed one without sending it. It records each answer.
type robotsGate struct {
	next      httpx.HTTPDoer
	robots    RobotsChecker
	ua        string
	decisions *[]RobotsDecision
	// seen caches each URL's answer (the HTTP client retries; a crawl
	// revisits pages). The gate serves one dry run, sequentially.
	seen map[string]bool
	// ports every request and redirect hop must use.
	ports []string
}

// portAllowed reports whether u connects to one of ports (its scheme's
// default when it names none).
func portAllowed(u *url.URL, ports []string) bool {
	p := u.Port()
	if p == "" {
		switch u.Scheme {
		case "http":
			p = "80"
		case "https":
			p = "443"
		}
	}
	return slices.Contains(ports, p)
}

// errPortNotAllowed refuses a request to a port outside the allowed ones.
var errPortNotAllowed = errors.New("sourcedryrun: port not allowed")

// check asks robots.txt once per URL; repeats (retries) reuse the answer.
func (g *robotsGate) check(ctx context.Context, rawURL string) (bool, error) {
	if g.seen == nil {
		g.seen = map[string]bool{}
	}
	if allowed, ok := g.seen[rawURL]; ok {
		return allowed, nil
	}
	ok, err := g.robots.Allowed(ctx, rawURL, g.ua)
	d := RobotsDecision{URL: rawURL, Allowed: ok && err == nil}
	if err != nil {
		d.Error = err.Error()
	}
	if len(*g.decisions) < 50 {
		*g.decisions = append(*g.decisions, d)
	}
	if err == nil {
		g.seen[rawURL] = ok
	}
	return ok, err
}

// StatusRobotsDisallowed is the status of the synthetic response a
// disallowed request gets (451, never retried by httpx.Client). The request
// itself is not sent.
const StatusRobotsDisallowed = http.StatusUnavailableForLegalReasons

// followingRedirects returns doer with robots.txt also asked before every
// redirect hop: a page that redirects to a disallowed URL must not get it
// fetched. The client's own redirect policy (scheme checks, hop limit) still
// runs first. A doer that is not an *http.Client is used as is.
func (g *robotsGate) followingRedirects(doer httpx.HTTPDoer) httpx.HTTPDoer {
	c, ok := doer.(*http.Client)
	if !ok {
		return doer
	}
	clone := *c
	orig := c.CheckRedirect
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if orig != nil {
			if err := orig(req, via); err != nil {
				return err
			}
		} else if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if !portAllowed(req.URL, g.ports) {
			return fmt.Errorf("%w: redirect to %s", errPortNotAllowed, req.URL.Redacted())
		}
		allowed, err := g.check(req.Context(), req.URL.String())
		if err != nil {
			return fmt.Errorf("robots.txt check for %s: %w", req.URL.Redacted(), err)
		}
		if !allowed {
			return fmt.Errorf("%w: redirect to %s", ErrRobotsDisallowed, req.URL.Redacted())
		}
		return nil
	}
	return &clone
}

// Do implements httpx.HTTPDoer.
func (g *robotsGate) Do(req *http.Request) (*http.Response, error) {
	if !portAllowed(req.URL, g.ports) {
		return nil, fmt.Errorf("%w: %s", errPortNotAllowed, req.URL.Redacted())
	}
	ok, err := g.check(req.Context(), req.URL.String())
	if err != nil {
		return nil, fmt.Errorf("robots.txt check for %s: %w", req.URL.Redacted(), err)
	}
	if !ok {
		return &http.Response{
			StatusCode: StatusRobotsDisallowed,
			Status:     fmt.Sprintf("%d robots.txt disallows this URL", StatusRobotsDisallowed),
			Header:     http.Header{"Content-Type": []string{"text/plain"}},
			Body:       io.NopCloser(strings.NewReader(ErrRobotsDisallowed.Error())),
			Request:    req,
		}, nil
	}
	return g.next.Do(req)
}
