package crawlpolicy

import (
	"net/url"
	"strings"
	"sync"

	"github.com/stawi-opportunities/opportunities/pkg/attribution"
)

// SourceTermsAttr is the opportunity attribute naming the terms the
// listing's source attaches to reusing it, stamped at ingest from the
// source's own base URL (crawlaccept). The catalogue, the sitemap feed,
// JobPosting markup and destination enrichment read it, so none of them
// depends on where the listing's apply URL happens to point.
const SourceTermsAttr = "source_terms"

const (
	// SourceTermsNoRedistribution: the source's terms forbid passing its
	// listings on to other boards and search engines, "including through
	// feeds or JobPosting structured data" (Himalayas' API terms). Its
	// listings are shown and link back, but carry no JobPosting JSON-LD and
	// stay out of the sitemap. It implies SourceTermsLinkBack.
	SourceTermsNoRedistribution = "no_redistribution"
	// SourceTermsLinkBack: the source's terms require every listing to link
	// back to it (the sources in pkg/attribution's credit list: RemoteOK,
	// Jobicy): the apply URL stays the source's own.
	SourceTermsLinkBack = "link_back"
)

// noRedistributionSourceHosts are the sources whose terms forbid
// redistribution, by the host of their base URL (subdomains included).
var noRedistributionSourceHosts = []string{"himalayas.app"}

// linkBackSourceHosts are the hosts of the sources whose terms require a
// credit and link back: the source-credit list (pkg/attribution,
// credits.json), so the credit shown on the listing page and the apply URL
// kept for it can never disagree. A credit list that fails to load (it is
// embedded and tested) leaves none.
var linkBackSourceHosts = sync.OnceValue(func() []string {
	credits, err := attribution.Credits()
	if err != nil {
		return nil
	}
	var hosts []string
	for _, c := range credits {
		for _, h := range c.Hosts {
			if h = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(h)), "."); h != "" {
				hosts = append(hosts, h)
			}
		}
	}
	return hosts
})

// SourceTerms returns the reuse terms of the source with base URL
// sourceURL (a URL or a bare host): SourceTermsNoRedistribution,
// SourceTermsLinkBack or "".
func SourceTerms(sourceURL string) string {
	host := hostOf(sourceURL)
	switch {
	case host == "":
		return ""
	case hostIn(host, noRedistributionSourceHosts):
		return SourceTermsNoRedistribution
	case hostIn(host, linkBackSourceHosts()):
		return SourceTermsLinkBack
	default:
		return ""
	}
}

// NoRedistributionSourceHosts returns a copy of the hosts of the sources
// whose terms forbid redistribution.
func NoRedistributionSourceHosts() []string {
	return append([]string(nil), noRedistributionSourceHosts...)
}

// RestrictedSourceHosts returns the hosts of every source with reuse terms
// (no redistribution or link-back).
func RestrictedSourceHosts() []string {
	return append(NoRedistributionSourceHosts(), linkBackSourceHosts()...)
}

// ListingTerms returns a listing's source terms from its attributes.
func ListingTerms(attrs map[string]any) string {
	v, _ := attrs[SourceTermsAttr].(string)
	return v
}

// RedistributionForbidden reports whether a listing may not be passed on
// through feeds or structured data: its source stamped
// SourceTermsNoRedistribution, or (rows ingested before the stamp) its
// apply URL is on such a source.
func RedistributionForbidden(attrs map[string]any, applyURL string) bool {
	if ListingTerms(attrs) == SourceTermsNoRedistribution {
		return true
	}
	h := hostOf(applyURL)
	return h != "" && hostIn(h, noRedistributionSourceHosts)
}

func hostOf(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
}

func hostIn(host string, domains []string) bool {
	for _, d := range domains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}
