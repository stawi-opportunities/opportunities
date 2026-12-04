package crawlpolicy

import "testing"

// Oracle career sites whose employers' terms forbid crawling are refused by
// host (an employer's own pod) or by host and site (a pod several employers
// share), for career pages and REST calls alike; NRC and the other sites on
// the shared pod are not.
func TestOracleSitesForbidden(t *testing.T) {
	const api = "/hcmRestApi/resources/latest/recruitingCEJobRequisitions?onlyData=true&finder=findReqs;siteNumber="
	cases := []struct {
		in   string
		want bool
	}{
		// Whole-host entries.
		{"https://fa-evlj-saasfaprod1.fa.ocs.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1001", true},
		{"https://FA-EVLJ-SAASFAPROD1.fa.ocs.oraclecloud.com./robots.txt", true},
		{"fa-evlj-saasfaprod1.fa.ocs.oraclecloud.com", true},
		{"https://hcri.fa.em2.oraclecloud.com" + api + "CX_1,limit=100", true},
		{"https://fa-etyi-saasfaprod1.fa.ocs.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1001/job/5938", true},
		{"https://fa-emqf-saasfaprod1.fa.ocs.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1010", true},
		{"https://efet.fa.us2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1?locationId=300000000228963", true},
		{"https://efet.fa.us2.oraclecloud.com" + api + "CX_1,limit=100", true},
		{"https://ejwl.fa.us2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX?locationId=300000000298145", true},
		{"https://ehpv.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1/job/28686", true},
		{"https://ehpv.fa.em2.oraclecloud.com" + api + "CX_1,limit=100", true},
		{"https://ehkn.fa.ca2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_5", true},
		{"https://ehkn.fa.ca2.oraclecloud.com" + api + "CX_1001,limit=100", true},
		{"https://fa-esco-saasfaprod1.fa.ocs.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1/requisitions?location=Egypt", true},
		// Shared pod: SEHA by site; the PureHealth group's other sites are not denied.
		{"https://fa-eutv-saasfaprod1.fa.ocs.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1", true},
		{"https://fa-eutv-saasfaprod1.fa.ocs.oraclecloud.com" + api + "CX_1,limit=25", true},
		{"https://fa-eutv-saasfaprod1.fa.ocs.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_5001", false},
		// Shared pod: UNDP, UN Women and UNFPA by site.
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/cx_1/jobs?locationId=1", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1001/job/22", true},
		{"https://estm.fa.em2.oraclecloud.com" + api + "CX_2003,limit=100,offset=0", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitionDetails?expand=all&finder=ById;Id=%2238332%22,siteNumber=CX_1", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs%3BsiteNumber%3DCX_1%2Climit%3D5", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs%3BsiteNumber%3DCX_1&x=%zz", true},
		{"https://estm.fa.em2.oraclecloud.com" + api + "%22CX_1%22,limit=5", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs%253BsiteNumber%253DCX_1", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1;x=y/jobs", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitionDetails?expand=all&finder=ById;Id=%2238332%22", true},
		// Path tricks: dot segments, repeated slashes, junk around the token.
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_5001/../CX_1", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites//CX_1", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_5001/%2e%2e/CX_1/job/1", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/%20CX_1%20/job/1", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_1./job/1", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_5001%22/job/1", true},
		// REST: the site comes from the finder only; "//" in the path is
		// tolerated; other job-content resources must name a site.
		{"https://estm.fa.em2.oraclecloud.com//hcmRestApi//resources/latest//recruitingCEJobRequisitions?finder=findReqs;siteNumber=CX_1", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs;siteNumber=CX_5001&x=siteNumber=CX_1", false},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?x=siteNumber%3DCX_5001&finder=findReqs;limit=5", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions/sites/CX_5001?finder=findReqs;limit=5", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs;siteNumber=%20CX_1%20,limit=5", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs;siteNumber=CX_1x%21,limit=5", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobPostings?onlyData=true", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobPostings?finder=findPostings;siteNumber=CX_5001", false},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobPostings?finder=findPostings;siteNumber=CX_2003", true},
		// Q1: on a resource that needs a site, every finder must name an
		// allowed one.
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs;siteNumber=CX_5001&finder=findReqs;limit=5", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs;limit=5&finder=findReqs;siteNumber=CX_5001", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs&finder=findReqs;siteNumber=CX_5001", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs;siteNumber=CX_5001&finder=findReqs;siteNumber=CX_1", true},
		// Q2: only the recruitingCESites collection itself is exempt.
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCESites/100116301985176", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCESites/100116301985176/child/requisitions", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCESites/x/../../recruitingCEJobRequisitions?onlyData=true", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCESitesExtra?onlyData=true", true},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCESites;x=y", true},
		// Shared pod: the other employers' sites, and URLs naming no site.
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_5001", false},
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_10001", false},
		{"https://estm.fa.em2.oraclecloud.com" + api + "CX_3001,limit=100", false},
		{"https://estm.fa.em2.oraclecloud.com" + api + "CX_10,limit=100", false},
		{"https://estm.fa.em2.oraclecloud.com/robots.txt", false},
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_5001/job/7?x=%zz", false},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCESites?onlyData=true", false},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCESites/?onlyData=true&limit=100", false},
		{"https://estm.fa.em2.oraclecloud.com//hcmRestApi/resources/latest//recruitingcesites", false},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs;siteNumber=CX_5001&finder=findReqs;siteNumber=CX_3001", false},
		{"https://estm.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_5001/../CX_3001/job/1", false},
		{"https://estm.fa.em2.oraclecloud.com/hcmRestApi/resources/latest/recruitingCEJobRequisitions?finder=findReqs;siteNumber=%22CX_3001%22,limit=5", false},
		{"estm.fa.em2.oraclecloud.com", false},
		// NRC and lookalike hosts.
		{"https://ekum.fa.em2.oraclecloud.com/hcmUI/CandidateExperience/en/sites/CX_2019", false},
		{"https://ekum.fa.em2.oraclecloud.com" + api + "CX_1,limit=100", false},
		{"https://fa-evlj-saasfaprod1.fa.ocs.oraclecloud.com.evil.test/sites/CX_1001", false},
		{"https://x.fa-evlj-saasfaprod1.fa.ocs.oraclecloud.com/", false},
	}
	for _, tc := range cases {
		if got := TermsForbidden(tc.in); got != tc.want {
			t.Errorf("TermsForbidden(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

func TestForbiddenOracleSitesIsACopy(t *testing.T) {
	list := ForbiddenOracleSites()
	if len(list) != 13 {
		t.Fatalf("got %d entries", len(list))
	}
	list[0].Host = "changed.example"
	if ForbiddenOracleSites()[0].Host == "changed.example" {
		t.Fatal("caller changed the deny list")
	}
	for _, s := range list {
		if s.Employer == "" || s.Terms == "" {
			t.Errorf("%+v: employer and terms are required", s)
		}
	}
}
