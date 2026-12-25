package cv

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/roles"
)

func scoreSample(c sampleCV) *CVStrengthReport {
	return NewScorer().Score(context.Background(), c.text, c.fields, c.role)
}

func adviceText(r *CVStrengthReport) string {
	var b strings.Builder
	for _, f := range r.PriorityFixes {
		b.WriteString(f.Title + "\n" + f.Why + "\n" + strings.Join(f.Suggestions, "\n") + "\n")
	}
	for _, n := range r.NotScored {
		b.WriteString(n.Why + "\n")
	}
	return strings.ToLower(b.String())
}

// A CV that shows its job well is never scored as a poor match for it, and
// what it is told to add belongs to that job.
func TestScore_GoodCVsSuitTheirOwnJob(t *testing.T) {
	missing := map[string][]string{
		"nurse":             {"giving medicines", "mother and child health"},
		"software engineer": {"designing systems", "working in a team"},
		"driver":            {"looking after passengers or customers"},
		"cook":              {"preparing ingredients"},
		"farm worker":       {"fertiliser and soil care", "farm records", "leading farm workers"},
		"teacher":           {"the curriculum you teach", "using computers in class"},
	}
	for _, c := range sampleCVs {
		t.Run(c.name, func(t *testing.T) {
			r := scoreSample(c)
			require.GreaterOrEqual(t, r.OverallScore, 80)
			require.GreaterOrEqual(t, r.Components.RoleFit, 80)
			require.Equal(t, c.role, r.TargetRole)
			if c.name == "unknown role" {
				return // TestScore_UnknownRoleIsLeftOut
			}
			require.Empty(t, r.NotScored)
			require.Equal(t, c.name, r.RoleFamily)
			require.GreaterOrEqual(t, r.Components.Keywords, 80)
			fix := findFix(r.PriorityFixes, "add-keywords")
			require.NotNil(t, fix)
			require.Equal(t, missing[c.name], fix.Suggestions)
			require.Equal(t, "low", fix.Impact)
			require.False(t, fix.AutoApplicable, "only the person knows whether it is true")
			require.Contains(t, fix.Title, "if they are true for you")
			require.Contains(t, fix.Why, "Add only the ones that are true for you")
		})
	}
}

// A job we know nothing about is never measured with another job's words:
// the part is left out of the score and the report says why.
func TestScore_UnknownRoleIsLeftOut(t *testing.T) {
	c := sampleNamed("unknown role")
	r := scoreSample(c)
	require.Empty(t, r.RoleFamily)
	require.Len(t, r.NotScored, 1)
	require.Equal(t, partKeywords, r.NotScored[0].Component)
	require.Contains(t, r.NotScored[0].Why, "Falconer")
	require.Nil(t, findFix(r.PriorityFixes, "add-keywords"))
	require.Equal(t, 80, r.Components.RoleFit, "the last job has the same title")

	// Nothing on the CV names the job: fit is not judged either.
	c.role = "Glassblower"
	r = scoreSample(c)
	require.Len(t, r.NotScored, 2)
	require.Nil(t, findFix(r.PriorityFixes, "tighten-role-fit"))
	require.Equal(t, weightedOverall(r.Components, r.NotScored), r.OverallScore)

	c.role, c.fields = "", &extraction.CVFields{WorkHistory: c.fields.WorkHistory}
	r = scoreSample(c)
	require.Equal(t, whyNoRole, r.NotScored[0].Why)
}

func TestScore_WeakCVsStayLow(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		maxOverall, maxFit, maxWord int
	}{
		{"weak nurse", 40, 40, 10},
		{"weak driver", 30, 10, 10},
		{"software engineer who wants to be a nurse", 60, 20, 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var c sampleCV
			for _, w := range weakCVs {
				if w.name == tc.name {
					c = w
				}
			}
			r := scoreSample(c)
			require.Empty(t, r.NotScored)
			require.LessOrEqual(t, r.OverallScore, tc.maxOverall)
			require.LessOrEqual(t, r.Components.RoleFit, tc.maxFit)
			require.LessOrEqual(t, r.Components.Keywords, tc.maxWord)
			require.Equal(t, "high", findFix(r.PriorityFixes, "add-keywords").Impact)
			require.NotNil(t, findFix(r.PriorityFixes, "tighten-role-fit"))
		})
	}
}

// An unknown job does not lift a weak CV.
func TestScore_WeakCVForAnUnknownRoleStaysLow(t *testing.T) {
	r := NewScorer().Score(context.Background(), "Ana. I want to work. I learn fast.", &extraction.CVFields{}, "Falconer")
	require.LessOrEqual(t, r.OverallScore, 45)
}

// Plain words, for every sample, strong and weak.
func TestAdvice_HasNoJargon(t *testing.T) {
	for _, c := range append(append([]sampleCV{}, sampleCVs...), weakCVs...) {
		r := scoreSample(c)
		page := strings.ToLower(RenderMatchAwareHTML(BuildMatchAwareReport(r, c.text, []MatchedJob{{Title: c.role, Snippet: c.text, Score: 0.8}})))
		for _, w := range []string{
			"embedding", "job family", "ats filter", "ats parser", "parser", "keyword", "bullet", "role alignment",
			"stakeholder", "cross-functional", "project management", "match engine", "pattern-matching",
		} {
			require.NotContains(t, adviceText(r), w, c.name)
			require.NotContains(t, page, w, c.name)
		}
	}
}

// Both reports say the same: the email body and the attached page.
func TestReports_EmailAndPageAgree(t *testing.T) {
	for _, c := range append(append([]sampleCV{}, sampleCVs...), weakCVs...) {
		r := BuildMatchAwareReport(scoreSample(c), c.text, nil)
		for _, out := range []string{RenderMatchAwareHTML(r), RenderMatchAwareEmailHTML(r)} {
			for _, row := range partRows(r.Overall) {
				require.Contains(t, out, ">"+row.label+"<", c.name)
				require.Contains(t, out, ">"+row.score+"<", c.name)
			}
			for _, f := range r.Overall.PriorityFixes {
				require.Contains(t, out, impactLabel(f.Impact))
				require.Contains(t, out, strings.Split(f.Title, "\"")[0], c.name)
			}
			require.Equal(t, len(r.Overall.NotScored), strings.Count(out, "not scored."), c.name)
		}
	}
	empty := BuildMatchAwareReport(&CVStrengthReport{OverallScore: 100}, "", nil)
	require.Contains(t, RenderMatchAwareHTML(empty), nothingToChange)
	require.Contains(t, RenderMatchAwareEmailHTML(empty), nothingToChange)
}

func TestOccupationOf(t *testing.T) {
	for title, want := range map[string]string{
		"Registered nurse":                       "nurse",
		"Nurse Manager":                          "nurse",
		"Director of Nursing":                    "nurse",
		"Auxiliary nurse":                        "nurse",
		"Muuguzi":                                "nurse",
		"Full Stack Developer":                   "software engineer",
		"Senior Software Engineer":               "software engineer",
		"Site Reliability Engineer":              "cloud and systems engineer",
		"Solutions Architect":                    "cloud and systems engineer",
		"Machine Learning Engineer":              "data analyst",
		"Product Designer":                       "designer",
		"Growth Marketing Manager":               "marketing officer",
		"Regional Sales Manager":                 "sales representative",
		"Medical Sales Representative":           "sales representative",
		"Accountant - Retail":                    "accountant",
		"VP of Engineering":                      "manager",
		"Chief Operating Officer":                "manager",
		"TRUCK DRIVER (Long Haul / Heavy Goods)": "driver",
		"Dereva":                                 "driver",
		"Hospital Driver":                        "driver",
		"Kitchen cleaner":                        "cleaner",
		"Cook / Cleaner":                         "cook",
		"Pastry Chef":                            "cook",
		"Chef de projet":                         "project or programme officer",
		"Watchman":                               "security guard",
		"Security":                               "security guard",
		"Housegirl":                              "house help",
		"Shamba boy":                             "farm worker",
		"Farm Manager":                           "farm worker",
		"Primary school teacher":                 "teacher",
		"Site Engineer":                          "civil engineer",
		"Architect":                              "civil engineer",
		"Data entry clerk":                       "office administrator",
		"Falconer":                               "",
		"Engineer":                               "",
		"Principal Engineer, Product Security":   "",
		"Product Builder":                        "",
		"Graduate trainee":                       "",
		"":                                       "",
	} {
		got := ""
		if o := occupationOf(title); o != nil {
			got = o.name
		}
		require.Equal(t, want, got, title)
	}
}

// Every occupation the site knows by its everyday names has its own words,
// except those listed here, which are left out of the score.
func TestOccupationOf_CoversTheRolesVocabulary(t *testing.T) {
	unknown := map[string]bool{"soldier": true, "police officer": true, "seafarer": true, "pilot": true}
	for _, names := range roles.Occupations() {
		for _, n := range names {
			require.Equal(t, !unknown[names[0]], occupationOf(n) != nil, n)
		}
	}
}

func TestOccupations_AreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, o := range occupations {
		require.False(t, seen[o.name], o.name)
		seen[o.name] = true
		require.GreaterOrEqual(t, len(o.topics), 8, o.name)
		require.NotEmpty(t, o.verbs, o.name)
		require.NotEmpty(t, o.before, o.name)
		require.Regexp(t, `\d`, o.after, o.name+": the example shows a number")
		for i, p := range o.topicPhrases {
			require.NotEmpty(t, p, o.topics[i].name)
		}
		for _, t2 := range o.topics {
			require.NotRegexp(t, `\*[^|]`, t2.words, "a star only ends a word")
		}
	}
}

// Words are whole words: "go" is not in "good", nor "rest" in "interest".
func TestCover_MatchesWholeWords(t *testing.T) {
	o := occupationOf("Software engineer")
	found, _ := o.cover(normaliseWords("I am good, interested and rapid"))
	require.Empty(t, found)
	found, _ = o.cover(normaliseWords("Golang, C++, node.js and CI/CD"))
	require.Equal(t, []string{"the programming languages you use", "frameworks", "automatic builds and releases"}, found)
}

// A CV in another language is judged on what can be read from it, and the
// rest is left out.
func TestScore_CVInAnotherLanguage(t *testing.T) {
	text := `Infirmière diplômée avec sept ans d'expérience dans les hôpitaux et les centres de santé communautaires.
Compétences : soins des plaies, prévention des infections, vaccination, dossiers des patients et travail en équipe.
Expérience professionnelle : infirmière à l'hôpital général depuis 2019, où je m'occupe de vingt patients par jour
et je forme les nouvelles infirmières du service. Auparavant, infirmière au centre de santé du quartier.
Formation : diplôme d'État d'infirmière obtenu en 2016 à l'école de soins infirmiers de la ville.`
	r := NewScorer().Score(context.Background(), text, &extraction.CVFields{
		CurrentTitle: "Nurse", StrongSkills: []string{"wound care"}, Education: "State diploma in nursing",
		WorkHistory: []extraction.WorkHistoryEntry{{Title: "Nurse", Company: "General hospital", Summary: "Je m'occupe de vingt patients par jour."}},
	}, "Nurse")
	var left []string
	for _, n := range r.NotScored {
		left = append(left, n.Component)
		require.Equal(t, whyNotEnglish, n.Why)
	}
	require.Equal(t, []string{partKeywords, partImpact, partClarity}, left)
	require.Equal(t, 100, r.Components.ATS)
	require.Equal(t, 100, r.Components.RoleFit)
	require.Empty(t, r.PriorityFixes)
}

// Jobs listed with nothing said about them get told to say something.
func TestScore_JobsWithoutDescriptions(t *testing.T) {
	c := nurseCV
	c.fields = &extraction.CVFields{WorkHistory: []extraction.WorkHistoryEntry{{Title: "Nurse", Company: "City General Hospital"}}}
	require.NotNil(t, findFix(scoreSample(c).PriorityFixes, "describe-work"))
}

// What a CV shares with an advert leaves out the words every advert has.
func TestKeywordJobFit_IgnoresFiller(t *testing.T) {
	fit, shared := keywordJobFit(nurseCV.text, "Nurse. We are looking for a candidate with experience in triage, wound care and surgery. Apply with your skills.", "Nurse")
	require.Equal(t, []string{"nurse", "triage", "wound", "care"}, shared)
	require.Equal(t, 85, fit)
}
