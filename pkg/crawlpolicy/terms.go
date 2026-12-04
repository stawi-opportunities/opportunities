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
// without permission" (read 2026-12-02): every domain of the brand, in
// every country. The aviation, shipping and logistics employers read for
// the sector sources (2026-12-04) whose own career sites' terms forbid it
// follow: Emirates Group (emiratesgroupcareers.com terms: "not to create
// and/or publish your own database that features all or any part of the
// Web Site"), Qatar Airways (careers terms of use: no content "may be ...
// republished ... re-transmitted ... or redistributed without the prior
// written consent of Qatar Airways"), Royal Caribbean Group (digital terms:
// no "robot, spider or other automatic device ... to access the Digital
// Platforms for any purpose, including monitoring or copying"), DSV (legal
// notice: "Any reproduction or distribution of material on the DSV website
// for commercial purposes is prohibited"), FedEx (fedex.com terms: "the use
// of non-authorized scripting technologies to obtain information from
// fedex.com ... is strictly prohibited") and All Cruise Jobs (terms: "You
// may not otherwise copy, display, transmit or distribute any material
// from the site"). The health and education employers and boards read the
// same day follow: Nord Anglia Education (content "may not be copied,
// reproduced, republished … without our express, advance, written
// consent"), Inspired Education (no reuse or "second or subsequent
// publications" for public or commercial purposes), Mediclinic
// (information for "personal and non-commercial use" only, not to be made
// available to third parties), Teach Away (users shall not "harvest,
// collect" its materials) and Schrole (no "bots, site scraping or screen
// scraping").
var termsForbiddenBrands = []string{
	"jobberman", "brightermonday", "linkedin", "indeed", "oneacrefund",
	"fuzu", "zoomtanzania", "greatugandajobs", "jobinrwanda", "ethiojobs", "geezjobs",
	"theugandanjobline",
	"nordanglia", "nordangliaeducation", "inspirededu", "mediclinic", "teachaway", "schrole",
	"emiratesgroupcareers", "qatarairways", "royalcaribbeangroup", "royalcaribbean",
	"dsv", "fedex", "allcruisejobs",
}

// termsForbiddenDomains are registrable domains (and their subdomains)
// whose terms forbid reuse, where the name is too short to be a brand in
// every country: the United Nations (un.org, un.int: UN Careers at
// careers.un.org, whose terms of use grant use "for the User's personal,
// non-commercial use, without any right to resell or redistribute them or
// to compile or create derivative works therefrom", read 2026-12-04). A
// "un" label elsewhere (un.ac.ke, un.edu.co) is not the UN.
var termsForbiddenDomains = []string{"un.org", "un.int"}

// domainForbidden reports whether host is one of termsForbiddenDomains or
// a subdomain of one.
func domainForbidden(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	for _, d := range termsForbiddenDomains {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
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
	if domainForbidden(host) {
		return true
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
