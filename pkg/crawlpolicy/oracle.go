package crawlpolicy

import (
	"net/url"
	"path"
	"regexp"
	"strings"
)

// OracleSite is an Oracle Recruiting Cloud career site whose employer's
// terms forbid automated collection or commercial reuse of its content.
// Site empty: every site on Host (the host is that employer's own Oracle
// pod). Site set: only that site, because the host also serves other
// employers' sites.
type OracleSite struct {
	Host     string
	Site     string
	Employer string
	// Terms quotes the clause and where it was read (2026-11-30).
	Terms string
}

// oracleSitesForbidden is the deny list. Each host was checked live: its
// recruitingCESites resource lists the sites the pod serves (2026-11-30).
var oracleSitesForbidden = []OracleSite{
	{Host: "fa-evlj-saasfaprod1.fa.ocs.oraclecloud.com", Employer: "IOM",
		Terms: `iom.int/terms-conditions: "personal and non-commercial use only … any other use including extraction … require the explicit prior written permission of IOM"`},
	{Host: "hcri.fa.em2.oraclecloud.com", Employer: "Save the Children International",
		Terms: `savethechildren.net/terms-and-conditions: copying or republishing only for "non-commercial, personal or educational use"`},
	{Host: "fa-etyi-saasfaprod1.fa.ocs.oraclecloud.com", Employer: "Mr Price Group",
		Terms: `mrpricegroup.com/terms-and-conditions 3.7.1: "any non-personal or commercial use of any robot, spider … without the prior written authority of Mr Price"`},
	{Host: "fa-emqf-saasfaprod1.fa.ocs.oraclecloud.com", Employer: "Ecobank",
		Terms: `Ecobank terms: "prohibited to reproduce, represent, commercially distribute or otherwise exploit any of the contents of the site"`},
	// Hilton's own pod (its recruitingCESites lists only Hilton sites,
	// 2026-12-02); jobs.hilton.com fronts CX_1.
	{Host: "efet.fa.us2.oraclecloud.com", Employer: "Hilton",
		Terms: `hilton.com/en/p/site-usage-agreement/ (read 2026-12-02): "No material from the Site or any Internet site owned, operated, licensed, or controlled by us … may be copied, “scraped,” reproduced, republished" and "You will not use any robot, spider … to monitor or copy the Site"`},
	// Marriott's own pod; careers.marriott.com fronts CX.
	{Host: "ejwl.fa.us2.oraclecloud.com", Employer: "Marriott International",
		Terms: `marriott.com/about/terms-of-use.mi (owner's review, 2026-12-02; the page answers 403 to the bot): no robot, spider or other automatic device to access or copy the site, other than standard search engines`},
	// DP World's own pod (its recruitingCESites lists only DP World sites:
	// CX, CX_1, CX_1001, CX_7001, CX_8001, CX_9001; 2026-12-04);
	// dpworld.com/en/careers/vacancies fronts CX_1.
	{Host: "ehpv.fa.em2.oraclecloud.com", Employer: "DP World",
		Terms: `dpworld.com/en/terms-conditions (read 2026-12-04): "You must not use any part of the content on Our Website for commercial purposes without obtaining a licence to do so from us or our licensors"`},
	// Barrick's own pod (its recruitingCESites lists only Barrick sites,
	// CX_5 and CX_1001, 2026-12-04); jobs.barrick.com fronts CX_5.
	{Host: "ehkn.fa.ca2.oraclecloud.com", Employer: "Barrick Mining Corporation",
		Terms: `barrick.com/English/legal/default.aspx (read 2026-12-04): "Except for non-commercial, personal or educational purposes … materials may not be copied, reproduced, modified, uploaded, posted, transmitted, or distributed in any way without Barrick’s prior written approval"`},
	// Orascom Construction's own pod (CX_1 and the private CX_1001,
	// 2026-12-04); linked from orascom.com.
	{Host: "fa-esco-saasfaprod1.fa.ocs.oraclecloud.com", Employer: "Orascom Construction",
		Terms: `orascom.com/terms/ (read 2026-12-04): "may not be published, distributed, modified, transmitted, reused, reposted or used for public, commercial or financial purposes without Orascom Construction’s prior written permission"`},
	// estm also serves WMO (CX_5001), IARC (CX_10001) and ICAO (CX_3001),
	// whose terms were not reviewed: deny by site.
	{Host: "estm.fa.em2.oraclecloud.com", Site: "CX_1", Employer: "UNDP",
		Terms: `undp.org/copyright-terms-use: "personal, non-commercial use … without any right to resell or redistribute them or to compile or create derivative works"`},
	{Host: "estm.fa.em2.oraclecloud.com", Site: "CX_1001", Employer: "UN Women",
		Terms: `unwomen.org/en/terms-of-use: "personal, non-commercial use, without any right to resell or redistribute them"`},
	{Host: "estm.fa.em2.oraclecloud.com", Site: "CX_2003", Employer: "UNFPA",
		Terms: `unfpa.org/terms-use: "personal, non-commercial use … without any right to resell, redistribute, compile or create derivative works"`},
	// The PureHealth group's pod also serves SSMC, Salma and the PHG
	// companies (recruitingCESites, 2026-12-04): deny SEHA's site only.
	{Host: "fa-eutv-saasfaprod1.fa.ocs.oraclecloud.com", Site: "CX_1", Employer: "SEHA (Abu Dhabi Health Services)",
		Terms: `seha.ae/terms-conditions (read 2026-12-04): "Unauthorized reproduction of the content of the website /mobile application in any form (partial or full) is not permitted without obtaining our written permission"`},
}

// ForbiddenOracleSites returns a copy of the deny list.
func ForbiddenOracleSites() []OracleSite {
	return append([]OracleSite(nil), oracleSitesForbidden...)
}

var (
	// siteTokenRe is a well-formed site number. A token with anything else
	// in it (trailing junk, an embedded quote) is refused rather than read.
	siteTokenRe = regexp.MustCompile(`^[A-Za-z0-9_]+$`)
	// recruitingRe is a Candidate Experience REST resource: its name, then
	// any child path below it.
	recruitingRe = regexp.MustCompile(`(?i)^/hcmRestApi/resources/[^/]+/(recruitingCE[^/]*)(/.*)?$`)
	escapeRe     = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)
)

// siteFreeCollection is the one Candidate Experience resource that carries
// no job content and names no site: the pod's list of sites, as the
// collection itself. Its children, and every other resource, must name a
// site.
const siteFreeCollection = "recruitingcesites"

// decodeLoose percent-decodes every valid escape, twice (a double-encoded
// URL), and leaves invalid ones as they are, so one malformed escape cannot
// hide the rest of the URL from the matcher.
func decodeLoose(s string) string {
	for range 2 {
		s = escapeRe.ReplaceAllStringFunc(s, func(e string) string {
			if d, err := url.PathUnescape(e); err == nil {
				return d
			}
			return e
		})
	}
	return s
}

// siteRef is what a URL says about the career site it reads.
type siteRef struct {
	sites []string // the site numbers it names, normalised
	// malformed: it names a site that is not a well-formed site number.
	malformed bool
	// needsSite: a job-content REST resource, which must name its site.
	needsSite bool
	// unsitedFinder: a finder parameter that names no site. On a resource
	// that needs one, every finder must name an allowed site.
	unsitedFinder bool
}

// readSiteRef reads the sites a URL names. The path is decoded and cleaned
// first ("//" collapsed, "." and ".." resolved), as the server would. A
// Candidate Experience REST resource names its site only in its finder
// parameter; a career-site page in its path (/sites/{site}).
func readSiteRef(u *url.URL) siteRef {
	var ref siteRef
	p := decodeLoose(u.EscapedPath())
	p = path.Clean("/" + p) // Clean also collapses repeated slashes
	if m := recruitingRe.FindStringSubmatch(p); m != nil {
		ref.needsSite = !strings.EqualFold(m[1], siteFreeCollection) || m[2] != ""
		for _, part := range strings.Split(u.RawQuery, "&") {
			k, v, _ := strings.Cut(part, "=")
			if !strings.EqualFold(strings.TrimSpace(decodeLoose(k)), "finder") {
				continue
			}
			ref.addFinder(decodeLoose(v))
		}
		return ref
	}
	segs := strings.Split(p, "/")
	for i := 0; i+1 < len(segs); i++ {
		if strings.EqualFold(segs[i], "sites") {
			tok, _, _ := strings.Cut(segs[i+1], ";") // a path parameter may follow
			ref.add(tok)
		}
	}
	return ref
}

// addFinder reads siteNumber from a finder ("findReqs;siteNumber=CX_1,limit=5").
func (r *siteRef) addFinder(finder string) {
	named := false
	if _, params, ok := strings.Cut(finder, ";"); ok {
		for _, kv := range strings.Split(params, ",") {
			k, v, _ := strings.Cut(kv, "=")
			if strings.EqualFold(strings.TrimSpace(k), "siteNumber") {
				named = true
				r.add(strings.Trim(strings.TrimSpace(v), `"'`))
			}
		}
	}
	if !named {
		r.unsitedFinder = true
	}
}

func (r *siteRef) add(tok string) {
	tok = strings.TrimSpace(tok)
	if !siteTokenRe.MatchString(tok) {
		r.malformed = true
		return
	}
	r.sites = append(r.sites, tok)
}

// Matches reports whether rawURL is on this career site. A bare host (no
// scheme) matches only a whole-host entry, since it names no site. On a host
// denied by site, a URL is matched too when it names a malformed site (a
// variant of a denied one could hide behind it), or is a job-content REST
// call that names no site or has a finder naming none (it could read any
// site on the host).
func (s OracleSite) Matches(rawURL string) bool {
	host := rawURL
	var u *url.URL
	if strings.Contains(rawURL, "://") {
		var err error
		if u, err = url.Parse(strings.TrimSpace(rawURL)); err != nil {
			return false
		}
		host = u.Hostname()
	}
	if !strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(host), "."), s.Host) {
		return false
	}
	if s.Site == "" {
		return true
	}
	if u == nil {
		return false
	}
	ref := readSiteRef(u)
	if ref.malformed || (ref.needsSite && (len(ref.sites) == 0 || ref.unsitedFinder)) {
		return true
	}
	for _, site := range ref.sites {
		if strings.EqualFold(site, s.Site) {
			return true
		}
	}
	return false
}

// oracleSiteForbidden reports whether rawURL is on a denied career site.
func oracleSiteForbidden(rawURL string) bool {
	for _, s := range oracleSitesForbidden {
		if s.Matches(rawURL) {
			return true
		}
	}
	return false
}
