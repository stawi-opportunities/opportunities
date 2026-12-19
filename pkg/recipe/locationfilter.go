package recipe

import (
	"context"
	"net/url"
	"strings"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
	"github.com/stawi-opportunities/opportunities/pkg/opening"
)

// LocationFilterAfrica marks a source first crawled for its African jobs: it
// keeps all of those, and its jobs in other countries as the catalogue opens
// to them (pkg/opening, the crawl.worldwide_share setting). Stored recipes
// carry the value, so it keeps its first name.
const LocationFilterAfrica = "africa"

// keepForMarket applies the recipe's location filter to a listing built
// from tenant's board ("" outside multi-tenant recipes).
func (r *Recipe) keepForMarket(ctx context.Context, opp domain.ExternalOpportunity, tenant string) bool {
	if r.List.LocationFilter != LocationFilterAfrica || r.skipsFilter(tenant) {
		return true
	}
	if opening.Opened(ctx, openingKey(opp)) {
		return true
	}
	country := ""
	if opp.AnchorLocation != nil {
		country = opp.AnchorLocation.Country
	}
	// A remote role with no location restriction is open to anyone.
	if opp.Remote && country == "" && strings.TrimSpace(opp.LocationText) == "" {
		return true
	}
	eligible, known := locale.AfricaMatch(opp.LocationText, country)
	if !known && r.keepsUnknown(tenant) {
		return true
	}
	return eligible
}

// openingKey identifies a listing for pkg/opening: its page URL, which is
// what linkKept saw (sitemap mode), else its apply link (API mode).
func openingKey(opp domain.ExternalOpportunity) string {
	if opp.SourceURL != "" {
		return opp.SourceURL
	}
	return opp.ApplyURL
}

func (r *Recipe) keepsUnknown(tenant string) bool {
	for _, t := range r.List.LocationKeepUnknown {
		if t == "*" || (tenant != "" && strings.EqualFold(t, tenant)) {
			return true
		}
	}
	return false
}

// linkKept applies the recipe's sitemap link filter to a job URL: with
// "africa", only a URL whose path names an African place is read, and the
// share of the others the catalogue is open to. An unparseable URL is
// judged on its whole text.
func (r *Recipe) linkKept(ctx context.Context, raw string) bool {
	if r.List.LinkFilter != LocationFilterAfrica || opening.Opened(ctx, raw) {
		return true
	}
	path := raw
	if u, err := url.Parse(raw); err == nil {
		path = u.Path
	}
	if !locale.NamesAfricanPlace(path) {
		return false
	}
	// A slug that also names a place the rules pin outside Africa, and
	// nothing they read as African, is that place: "hotel-chadstone-
	// melbourne-mgallery-collection-chad" is Melbourne, its last word a
	// truncated "Chadstone", not Chad.
	words := strings.NewReplacer("-", " ", "_", " ", "/", " ").Replace(path)
	if c := locale.InferCountry(words); c != "" && !locale.IsAfrican(c) {
		return false
	}
	return true
}

// skipsFilter reports whether tenant's board is exempt from the location
// filter (ListRule.LocationFilterSkip).
func (r *Recipe) skipsFilter(tenant string) bool {
	if tenant == "" {
		return false
	}
	for _, t := range r.List.LocationFilterSkip {
		if strings.EqualFold(t, tenant) {
			return true
		}
	}
	return false
}
