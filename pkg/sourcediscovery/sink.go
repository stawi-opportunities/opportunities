package sourcediscovery

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/recipe"
	"github.com/stawi-opportunities/opportunities/pkg/telemetry"
)

// SourceInserter inserts a source unless its (type, base_url) exists.
// *repository.SourceRepository satisfies it.
type SourceInserter interface {
	InsertIfAbsent(ctx context.Context, s *domain.Source) (bool, error)
	// HardDelete removes a proposal whose recipe could not be installed, so
	// a later run proposes it again whole.
	HardDelete(ctx context.Context, id string) error
}

// RecipeActivator installs a recipe on a source.
// *repository.RecipeRepository satisfies it.
type RecipeActivator interface {
	Activate(ctx context.Context, sourceID string, rec *recipe.Recipe, passRate float64, model string, validationReport any) error
}

// RepoSink inserts candidates as paused sources pending review, with the
// board recipe when the candidate has one. A source that already exists is
// never touched (an operator's decision on it stands).
type RepoSink struct {
	Sources SourceInserter
	Recipes RecipeActivator
	Now     func() time.Time
}

// Propose inserts c, reporting whether it was new.
func (s RepoSink) Propose(ctx context.Context, c Candidate) (bool, error) {
	now := time.Now().UTC()
	if s.Now != nil {
		now = s.Now()
	}
	src := c.Source(now)
	inserted, err := s.Sources.InsertIfAbsent(ctx, src)
	if err != nil {
		return false, fmt.Errorf("propose %s: %w", src.BaseURL, err)
	}
	if !inserted {
		return false, nil
	}
	if c.Proposal.Recipe != nil && s.Recipes != nil {
		if err := s.Recipes.Activate(ctx, src.ID, c.Proposal.Recipe, 1.0, "discovery:"+c.Platform, map[string]any{
			"source": "discovery", "platform": c.Platform, "tenant": c.Tenant,
		}); err != nil {
			// A proposal without its recipe would crawl nothing once
			// approved, and KnownBoards would never let a later run retry
			// it: take the row back out.
			if derr := s.Sources.HardDelete(ctx, src.ID); derr != nil {
				return false, fmt.Errorf("propose %s: recipe: %w (removing the source: %w)", src.BaseURL, err, derr)
			}
			return false, fmt.Errorf("propose %s: recipe: %w", src.BaseURL, err)
		}
	}
	telemetry.RecordDiscoveryProposed(src.DiscoveredBy)
	util.Log(ctx).WithField("source_id", src.ID).WithField("base_url", src.BaseURL).
		WithField("discovered_by", src.DiscoveredBy).WithField("african_jobs", c.Sample.African).
		Info("source discovery: proposed a source for review")
	return true, nil
}

// KnownBoards reports boards discovery must not propose again: every
// existing source (by base URL, whatever its status, so a rejected or
// stopped proposal stays out) and every tenant an aggregate recipe already
// crawls (greenhouse-africa, ashby-africa).
func KnownBoards(sources []*domain.Source, aggregates map[string]*recipe.Recipe) func(platform, tenant, baseURL string) bool {
	bases := map[string]bool{}
	tenants := map[string]bool{}
	platforms := Platforms()
	for _, s := range sources {
		if s == nil {
			continue
		}
		bases[normBase(s.BaseURL)] = true
		// The same board is reachable under several URLs
		// (boards.greenhouse.io/acme, job-boards.greenhouse.io/acme, the
		// API endpoint a proposal stores): match it by board identity too.
		for _, key := range boardKeys(platforms, s.BaseURL) {
			tenants[key] = true
		}
	}
	for _, rec := range aggregates {
		if rec == nil || len(rec.List.Tenants) == 0 {
			continue
		}
		plat := platformOfEndpoint(rec.List.Endpoint)
		if plat == "" {
			continue
		}
		for _, t := range rec.List.Tenants {
			tenants[plat+"/"+strings.ToLower(t)] = true
		}
	}
	return func(platform, tenant, baseURL string) bool {
		return tenants[platform+"/"+strings.ToLower(tenant)] || (baseURL != "" && bases[normBase(baseURL)])
	}
}

// probeTenant is a token no real board uses, put through a platform's
// Propose to learn the shape of the base URLs it stores.
const probeTenant = "zzdiscoveryprobe"

// boardKeys are the platform/tenant identities a source's base URL names:
// either the base URL a platform's proposal stores (its shape learned from
// a probe tenant) or a board URL on one of the platform's hosts.
func boardKeys(platforms []Platform, base string) []string {
	nb := normBase(base)
	u, err := url.Parse(strings.TrimSpace(base))
	var keys []string
	for _, p := range platforms {
		if p.Propose != nil {
			if prop, perr := p.Propose(probeTenant); perr == nil {
				pb := normBase(prop.BaseURL)
				if prefix, suffix, ok := strings.Cut(pb, probeTenant); ok &&
					len(nb) > len(prefix)+len(suffix) && strings.HasPrefix(nb, prefix) && strings.HasSuffix(nb, suffix) {
					if t := nb[len(prefix) : len(nb)-len(suffix)]; tokenRe.MatchString(t) {
						keys = append(keys, p.Name+"/"+t)
					}
				}
			}
		}
		if err == nil && u.Host != "" && onPlatformHost(p.CCPatterns, u.Hostname()) {
			if t := p.Tenant(u); t != "" {
				keys = append(keys, p.Name+"/"+strings.ToLower(t))
			}
		}
	}
	return keys
}

// onPlatformHost reports whether host is one of a platform's board hosts
// ("boards.greenhouse.io/*" or "*.breezy.hr").
func onPlatformHost(patterns []string, host string) bool {
	host = strings.ToLower(host)
	for _, pat := range patterns {
		if suffix, ok := strings.CutPrefix(pat, "*."); ok {
			if strings.HasSuffix(host, "."+suffix) {
				return true
			}
			continue
		}
		h, _, _ := strings.Cut(pat, "/")
		if host == h || strings.TrimPrefix(host, "www.") == strings.TrimPrefix(h, "www.") {
			return true
		}
	}
	return false
}

func normBase(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return strings.ToLower(strings.TrimRight(raw, "/"))
	}
	return strings.ToLower(strings.TrimPrefix(u.Host, "www.")) + strings.TrimRight(u.EscapedPath(), "/")
}

// platformOfEndpoint names the platform of an aggregate recipe's endpoint.
func platformOfEndpoint(endpoint string) string {
	u, err := url.Parse(strings.ReplaceAll(endpoint, "{tenant}", "t"))
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	switch {
	case host == "boards-api.greenhouse.io":
		return "greenhouse"
	case host == "api.lever.co":
		return "lever"
	case host == "api.ashbyhq.com":
		return "ashby"
	case host == "apply.workable.com":
		return "workable"
	case strings.HasSuffix(host, ".recruitee.com"):
		return "recruitee"
	case strings.HasSuffix(host, "careers-page.com"):
		return "manatal"
	}
	return ""
}
