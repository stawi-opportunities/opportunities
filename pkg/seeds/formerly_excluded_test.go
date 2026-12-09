package seeds

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// formerlyExcludedHosts are boards and career sites kept out before
// 2026-12-09 by their terms or robots.txt (the terms deny list, the Oracle
// and Greenhouse deny lists, the sector reviews). Under the owner's rule of
// 2026-12-09 they are crawl candidates; every seed of one is paused for an
// operator's review (recipe, reachability) before it crawls.
var formerlyExcludedHosts = []string{
	"jobberman.com", "jobberman.com.gh", "brightermonday.co.ke", "brightermonday.co.ug",
	"linkedin.com", "indeed.com", "fuzu.com", "zoomtanzania.net", "greatugandajobs.com",
	"jobinrwanda.com", "ethiojobs.net", "geezjobs.com", "theugandanjobline.com",
	"careers.un.org", "unjobs.org", "careers.icrc.org",
	"emiratesgroupcareers.com", "careers.qatarairways.com", "jobs.royalcaribbeangroup.com",
	"jobs.dsv.com", "careers.fedex.com", "allcruisejobs.com", "nordangliaeducation.com",
	"careers.inspirededu.com", "careers.mediclinic.com", "teachaway.com", "schrole.com",
	"rigzone.com", "energyjobline.com", "jobs.nhs.uk", "tes.com",
	"fa-evlj-saasfaprod1.fa.ocs.oraclecloud.com", "hcri.fa.em2.oraclecloud.com",
	"fa-etyi-saasfaprod1.fa.ocs.oraclecloud.com", "fa-emqf-saasfaprod1.fa.ocs.oraclecloud.com",
	"efet.fa.us2.oraclecloud.com", "ejwl.fa.us2.oraclecloud.com", "ehpv.fa.em2.oraclecloud.com",
	"ehkn.fa.ca2.oraclecloud.com", "fa-esco-saasfaprod1.fa.ocs.oraclecloud.com",
	"estm.fa.em2.oraclecloud.com", "fa-eutv-saasfaprod1.fa.ocs.oraclecloud.com",
	"jobs.citi.com", "careers.gehealthcare.com", "jobs.exxonmobil.com", "careers.halliburton.com",
	"careers.slb.com", "careers.kempinski.com", "netcare.co.za", "acareerbyagl.talent-soft.com",
}

func formerlyExcluded(base string) bool {
	h := strings.TrimPrefix(hostOfSeed(base), "www.")
	for _, x := range formerlyExcludedHosts {
		if h == x || strings.HasSuffix(h, "."+x) {
			return true
		}
	}
	return false
}

func hostOfSeed(base string) string {
	s := strings.TrimPrefix(strings.TrimPrefix(base, "https://"), "http://")
	if i := strings.IndexAny(s, "/?"); i >= 0 {
		s = s[:i]
	}
	return strings.ToLower(s)
}

// Every seed of a formerly excluded board is paused for review, and the
// boards seeded on 2026-12-09 are all in the repo's seeds.
func TestFormerlyExcludedBoardsAreSeededPaused(t *testing.T) {
	seen := map[string]bool{}
	policyFile := 0
	for _, s := range loadRepoSeeds(t) {
		if filepath.Base(s.file) == "formerly-excluded-2026-12.json" {
			policyFile++
			require.Truef(t, formerlyExcluded(s.BaseURL), "%s: not a formerly excluded board", s.BaseURL)
		}
		if !formerlyExcluded(s.BaseURL) {
			continue
		}
		seen[hostOfSeed(s.BaseURL)] = true
		assert.Equalf(t, "paused", s.Status, "%s entry %d: %s must start paused for review", s.file, s.index, s.BaseURL)
	}
	require.Equal(t, 44, policyFile, "the 2026-12-09 seed file")
	for _, h := range []string{"www.fuzu.com", "careers.un.org", "estm.fa.em2.oraclecloud.com", "www.jobberman.com", "www.linkedin.com"} {
		assert.Truef(t, seen[h], "%s is seeded", h)
	}
}
