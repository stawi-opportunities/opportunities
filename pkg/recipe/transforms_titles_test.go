package recipe

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEmployerFromTitle(t *testing.T) {
	cases := map[string]string{
		"4 Vacancies Open At Save the Children":                                            "Save the Children",
		"Internship Opportunities Open At The Engineers Board Of Kenya (EBK)":              "Engineers Board Of Kenya",
		"2 Posts Open At IFRC":                                                             "IFRC",
		"68 Job Opportunities Open At EAC":                                                 "EAC",
		"Open Career Opportunities Opportunity Open At KRA":                                "KRA",
		"Safaricom Hiring Manager, Digital IT Audit in Nairobi – Apply by 4 December 2026": "Safaricom",
		"KEMRI  Hiring": "KEMRI",
		"SBM Bank Kenya Announces 7 Job Vacancies in Internal Audit, IT, Consumer Banking": "SBM Bank Kenya",
		"Public Service Commission Hiring National Internship Programme (NIP),50,000 Post": "Public Service Commission",
		"Australian High Commission, Nairobi Hiring Senior Visa Processing Officers":       "Australian High Commission, Nairobi",
		"DTB Graduate Management Trainee Program Open":                                     "",
		"10 Governmental Institution Agency With An Open Vacancies":                        "",
		"": "",
		"The Ministry Responsible For Many Things In The Republic Of Kenya Hiring Accountants": "",
	}
	for title, want := range cases {
		assert.Equal(t, want, employerFromTitle(title), title)
	}
}

// Stock phrases are no employer: the company is the one after "at" or
// before "is hiring", after any "Label:" prefix; a result of stop words
// alone gives none.
func TestEmployerFromTitleSkipsStockPhrases(t *testing.T) {
	cases := map[string]string{
		"We Are Hiring At KenGen":                   "KenGen",
		"We Are Hiring":                             "",
		"Urgent Hiring: Drivers Needed In Nairobi":  "",
		"Now Hiring":                                "",
		"Now Hiring!":                               "",
		"Mega Recruitment: KDF Is Hiring":           "KDF",
		"Urgent Hiring: Bidco Africa Is Recruiting": "Bidco Africa",
		"Recruitment At Kenya Ports Authority":      "Kenya Ports Authority",
	}
	for title, want := range cases {
		assert.Equal(t, want, employerFromTitle(title), title)
	}
}
