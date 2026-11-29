package destination

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMatchListing(t *testing.T) {
	cases := []struct {
		name             string
		title, company   string
		pTitle, pCompany string
		host, path, text string
		ok               bool
		reason           string
	}{
		{name: "same job, legal suffix differs", title: "Senior Backend Engineer", company: "Acme Payments",
			pTitle: "Senior Backend Engineer (m/w/d)", pCompany: "Acme Payments Ltd", ok: true, reason: "company"},
		{name: "title carries location", title: "E-Learning Designer - Cape Town", company: "Democratic Alliance",
			pTitle: "E-Learning Designer", pCompany: "Democratic Alliance", ok: true, reason: "company"},
		{name: "different job at the same employer", title: "Senior Backend Engineer", company: "Acme Payments",
			pTitle: "Head of Marketing", pCompany: "Acme Payments", ok: false, reason: "title"},
		{name: "a bare word is not the same job", title: "Engineer", company: "Acme",
			pTitle: "Principal Data Engineer", pCompany: "Acme", ok: false, reason: "title"},
		{name: "another employer", title: "Sales Representative", company: "FavourableHR",
			pTitle: "Sales Representative", pCompany: "Globex Corporation", host: "careers.globex.example", ok: false, reason: "company"},
		{name: "recruiter posting on the employer's own site", title: "Sales Representative", company: "Globex",
			pTitle: "Sales Representative", pCompany: "Initech Staffing", host: "careers.globex.example", ok: true, reason: "company_host"},
		{name: "employer confirmed by the ATS board slug", title: "Account Executive, SMB, EMEA", company: "Harvey",
			pTitle: "Account Executive, SMB, EMEA", host: "jobs.ashbyhq.com", path: "/harvey/80de", ok: true, reason: "company_host"},
		{name: "employer only in the page text needs a near-identical title", title: "Finance Officer", company: "Kongoni Technical College",
			pTitle: "Finance Officer", host: "jobs.example", text: "Kongoni Technical College is hiring a Finance Officer", ok: true, reason: "company_text"},
		{name: "employer not confirmed anywhere", title: "Finance Officer", company: "Kongoni Technical College",
			pTitle: "Finance Officer", host: "jobs.example", text: "We are hiring", ok: false, reason: "company_unverified"},
		{name: "listing without employer, identical title", title: "Data Analyst", company: "",
			pTitle: "Data Analyst", ok: true, reason: "title_only"},
		{name: "listing without employer, loose title", title: "Data Analyst Intern", company: "Confidential",
			pTitle: "Senior Data Analyst", ok: false, reason: "company_unknown"},
		{name: "accents and case", title: "Développeur Backend", company: "Société Générale",
			pTitle: "developpeur backend", pCompany: "SOCIETE GENERALE SA", ok: true, reason: "company"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := matchListing(tc.title, tc.company, &Posting{Title: tc.pTitle, Company: tc.pCompany}, tc.host, tc.path, tc.text)
			require.Equal(t, tc.ok, m.OK, "title similarity %.2f reason %s", m.Title, m.Reason)
			require.Equal(t, tc.reason, m.Reason)
		})
	}
}
