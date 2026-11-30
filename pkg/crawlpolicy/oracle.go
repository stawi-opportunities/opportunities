package crawlpolicy

import (
	"net/url"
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
	// estm also serves WMO (CX_5001), IARC (CX_10001) and ICAO (CX_3001),
	// whose terms were not reviewed: deny by site.
	{Host: "estm.fa.em2.oraclecloud.com", Site: "CX_1", Employer: "UNDP",
		Terms: `undp.org/copyright-terms-use: "personal, non-commercial use … without any right to resell or redistribute them or to compile or create derivative works"`},
	{Host: "estm.fa.em2.oraclecloud.com", Site: "CX_1001", Employer: "UN Women",
		Terms: `unwomen.org/en/terms-of-use: "personal, non-commercial use, without any right to resell or redistribute them"`},
	{Host: "estm.fa.em2.oraclecloud.com", Site: "CX_2003", Employer: "UNFPA",
		Terms: `unfpa.org/terms-use: "personal, non-commercial use … without any right to resell, redistribute, compile or create derivative works"`},
}

// ForbiddenOracleSites returns a copy of the deny list.
func ForbiddenOracleSites() []OracleSite {
	return append([]OracleSite(nil), oracleSitesForbidden...)
}

var (
	// sitePathRe reads the site from a career-site page path; a path
	// parameter (";x=y") may follow it.
	sitePathRe = regexp.MustCompile(`(?i)/sites/([A-Za-z0-9_]+)(?:[/;?#]|$)`)
	// siteNumberRe reads the site from a REST finder (siteNumber=CX_1, the
	// value optionally quoted).
	siteNumberRe = regexp.MustCompile(`(?i)\bsiteNumber=["']?([A-Za-z0-9_]+)`)
	// recruitingRe is a requisition REST resource, which names its site.
	recruitingRe = regexp.MustCompile(`(?i)/hcmRestApi/resources/[^/]+/recruitingCEJobRequisition`)
	escapeRe     = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)
)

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

// Matches reports whether rawURL is on this career site. A bare host (no
// scheme) matches only a whole-host entry, since it names no site. On a host
// denied by site, a requisition REST call that names no site is matched too:
// it could read any site on the host.
func (s OracleSite) Matches(rawURL string) bool {
	host, rest := rawURL, ""
	if strings.Contains(rawURL, "://") {
		u, err := url.Parse(strings.TrimSpace(rawURL))
		if err != nil {
			return false
		}
		host, rest = u.Hostname(), u.EscapedPath()+"?"+u.RawQuery
	}
	if !strings.EqualFold(strings.TrimSuffix(strings.TrimSpace(host), "."), s.Host) {
		return false
	}
	if s.Site == "" {
		return true
	}
	rest = decodeLoose(rest)
	named := false
	for _, re := range []*regexp.Regexp{sitePathRe, siteNumberRe} {
		for _, m := range re.FindAllStringSubmatch(rest, -1) {
			named = true
			if strings.EqualFold(m[1], s.Site) {
				return true
			}
		}
	}
	return !named && recruitingRe.MatchString(rest)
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
