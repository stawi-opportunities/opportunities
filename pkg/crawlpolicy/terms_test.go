package crawlpolicy

import "testing"

func TestTermsForbidden(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"https://www.jobberman.com", true},
		{"https://jobberman.com/jobs", true},
		{"https://www.jobberman.com.gh/listings/x", true},
		{"https://www.brightermonday.co.ke", true},
		{"https://www.brightermonday.co.ug", true},
		{"https://www.brightermonday.co.tz", true},
		{"https://careers.brightermonday.co.ke.", true},
		{"www.jobberman.com", true},
		{"https://notjobberman.com", false},
		{"https://jobberman.com.evil.test", false},
		{"https://jobberman", false},
		{"https://www.myjobmag.co.ke", false},
		{"https://api.reliefweb.int", false},
		{"https://www.linkedin.com/jobs", true},
		{"https://ke.linkedin.com/jobs/view/123", true},
		{"https://www.indeed.com", true},
		{"https://za.indeed.com/viewjob?jk=1", true},
		{"https://uk.indeed.co.uk", true},
		{"https://www.indeed.com.ng.", true},
		{"https://notlinkedin.com", false},
		{"https://indeed.com.evil.test", false},
		{"https://www.indeedjobs.example.org", false},
		{"https://oneacrefund.org/careers", true},
		{"https://www.oneacrefund.org", true},
		{"https://notoneacrefund.org", false},
		{"https://oneacrefund.org.evil.test", false},
		{"https://www.fuzu.com/kenya/jobs", true},
		{"https://www.zoomtanzania.net/jobs", true},
		{"https://www.greatugandajobs.com", true},
		{"https://www.jobinrwanda.com/jobs/all", true},
		{"https://ethiojobs.net", true},
		{"https://www.geezjobs.com", true},
		{"https://theugandanjobline.com/2026/12/human-resource-officer.html", true},
		{"https://careers.un.org/api/public/opening/jo/list/filteredV2/en", true},
		{"https://peacekeeping.un.org/en/work-with-us", true},
		{"https://api.reliefweb.int/v2/jobs?appname=stawicv", false},
		{"https://www.undp.org/careers", false},
		{"https://un.example.com/jobs", false},
		{"https://un.int", true},
		{"https://www.un.org.", true},
		{"https://un.ac.ke/careers", false},
		{"https://www.un.edu.co", false},
		{"https://notun.org", false},
		{"https://un.org.evil.test", false},
		{"https://www.theugandanjobline.com", true},
		{"https://fuzu.example.org", false},
		// Sector sources (2026-12-04): employers' career sites whose terms
		// forbid it.
		{"https://www.emiratesgroupcareers.com/api/v1/jobs/", true},
		{"https://careers.qatarairways.com/global/sitemap.xml", true},
		{"https://jobs.royalcaribbeangroup.com/sitemap.xml", true},
		{"https://www.royalcaribbean.com/legal", true},
		{"https://jobs.dsv.com/sitemap.xml", true},
		{"https://careers.fedex.com/jobs", true},
		{"https://www.allcruisejobs.com/", true},
		{"https://www.aviationjobsearch.com/en-GB/sitemap/jobs.xml", false},
		{"https://www.amazon.jobs/en/search.json", false},
		{"https://qatarairways.com.evil.test", false},
		{"https://notdsv.com", false},
		{"https://careers.nordanglia.com/job/x/1/", true},
		{"https://careers.nordangliaeducation.com", true},
		{"https://jobs.inspirededu.com/sitemap.xml", true},
		{"https://careers.mediclinic.com/SouthernAfrica/job/x/1/", true},
		{"https://www.mediclinic.co.za", true},
		{"https://www.teachaway.com/teaching-jobs-abroad", true},
		{"https://www.schrole.com/jobs-for-teachers/africa/", true},
		{"https://mediclinic.example.org", false},
	}
	for _, tc := range cases {
		if got := TermsForbidden(tc.in); got != tc.want {
			t.Errorf("TermsForbidden(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
