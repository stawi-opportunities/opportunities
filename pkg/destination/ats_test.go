package destination

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDetectATSAPI_MapsPostingURLsToPublicAPIs(t *testing.T) {
	cases := []struct {
		page, name, api, id string
	}{
		{"https://boards.greenhouse.io/acmepay/jobs/4012345", "greenhouse", "https://boards-api.greenhouse.io/v1/boards/acmepay/jobs/4012345", "4012345"},
		{"https://job-boards.greenhouse.io/acmepay/jobs/4012345?gh_src=x", "greenhouse", "https://boards-api.greenhouse.io/v1/boards/acmepay/jobs/4012345", "4012345"},
		{"https://boards.greenhouse.io/embed/job_app?for=acmepay&token=4012345", "greenhouse", "https://boards-api.greenhouse.io/v1/boards/acmepay/jobs/4012345", "4012345"},
		{"https://jobs.lever.co/acmepay/7f1c/apply", "lever", "https://api.lever.co/v0/postings/acmepay/7f1c", "7f1c"},
		{"https://jobs.eu.lever.co/acmepay/7f1c", "lever", "https://api.eu.lever.co/v0/postings/acmepay/7f1c", "7f1c"},
		{"https://apply.workable.com/acmepay/j/AB12CD34/", "workable", "https://apply.workable.com/api/v2/accounts/acmepay/jobs/AB12CD34", "AB12CD34"},
		{"https://jobs.smartrecruiters.com/AcmePayments/744000012345-senior-backend-engineer", "smartrecruiters", "https://api.smartrecruiters.com/v1/companies/AcmePayments/postings/744000012345", "744000012345"},
		{"https://jobs.ashbyhq.com/acmepay/80de9204-db5f/application", "ashby", "https://api.ashbyhq.com/posting-api/job-board/acmepay?includeCompensation=true", "80de9204-db5f"},
		{"https://acmepay.bamboohr.com/careers/57", "bamboohr", "https://acmepay.bamboohr.com/careers/57/detail", "57"},
		{"https://acmepay.bamboohr.com/jobs/view.php?id=57", "bamboohr", "https://acmepay.bamboohr.com/careers/57/detail", "57"},
		{"https://acmepay.recruitee.com/o/senior-backend-engineer", "recruitee", "https://acmepay.recruitee.com/api/offers/senior-backend-engineer", "senior-backend-engineer"},
		{"https://acmepay.jobs.personio.de/job/1234567?language=en", "personio", "https://acmepay.jobs.personio.de/xml?language=en", "1234567"},
		{"https://acme.wd3.myworkdayjobs.com/en-US/External/job/Nairobi/Senior-Backend-Engineer_R-1234", "workday", "https://acme.wd3.myworkdayjobs.com/wday/cxs/acme/External/job/Nairobi/Senior-Backend-Engineer_R-1234", "Nairobi/Senior-Backend-Engineer_R-1234"},
	}
	for _, tc := range cases {
		t.Run(tc.name+" "+tc.page, func(t *testing.T) {
			u, err := url.Parse(tc.page)
			require.NoError(t, err)
			api := detectATSAPI(u)
			require.NotNil(t, api)
			require.Equal(t, tc.name, api.Name)
			require.Equal(t, tc.api, api.URL)
			require.Equal(t, tc.id, api.ID)
		})
	}
}

func TestDetectATSAPI_IgnoresNonPostingURLs(t *testing.T) {
	for _, raw := range []string{
		"https://boards.greenhouse.io/acmepay",               // board, not a posting
		"https://job-boards.eu.greenhouse.io/acmepay/jobs/1", // EU: JSON-LD on the page instead
		"https://jobs.lever.co/acmepay",
		"https://acmepay.teamtailor.com/jobs/123-engineer", // no public API: JSON-LD
		"https://careers.acme.example/jobs/1",
	} {
		u, err := url.Parse(raw)
		require.NoError(t, err)
		require.Nil(t, detectATSAPI(u), raw)
	}
}

func TestATSParsers_ReadEveryPlatform(t *testing.T) {
	cases := []struct {
		fixture, id string
		parse       func([]byte, string) (*Posting, bool, error)
		method      string
		company     string
		city        string
		country     string
		salary      bool
		deadline    bool
	}{
		{"greenhouse.json", "4012345", parseGreenhouse, "ats:greenhouse", "Acme Payments", "Nairobi", "KE", false, false},
		{"lever.json", "7f1c", parseLever, "ats:lever", "", "Nairobi", "KE", true, false},
		{"workable.json", "x", parseWorkable, "ats:workable", "", "Nairobi", "KE", false, false},
		{"smartrecruiters.json", "1", parseSmartRecruiters, "ats:smartrecruiters", "Acme Payments", "Nairobi", "KE", false, false},
		{"ashby.json", "80de9204-db5f-4ed9-95f6-014d33994a75", parseAshby, "ats:ashby", "", "Nairobi", "", false, false},
		{"bamboohr.json", "1", parseBambooHR, "ats:bamboohr", "", "Nairobi", "KE", false, false},
		{"recruitee.json", "x", parseRecruitee, "ats:recruitee", "Acme Payments", "Nairobi", "KE", false, true},
		{"personio.xml", "1234567", parsePersonio, "ats:personio", "Acme Payments GmbH", "Berlin", "", false, false},
		{"workday.json", "x", parseWorkday, "ats:workday", "Acme Payments", "Nairobi", "KE", false, false},
	}
	for _, tc := range cases {
		t.Run(tc.fixture, func(t *testing.T) {
			p, found, err := tc.parse([]byte(fixture(t, tc.fixture)), tc.id)
			require.NoError(t, err)
			require.True(t, found)
			require.Equal(t, tc.method, p.Method)
			require.Contains(t, p.Title, "Senior Backend Engineer")
			require.Equal(t, tc.company, p.Company)
			require.Equal(t, tc.city, p.City)
			if tc.country != "" {
				require.Equal(t, tc.country, p.Country)
			}
			require.Equal(t, tc.salary, p.SalaryMax > 0)
			require.Equal(t, tc.deadline, p.Deadline != nil)
			require.False(t, p.Closed)
			require.Greater(t, len(p.DescriptionText()), 300, "the description is carried over")
			require.NotContains(t, p.DescriptionHTML, "&lt;p&gt;", "entity-escaped HTML is decoded")
		})
	}
}

func TestATSParsers_ReportClosedAndMissingPostings(t *testing.T) {
	p, found, err := parseWorkable([]byte(fixture(t, "workable_archived.json")), "x")
	require.NoError(t, err)
	require.True(t, found)
	require.True(t, p.Closed)

	_, found, err = parseAshby([]byte(fixture(t, "ashby.json")), "not-on-the-board")
	require.NoError(t, err)
	require.False(t, found, "a posting missing from the board answer is gone")

	_, found, err = parsePersonio([]byte(fixture(t, "personio.xml")), "999")
	require.NoError(t, err)
	require.False(t, found)
}

func TestSplitLocation(t *testing.T) {
	cases := []struct{ in, city, region, country string }{
		{"Nairobi, Kenya", "Nairobi", "", "KE"},
		{"Kenya", "", "", "KE"},
		{"Berlin", "Berlin", "", ""},
		{"Lagos, Lagos State, Nigeria", "Lagos", "Lagos State", "NG"},
	}
	for _, tc := range cases {
		c, r, k := splitLocation(tc.in)
		require.Equal(t, []string{tc.city, tc.region, tc.country}, []string{c, r, k}, tc.in)
	}
}
