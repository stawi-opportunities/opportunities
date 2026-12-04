// Package crawlpolicy holds the crawl rules that do not come from a site's
// robots.txt: boards whose terms of use forbid automated collection.
package crawlpolicy

import (
	"errors"
	"net/url"
	"strings"
)

// ErrTermsForbidden is a fetch refused because the site's terms forbid
// automated collection.
var ErrTermsForbidden = errors.New("site terms forbid automated collection")

// termsForbiddenBrands are boards whose terms forbid robots and scraping
// without written consent (Jobberman terms clause 22, BrighterMonday
// terms, the LinkedIn User Agreement, Indeed's terms of service), or
// copying and republishing of their content (One Acre Fund's terms of use),
// and the East African boards whose terms clearly forbid crawling or reusing
// their listings (Fuzu, ZoomTanzania, Great Uganda Jobs, Job in Rwanda,
// Ethiojobs, GeezJobs; owner's list, 2026-11-30), and The Ugandan
// Jobline, whose terms say its content "may not be copied or reused
// without permission" (read 2026-12-02), and the health and education
// employers and boards read 2026-12-04: Nord Anglia Education (content
// "may not be copied, reproduced, republished … without our express,
// advance, written consent"), Inspired Education (no reuse or "second or
// subsequent publications" for public or commercial purposes), Mediclinic
// (information for "personal and non-commercial use" only, not to be made
// available to third parties), Teach Away (users shall not "harvest,
// collect" its materials) and Schrole (no "bots, site scraping or screen
// scraping"): every domain of the brand, in every country.
var termsForbiddenBrands = []string{
	"jobberman", "brightermonday", "linkedin", "indeed", "oneacrefund",
	"fuzu", "zoomtanzania", "greatugandajobs", "jobinrwanda", "ethiojobs", "geezjobs",
	"theugandanjobline",
	"nordanglia", "nordangliaeducation", "inspirededu", "mediclinic", "teachaway", "schrole",
}

// TermsForbidden reports whether rawURL (or a bare host) belongs to a board
// whose terms forbid crawling: a host whose registrable name is one of the
// brands (jobberman.com, www.jobberman.com.gh, careers.brightermonday.co.ke,
// brightermonday.co.tz), whatever the country suffix, an Oracle Recruiting
// Cloud career site on the deny list (oracle.go), by host or by host and
// site, or a Greenhouse board on the deny list (greenhouse.go).
func TermsForbidden(rawURL string) bool {
	if oracleSiteForbidden(rawURL) || greenhouseBoardForbidden(rawURL) {
		return true
	}
	host := rawURL
	if strings.Contains(rawURL, "://") {
		u, err := url.Parse(strings.TrimSpace(rawURL))
		if err != nil {
			return false
		}
		host = u.Hostname()
	}
	labels := strings.Split(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), "."), ".")
	for i, l := range labels {
		if !isBrand(l) || i == len(labels)-1 {
			continue
		}
		// What follows the brand must be a public suffix (com, co.ke,
		// com.gh): short labels only, so jobberman.com.evil.test is not
		// the brand.
		suffixOnly := true
		for _, s := range labels[i+1:] {
			if len(s) > 3 {
				suffixOnly = false
				break
			}
		}
		if suffixOnly {
			return true
		}
	}
	return false
}

func isBrand(label string) bool {
	for _, b := range termsForbiddenBrands {
		if label == b {
			return true
		}
	}
	return false
}
