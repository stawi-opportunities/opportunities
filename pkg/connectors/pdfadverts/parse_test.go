package pdfadverts

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/pdftext"
)

func mustProfile(t *testing.T, id string) *Profile {
	t.Helper()
	all, err := LoadProfiles()
	require.NoError(t, err)
	for _, p := range all {
		if p.ID == id {
			return p
		}
	}
	t.Fatalf("no profile %q", id)
	return nil
}

// recordedPages extracts a recorded advert PDF the way the crawler does:
// through pdftext's resource-limited child, with the profile's layout.
func recordedPages(t *testing.T, p *Profile, name string) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	require.NoError(t, err)
	pages, err := pdftext.Extract(context.Background(), data, documentLimits(p))
	require.NoError(t, err)
	return pages
}

func byNumber(doc Document) map[string]Post {
	out := map[string]Post{}
	for _, p := range doc.Posts {
		out[p.Number] = p
	}
	return out
}

func problems(doc Document) map[string]int {
	out := map[string]int{}
	for _, p := range doc.Posts {
		out[p.Problem]++
	}
	return out
}

func sast(t *testing.T, s string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Africa/Johannesburg")
	require.NoError(t, err)
	v, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	require.NoError(t, err)
	return v
}

// The DPSA weekly circulars, recorded: every "POST nn/mm" heading
// (pdftotext counts 432 in circular 43 and 509 in circular 42) must come
// back as one post with a title, an employer and a closing date, under a
// lineage key unique in the circular.
func TestParseDocument_DPSACirculars(t *testing.T) {
	p := mustProfile(t, "dpsa-psvc")
	cases := []struct {
		file      string
		ref       string
		posts     int
		published time.Time
	}{
		{"dpsa-psvc-43-2026.pdf", "43-2026", 432, sast(t, "2026-11-27 12:00")},
		{"dpsa-psvc-42-2026.pdf", "42-2026", 509, sast(t, "2026-11-20 12:00")},
	}
	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			pages := recordedPages(t, p, tc.file)
			url := "https://www.dpsa.gov.za/dpsa2g/documents/vacancies/2026/" + tc.file

			doc := parseDocument(pages, url, p, tc.published)

			require.False(t, doc.Scanned)
			require.Equal(t, tc.ref, doc.AdvertRef)
			require.Equal(t, tc.posts, len(doc.Posts), "posts found")
			require.Equal(t, map[string]int{"": tc.posts}, problems(doc), "every post is valid on publication day")
			seen := map[string]bool{}
			for _, post := range doc.Posts {
				require.False(t, seen[post.ExternalID], "duplicate lineage key %s", post.ExternalID)
				seen[post.ExternalID] = true
				require.True(t, strings.HasPrefix(post.ExternalID, "dpsa-psvc:"+tc.ref+":"), post.ExternalID)
				require.NotEmpty(t, post.Employer, post.Number)
				require.NotEqual(t, p.Employer, post.Employer, "post %s has a section employer", post.Number)
				require.NotContains(t, post.Title, "REF NO", post.Number)
				require.GreaterOrEqual(t, post.Page, 1)
				require.LessOrEqual(t, post.Page, len(pages))
				require.True(t, post.Closing.After(tc.published), "post %s closes %v", post.Number, post.Closing)
			}
		})
	}
}

func TestParseDocument_DPSACircular43Fields(t *testing.T) {
	p := mustProfile(t, "dpsa-psvc")
	pages := recordedPages(t, p, "dpsa-psvc-43-2026.pdf")
	doc := parseDocument(pages, "https://www.dpsa.gov.za/dpsa2g/documents/vacancies/2026/PSV%20CIRCULAR%2043%20of%202026.pdf", p, sast(t, "2026-11-28 08:00"))
	posts := byNumber(doc)

	first := posts["43/01"]
	require.Equal(t, "dpsa-psvc:43-2026:43/01", first.ExternalID)
	require.Equal(t, "STATE ACCOUNTANT", first.Title)
	require.Equal(t, "Centre for Public Service Innovation", first.Employer)
	require.Equal(t, "Pretoria", first.Location)
	require.Equal(t, "Level 06", first.Grade)
	require.Equal(t, "0005/2026", first.Reference)
	require.Equal(t, 4, first.Page)
	require.Equal(t, sast(t, "2026-12-11 23:59"), first.Closing)
	require.Contains(t, first.Salary, "R280 278 per annum")
	require.Contains(t, first.Description, "**Duties**")
	require.Contains(t, first.Description, "**Requirements**")
	require.Contains(t, first.Description, "**Enquiries:** Finance Practitioner Tel No: (012) 683 2807")
	require.Contains(t, first.HowToApply, "https://erecruitment.cpsi.co.za")
	require.Contains(t, first.HowToApply, "**Closing date:** Friday, 11 December 2026 at 23h59")

	contract := posts["43/02"]
	require.Equal(t, "ASSISTANT ADMINISTRATOR: FINANCE", contract.Title)
	require.True(t, contract.Contract, "a 12-month contract post")

	// A provincial annexure holding several departments: the sub-section
	// names the employer, qualified with the province, and keeps the
	// annexure's fields it does not restate.
	wc := posts["43/357"]
	require.Equal(t, "DEPUTY DIRECTOR: FINANCE", wc.Title)
	require.Equal(t, "Western Cape Department of Health and Wellness", wc.Employer)
	require.Equal(t, "Healthcare", wc.Industry)
	require.Equal(t, "New Somerset Hospital", wc.Location)
	require.Equal(t, sast(t, "2026-12-11 17:00"), wc.Closing)
	require.Contains(t, wc.HowToApply, "www.westerncape.gov.za/health-jobs")

	saps := posts["43/155"]
	require.Equal(t, "ADMINISTRATION CLERK SUPERVISOR", saps.Title)
	require.Equal(t, "South African Police Service", saps.Employer)
	require.Equal(t, 1, saps.Positions)

	require.Equal(t, "Government Pensions Administration Agency (GPAA)", posts["43/70"].Employer)
}

// A post past its closing date is not emitted; posts still open are.
func TestParseDocument_DPSAExpiresByClosingDate(t *testing.T) {
	p := mustProfile(t, "dpsa-psvc")
	pages := recordedPages(t, p, "dpsa-psvc-43-2026.pdf")

	doc := parseDocument(pages, "https://www.dpsa.gov.za/x.pdf", p, sast(t, "2026-12-22 08:00"))

	got := problems(doc)
	require.Positive(t, got[ProblemExpired])
	require.Positive(t, got[""], "posts closing in January are still open")
	require.Equal(t, len(doc.Posts), got[ProblemExpired]+got[""])
	for _, post := range doc.Posts {
		open := post.Problem == ""
		require.Equal(t, open, post.Closing.After(sast(t, "2026-12-22 08:00")), post.Number)
	}
}

func TestParseDocument_KNHAdvert(t *testing.T) {
	p := mustProfile(t, "knh")
	pages := recordedPages(t, p, "knh-medical-specialists-2026-08.pdf")
	url := "https://knh.or.ke/wp-content/uploads/2026/08/READVERTISEMENT-MEDICAL-SPECIALISTS-INDENT-July-2026.pdf"
	nairobi, err := time.LoadLocation("Africa/Nairobi")
	require.NoError(t, err)

	doc := parseDocument(pages, url, p, time.Date(2026, 8, 20, 9, 0, 0, 0, nairobi))

	// The advert's own identity (first post and signing date), not its file
	// name: a re-upload under another name keeps the same lineage keys.
	require.Equal(t, "CHIEF-MEDICAL-SPECIALIST-18-August-2026", doc.AdvertRef)
	renamed := parseDocument(pages, "https://knh.or.ke/wp-content/uploads/2026/08/READVERT-2.pdf", p, time.Date(2026, 8, 20, 9, 0, 0, 0, nairobi))
	require.Equal(t, doc.AdvertRef, renamed.AdvertRef)
	titles := make([]string, 0, len(doc.Posts))
	for _, post := range doc.Posts {
		titles = append(titles, post.Title)
		require.Empty(t, post.Problem, post.Number)
		require.Equal(t, "Kenyatta National Hospital", post.Employer)
		require.Equal(t, "Healthcare", post.Industry)
		require.Equal(t, "Nairobi", post.Location)
		require.Equal(t, time.Date(2026, 9, 7, 23, 59, 0, 0, nairobi), post.Closing)
		require.Contains(t, post.Description, "**Job purpose**")
		require.Contains(t, post.Description, "**Duties**")
		require.Contains(t, post.Description, "**Requirements**")
		require.Contains(t, post.HowToApply, "Chief Executive Officer")
		require.NotContains(t, post.Description, "DOES NOT charge", "the closing notes are not part of a post")
	}
	require.Equal(t, []string{
		"CHIEF MEDICAL SPECIALIST (DIABETES & ENDOCRINOLOGY)",
		"MEDICAL SPECIALIST – (NEUROLOGY)",
		"MEDICAL SPECIALIST – (PAEDIATRIC PULMONOLOGIST)",
		"MEDICAL SPECIALIST – (PAIN & PALLIATIVE)",
		"MEDICAL SPECIALIST - (PAEDIATRIC GASTROENTEROLOGIST)",
		"MEDICAL SPECIALIST (ORTHOPAEDIC SURGERY - HAND)",
		"MEDICAL SPECIALIST (PLASTIC SURGERY)",
		"MEDICAL SPECIALIST (CARDIOTHORACIC SURGERY)",
	}, titles)
	posts := byNumber(doc)
	require.Equal(t, "knh:CHIEF-MEDICAL-SPECIALIST-18-August-2026:1", posts["1"].ExternalID)
	require.Equal(t, "KNH3", posts["1"].Grade)
	require.Equal(t, "KNH 5", posts["2"].Grade)
	require.Equal(t, 2, posts["7"].Positions)
	require.Contains(t, posts["1"].Description, "- Master’s degree in relevant clinical discipline")

	// Read again after the closing date: nothing is emitted.
	late := parseDocument(pages, url, p, time.Date(2026, 9, 8, 0, 0, 0, 0, nairobi))
	require.Equal(t, map[string]int{ProblemExpired: 8}, problems(late))
}

// Re-reading the same document gives the same posts under the same keys.
func TestParseDocument_IsDeterministic(t *testing.T) {
	p := mustProfile(t, "knh")
	pages := recordedPages(t, p, "knh-medical-specialists-2026-08.pdf")
	now := time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)

	a := parseDocument(pages, "https://knh.or.ke/wp-content/uploads/2026/08/a.pdf", p, now)
	b := parseDocument(pages, "https://knh.or.ke/wp-content/uploads/2026/08/a.pdf", p, now)

	require.Equal(t, a, b)
}

func TestParseDocument_ScannedDocument(t *testing.T) {
	p := mustProfile(t, "knh")

	doc := parseDocument([]string{"", "  \n ", "3"}, "https://knh.or.ke/x.pdf", p, time.Now())

	require.True(t, doc.Scanned)
	require.Empty(t, doc.Posts)
}

// Validation is deterministic and names why a post is held back.
func TestParseDocument_ValidatesPosts(t *testing.T) {
	p := mustProfile(t, "knh")
	body := "Job Purpose\n" + strings.Repeat("Provide specialised care to patients in the wards. ", 4) + "\n"
	now := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		text string
		want []string
	}{
		{
			name: "valid",
			text: "1. NURSE, JOB GROUP K (1 POST)\n" + body + "Method of Application\napply on or before 7 September, 2026.",
			want: []string{""},
		},
		{
			name: "no closing date",
			text: "1. NURSE, JOB GROUP K (1 POST)\n" + body + "Method of Application\napply soon.",
			want: []string{ProblemNoClosingDate},
		},
		{
			name: "closing date a year out",
			text: "1. NURSE\n" + body + "Method of Application\non or before 7 September, 2028.",
			want: []string{ProblemClosingTooFar},
		},
		{
			name: "short body",
			text: "1. NURSE\nJob Purpose\nCare.\nMethod of Application\non or before 7 September, 2026.",
			want: []string{ProblemShortBody},
		},
		{
			name: "no title",
			text: "1. JOB GROUP K (1 POST)\n" + body + "Method of Application\non or before 7 September, 2026.",
			want: []string{ProblemNoTitle},
		},
		{
			name: "repeated number",
			text: "1. NURSE\n" + body + "1. CLERK\n" + body + "Method of Application\non or before 7 September, 2026.",
			want: []string{"", ProblemDuplicateKey},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pad := strings.Repeat("Kenyatta National Hospital seeks to recruit. ", 6) + "\n"

			doc := parseDocument([]string{pad + tc.text}, "https://knh.or.ke/wp-content/uploads/2026/08/a.pdf", p, now)

			got := make([]string, 0, len(doc.Posts))
			for _, post := range doc.Posts {
				got = append(got, post.Problem)
			}
			require.Equal(t, tc.want, got)
		})
	}
}

func TestUpperRun_ReadsTheEmployerName(t *testing.T) {
	cases := map[string]string{
		"DEPARTMENT OF DEFENCE  \nOTHER POSTS":                          "DEPARTMENT OF DEFENCE",
		"DEPARTMENT OF HEALTH It is the Department’s intention":         "DEPARTMENT OF HEALTH",
		"SOUTH AFRICAN POLICE SERVICE  OTHER POSTS  POST 43/155 :":      "SOUTH AFRICAN POLICE SERVICE",
		"GOVERNMENT PENSIONS ADMINISTRATION AGENCY (GPAA) The GPAA":     "GOVERNMENT PENSIONS ADMINISTRATION AGENCY (GPAA)",
		"PROVINCIAL ADMINISTRATION: FREE STATE DEPARTMENT OF HEALTH  A": "PROVINCIAL ADMINISTRATION: FREE STATE DEPARTMENT OF HEALTH",
		"CENTRE FOR PUBLIC SERVICE INNOVATION  APPLICATIONS : x":        "CENTRE FOR PUBLIC SERVICE INNOVATION",
		"DEPARTMENT OF LAND REFORM\nAND RURAL DEVELOPMENT\nNOTE : x":    "DEPARTMENT OF LAND REFORM AND RURAL DEVELOPMENT",
		"DEPARTMENT OF TOURISM\nThe Department":                         "DEPARTMENT OF TOURISM",
		"Mixed case first":                                              "",
	}
	for in, want := range cases {
		t.Run(want, func(t *testing.T) {
			got, n := upperRun(in)

			require.Equal(t, want, got)
			if want != "" {
				require.True(t, strings.HasSuffix(strings.TrimSpace(in[:n]), want[len(want)-3:]), "span %q", in[:n])
			}
		})
	}
}

func TestEmployerCase_KeepsBracketedAcronyms(t *testing.T) {
	require.Equal(t, "Government Pensions Administration Agency (GPAA)", employerCase("GOVERNMENT PENSIONS ADMINISTRATION AGENCY (GPAA)"))
	require.Equal(t, "Department of Sport, Arts and Culture (DSAC)", employerCase("DEPARTMENT OF SPORT, ARTS AND CULTURE (DSAC)"))
	require.Empty(t, employerCase(""))
}

func TestExternalID_LongKeysAreHashed(t *testing.T) {
	short := externalID("knh", "advert-1", "3")
	long := externalID("knh", strings.Repeat("x", 200), "3")

	require.Equal(t, "knh:advert-1:3", short)
	require.True(t, strings.HasPrefix(long, "knh:"))
	require.LessOrEqual(t, len(long), maxExternalID)
	require.Equal(t, long, externalID("knh", strings.Repeat("x", 200), "3"), "stable")
}

// A document of nothing but capitalised "DEPARTMENT OF …:" lines: every
// line is a section heading whose name runs on, which must neither cost a
// scan of the rest of the text per heading nor hide the posts.
func TestParseDocument_RunOnSectionHeadingsAreBounded(t *testing.T) {
	p := mustProfile(t, "dpsa-psvc")
	var b strings.Builder
	b.WriteString("ANNEXURE A  DEPARTMENT OF HEALTH  CLOSING DATE : 11 December 2026\n")
	for range 40000 {
		b.WriteString("DEPARTMENT OF X:\n")
	}
	b.WriteString("DEPARTMENT OF HEALTH:\nPOST 43/01 : CLERK REF NO: 1/2026\nSALARY : R1 per annum CENTRE : Pretoria\n")
	b.WriteString("DUTIES : " + strings.Repeat("Keep the registry in order and file documents. ", 5) + "\n")
	start := time.Now()

	doc := parseDocument([]string{b.String()}, "https://www.dpsa.gov.za/x.pdf", p, sast(t, "2026-11-28 08:00"))

	require.Less(t, time.Since(start), 10*time.Second)
	require.Len(t, doc.Posts, 1)
	require.Equal(t, "CLERK", doc.Posts[0].Title)
	require.Empty(t, doc.Posts[0].Problem)
}

func TestUpperRun_IsCapped(t *testing.T) {
	name, n := upperRun(strings.Repeat("WORD ", 100))

	require.Len(t, strings.Fields(name), maxEmployerWords)
	require.LessOrEqual(t, len(name), maxEmployer)
	require.Equal(t, name, strings.TrimSpace(strings.Repeat("WORD ", 100)[:n]))
}

func TestRuneStart_NeverSplitsARune(t *testing.T) {
	s := "ab€cd" // € is three bytes at offsets 2-4
	for i := 0; i <= len(s); i++ {
		j := runeStart(s, i)
		require.True(t, utf8.ValidString(s[:j]), "cut at %d", i)
		require.LessOrEqual(t, j, i)
	}
}

func TestParseDocument_CountyBoardAdverts(t *testing.T) {
	nairobi, err := time.LoadLocation("Africa/Nairobi")
	require.NoError(t, err)
	cases := []struct {
		profile, file, url string
		ref                string
		before, closing    time.Time
		titles             []string
		grades             []string
		positions          []int
		apply              string
	}{
		{
			profile: "nandi-cpsb", file: "nandi-cgn-ncpsb-02-2026.pdf",
			url:     "https://nandi.go.ke/wp-content/uploads/2026/INDENT%20HEALTH%202026.pdf",
			ref:     "CGN/NCPSB/02/2026",
			before:  time.Date(2026, 5, 20, 9, 0, 0, 0, nairobi),
			closing: time.Date(2026, 5, 29, 15, 30, 0, 0, nairobi),
			titles: []string{
				"CHIEF MEDICAL SPECIALIST",
				"MEDICAL SPECIALIST I",
				"SENIOR DEPUTY DIRECTOR OF PHARMACEUTICAL SERVICES II / CHIEF PHARMACEUTICAL SPECIALIST",
				"DEPUTY CHIEF PHARMACIST",
			},
			grades:    []string{"CPSB 02", "CPSB 04", "CPSB 02", "CPSB 04"},
			positions: []int{2, 5, 2, 2},
			apply:     "Nandi County Public Service Board, Kapsabet",
		},
		{
			profile: "meru-cpsb", file: "meru-mcpsb-07-2026.pdf",
			url:     "https://meru.go.ke/assets/file/ed86b155-external-job-advertisement-in-meru-c.pdf",
			ref:     "MCPSB-07-2026",
			before:  time.Date(2026, 7, 20, 9, 0, 0, 0, nairobi),
			closing: time.Date(2026, 7, 28, 23, 59, 0, 0, nairobi),
			titles: []string{
				"DEPUTY DIRECTOR SPECIAL PROGRAMS AND SOCIAL WELFARE",
				"DEPUTY DIRECTOR OF PROTOCAL AND EVENTS",
				"DIRECTOR MONITORING AND EVALUATION",
				"DEPUTY DIRECTOR MONITORING AND EVALUATION",
				"DIRECTOR ADMINISTRATION",
				"DEPUTY DIRECTOR ADMINISTRATION",
				"DIRECTOR RESEARCH AND STRATEGY",
				"DEPUTY DIRECTOR RESEARCH AND STRATEGY",
			},
			grades:    []string{"Q/R", "Q/R", "R", "Q/R", "R", "Q/R", "R", "Q/R"},
			positions: []int{1, 1, 1, 1, 1, 1, 1, 1},
			apply:     "recruitment.merucountypublicserviceboard.or.ke",
		},
		{
			profile: "kutrrh", file: "kutrrh-empanelled-specialists-2026-11.pdf",
			url:     "https://www.kutrrh.go.ke/wp-content/uploads/2026/11/Job-Person-Specifications-for-Advertised-Empannelled-positions-Nov-2026.pdf",
			ref:     "V-EMP-26-2026",
			before:  time.Date(2026, 11, 20, 9, 0, 0, 0, nairobi),
			closing: time.Date(2026, 11, 30, 23, 59, 0, 0, nairobi),
			titles: []string{
				"Rheumatologist",
				"Obstetrician & Gynaecologist",
				"Neurosurgeon",
				"Adult Infectious Disease Specialist",
				"Cardiologist",
			},
			grades:    []string{"", "", "", "", ""},
			positions: []int{1, 1, 1, 1, 1},
			apply:     "https://recruitment.kutrrh.go.ke/",
		},
	}
	for _, tc := range cases {
		t.Run(tc.profile, func(t *testing.T) {
			p := mustProfile(t, tc.profile)
			pages := recordedPages(t, p, tc.file)

			doc := parseDocument(pages, tc.url, p, tc.before)

			require.Equal(t, tc.ref, doc.AdvertRef)
			var titles, grades []string
			var positions []int
			for _, post := range doc.Posts {
				titles = append(titles, post.Title)
				grades = append(grades, post.Grade)
				positions = append(positions, post.Positions)
				require.Empty(t, post.Problem, post.Number)
				require.Equal(t, tc.closing, post.Closing, post.Number)
				require.Equal(t, p.Employer, post.Employer)
				require.Contains(t, post.Description, "**Duties**", post.Number)
				require.Contains(t, post.Description, "**Requirements**", post.Number)
				require.Contains(t, post.HowToApply, tc.apply, post.Number)
				require.True(t, strings.HasPrefix(post.ExternalID, tc.profile+":"+tc.ref+":"), post.ExternalID)
			}
			require.Equal(t, tc.titles, titles)
			require.Equal(t, tc.grades, grades)
			require.Equal(t, tc.positions, positions)

			late := parseDocument(pages, tc.url, p, tc.closing.Add(time.Minute))
			require.Equal(t, map[string]int{ProblemExpired: len(tc.titles)}, problems(late))
		})
	}
}

// Numbered department headings are sections, not posts; post numbers
// restart in each department, so their keys carry the department's name.
func TestParseDocument_NumberedDepartmentsAreSections(t *testing.T) {
	p := mustProfile(t, "nandi-cpsb")
	duties := "Duties and responsibilities\n" + strings.Repeat("a) Maintain county records and registers accurately.\n", 4)
	text := "COUNTY PUBLIC SERVICE BOARD invites applications from qualified persons.\n" +
		"1. DEPARTMENT OF HEALTH AND SANITATION\n" +
		"1. CLINICAL OFFICER, JOB GROUP ‘K’ (2 POSTS)\n" + duties +
		"2. DEPARTMENT OF TRANSPORT AND PUBLIC WORKS\n" +
		"1. DRIVER III, JOB GROUP ‘D’ (4 POSTS)\n" + duties +
		"Interested candidates should apply on or before 15th June, 2026.\n"
	nairobi, err := time.LoadLocation("Africa/Nairobi")
	require.NoError(t, err)

	doc := parseDocument([]string{text}, "https://nandi.go.ke/wp-content/uploads/2026/06/a.pdf", p, time.Date(2026, 6, 1, 0, 0, 0, 0, nairobi))

	require.Len(t, doc.Posts, 2)
	require.Equal(t, "CLINICAL OFFICER", doc.Posts[0].Title)
	require.Equal(t, "Nandi County Department of Health and Sanitation", doc.Posts[0].Employer)
	require.Equal(t, "nandi-cpsb:a:health-and-sanitation.1", doc.Posts[0].ExternalID)
	require.Equal(t, "DRIVER III", doc.Posts[1].Title)
	require.Equal(t, "Nandi County Department of Transport and Public Works", doc.Posts[1].Employer)
	require.Equal(t, "nandi-cpsb:a:transport-and-public-works.1", doc.Posts[1].ExternalID)
	require.Equal(t, 4, doc.Posts[1].Positions)
	for _, post := range doc.Posts {
		require.Empty(t, post.Problem, post.Number)
	}
}

// A re-upload that lists the departments in another order keeps every
// post's lineage key: keys carry the department's name, not its position.
func TestParseDocument_ReorderedDepartmentsKeepTheirKeys(t *testing.T) {
	p := mustProfile(t, "nandi-cpsb")
	duties := "Duties and responsibilities\n" + strings.Repeat("a) Maintain county records and registers accurately.\n", 4)
	health := "DEPARTMENT OF HEALTH AND SANITATION\n1. CLINICAL OFFICER, JOB GROUP ‘K’ (2 POSTS)\n" + duties
	works := "DEPARTMENT OF TRANSPORT AND PUBLIC WORKS\n1. DRIVER III, JOB GROUP ‘D’ (4 POSTS)\n" + duties
	build := func(first, second string) string {
		return "COUNTY PUBLIC SERVICE BOARD invites applications.\n1. " + first + "2. " + second +
			"Interested candidates should apply on or before 15th June, 2026.\n"
	}
	nairobi, err := time.LoadLocation("Africa/Nairobi")
	require.NoError(t, err)
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, nairobi)
	keys := func(text string) map[string]string {
		doc := parseDocument([]string{text}, "https://nandi.go.ke/wp-content/uploads/2026/06/a.pdf", p, now)
		out := map[string]string{}
		for _, post := range doc.Posts {
			require.Empty(t, post.Problem, post.Title)
			out[post.Title] = post.ExternalID
		}
		return out
	}

	original, reordered := keys(build(health, works)), keys(build(works, health))

	require.Len(t, original, 2)
	require.Equal(t, original, reordered)
}

func TestSectionKey(t *testing.T) {
	require.Equal(t, "health-and-sanitation", sectionKey("Nandi County Department of Health and Sanitation"))
	require.Equal(t, "trade-tourism-and-enterprise-development", sectionKey("DEPARTMENT OF TRADE, TOURISM AND ENTERPRISE DEVELOPMENT"))
	require.Equal(t, "office-of-the-governor", sectionKey("Office of the Governor"))
	require.Empty(t, sectionKey(""))
}
