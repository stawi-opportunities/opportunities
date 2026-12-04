package oracleorc

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Board is one Oracle Recruiting Cloud career site, named by its source base
// URL: the site's own Candidate Experience page,
//
//	https://{host}/hcmUI/CandidateExperience/{lang}/sites/{site}[/jobs][?locationId={id}]
//
// The optional locationId is the career site's own location facet (the value
// its job search puts in the URL); the API then lists only that location's
// requisitions, server side.
type Board struct {
	Origin     string // https://estm.fa.em2.oraclecloud.com
	Lang       string // en
	Site       string // CX_1
	LocationID string // optional location facet
}

var (
	siteNumberRe = regexp.MustCompile(`^[A-Za-z0-9_]{1,32}$`)
	langRe       = regexp.MustCompile(`^[A-Za-z]{2}(-[A-Za-z]{2})?$`)
	// requisitionIDRe bounds the id spliced into the detail finder.
	requisitionIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,40}$`)
)

// ParseBoard reads the host, site number and optional location facet from a
// source base URL.
func ParseBoard(baseURL string) (Board, error) {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || u.Host == "" {
		return Board{}, fmt.Errorf("oracle_orc: invalid base url %q", baseURL)
	}
	host := strings.ToLower(u.Hostname())
	if u.Scheme != "https" || u.Port() != "" || !strings.HasSuffix(host, ".oraclecloud.com") {
		return Board{}, fmt.Errorf("oracle_orc: base url %q must be an https career site on oraclecloud.com", baseURL)
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if n := len(segs); n == 6 && segs[5] == "jobs" {
		segs = segs[:5]
	}
	if len(segs) != 5 || segs[0] != "hcmUI" || segs[1] != "CandidateExperience" || segs[3] != "sites" ||
		!langRe.MatchString(segs[2]) || !siteNumberRe.MatchString(segs[4]) {
		return Board{}, fmt.Errorf("oracle_orc: base url %q must be /hcmUI/CandidateExperience/{lang}/sites/{site}", baseURL)
	}
	b := Board{Origin: "https://" + host, Lang: segs[2], Site: segs[4]}
	if loc := u.Query().Get("locationId"); loc != "" {
		if _, err := strconv.ParseUint(loc, 10, 64); err != nil {
			return Board{}, fmt.Errorf("oracle_orc: base url %q: locationId must be numeric", baseURL)
		}
		b.LocationID = loc
	}
	return b, nil
}

// worldwideSites are the career sites crawled worldwide, every requisition
// whatever its country, by host and site: employers whose jobs are open to
// international applicants (owner's request of 2026-12-04 for sector
// coverage worldwide: health workers recruited abroad). Every other site
// keeps only the launch market (pkg/market). Gulf hospital groups:
// NMC Healthcare (UAE; its CX_1001 site of UAE-national posts is not
// seeded) and Aster DM Healthcare's GCC hospitals and clinics.
var worldwideSites = map[string]bool{
	"eiby.fa.em2.oraclecloud.com/cx_1":             true,
	"hcdtgccprod-iayeqy.fa.ocs.oraclecloud.com/cx": true,
}

// Worldwide reports whether the site is crawled worldwide (worldwideSites)
// rather than for the launch market only. Host and site are matched case
// insensitively (keys are lower case), as the deny list matches sites.
func (b Board) Worldwide() bool {
	return worldwideSites[strings.ToLower(strings.TrimPrefix(b.Origin, "https://")+"/"+b.Site)]
}

const apiPrefix = "/hcmRestApi/resources/latest/"

// ListURL is the requisition search for one page. The paging parameters sit
// inside the finder, not in the query string.
func (b Board) ListURL(offset, limit int) string {
	finder := "findReqs;siteNumber=" + b.Site
	if b.LocationID != "" {
		finder += ",locationId=" + b.LocationID
	}
	finder += fmt.Sprintf(",limit=%d,offset=%d,sortBy=POSTING_DATES_DESC", limit, offset)
	return b.Origin + apiPrefix + "recruitingCEJobRequisitions?onlyData=true&expand=requisitionList.secondaryLocations&finder=" + finder
}

// DetailURL is the full record of one requisition. id must satisfy
// requisitionIDRe.
func (b Board) DetailURL(id string) string {
	return b.Origin + apiPrefix + "recruitingCEJobRequisitionDetails?expand=all&onlyData=true&finder=ById;Id=%22" +
		id + "%22,siteNumber=" + b.Site
}

// JobURL is the requisition's page on the career site, where candidates
// apply.
func (b Board) JobURL(id string) string {
	return b.Origin + "/hcmUI/CandidateExperience/" + b.Lang + "/sites/" + b.Site + "/job/" + id
}
