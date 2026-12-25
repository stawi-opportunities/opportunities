package cv

import (
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/RadhiFadlillah/whatlanggo"

	"github.com/stawi-opportunities/opportunities/pkg/extraction"
	"github.com/stawi-opportunities/opportunities/pkg/opportunity"
	"github.com/stawi-opportunities/opportunities/pkg/roles"
)

// topic is one thing employers ask for in a job, and the words that show it.
type topic struct{ name, words string }

type topics []topic

// occupation is one kind of job: the titles that name it and what
// employers ask for in it.
type occupation struct {
	// name completes "adverts for … jobs".
	name   string
	titles string
	topics topics
	// verbs, before and after word the advice in the job's own terms.
	verbs, before, after string
	// fallback occupations are read only from a title that names no other.
	fallback bool

	titlePhrases []phrase
	topicPhrases [][]phrase
}

// phrase is a normalised run of words; open matches any ending of the last,
// whole only text that is nothing else.
type phrase struct {
	text        string
	open, whole bool
}

func parsePhrases(lists ...string) []phrase {
	var out []phrase
	for _, list := range lists {
		for _, p := range strings.Split(list, "|") {
			open, whole := strings.HasSuffix(p, "*"), strings.HasPrefix(p, "=")
			if n := strings.TrimSpace(normaliseWords(p)); n != "" {
				out = append(out, phrase{text: n, open: open, whole: whole})
			}
		}
	}
	return out
}

func init() {
	for _, o := range occupations {
		// The other names job seekers use, English and Swahili. A name the
		// group shares with another occupation keeps the first one's.
		for _, names := range roles.Occupations() {
			for _, t := range strings.Split(o.titles+"|"+o.name, "|") {
				if t == names[0] {
					o.titles += "|" + strings.Join(names, "|")
					break
				}
			}
		}
		o.titlePhrases = parsePhrases(o.titles)
		for _, t := range o.topics {
			o.topicPhrases = append(o.topicPhrases, parsePhrases(t.name, t.words))
		}
	}
}

// normaliseWords lower-cases s and leaves single spaces between its words,
// with one at each end, so " go " finds the word and not "good". "+" and
// "#" stay for C++ and C#; "ci/cd" and "node.js" become "ci cd", "node js".
func normaliseWords(s string) string {
	words := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsNumber(r) && !unicode.Is(unicode.Mn, r) && r != '+' && r != '#'
	})
	return " " + strings.Join(words, " ") + " "
}

// in reports whether the phrase is in words (normaliseWords form).
func (p phrase) in(words string) bool { return p.lastIndex(words) >= 0 }

func (p phrase) lastIndex(words string) int {
	switch {
	case p.whole && words != " "+p.text+" ":
		return -1
	case p.open:
		return strings.LastIndex(words, " "+p.text)
	}
	return strings.LastIndex(words, " "+p.text+" ")
}

// titleParts splits a title where a second thought starts: "Truck Driver
// (Heavy Goods)", "Accountant - Retail", "Cook / Cleaner", "Nurse at ...".
var titleParts = regexp.MustCompile(`\s+[-–—]+\s+|[,;:|/()\[\]•·\n]+|\s(?i:at|for|in|with)\s`)

// occupationOf returns the occupation a job title names, or nil when it
// names none we know. In the first part of the title that names one, the
// longest name wins, then the last: the head word of an English title comes
// last ("hospital kitchen cleaner" is a cleaner).
func occupationOf(title string) *occupation {
	parts := titleParts.Split(title, -1)
	for _, fallback := range []bool{false, true} {
		for _, part := range append(parts, title) {
			words := normaliseWords(part)
			var best *occupation
			bestLen, bestPos := 0, -1
			for _, o := range occupations {
				if o.fallback != fallback {
					continue
				}
				for _, p := range o.titlePhrases {
					pos, length := p.lastIndex(words), strings.Count(p.text, " ")+1
					if pos < 0 || length < bestLen || (length == bestLen && pos <= bestPos) {
						continue
					}
					best, bestLen, bestPos = o, length, pos
				}
			}
			if best != nil {
				return best
			}
		}
	}
	return nil
}

// namedIn reports whether a title names the occupation, also beside another.
func (o *occupation) namedIn(title string) bool {
	words := normaliseWords(title)
	return slices.ContainsFunc(o.titlePhrases, func(p phrase) bool { return p.in(words) })
}

// cover splits the occupation's topics into those the words show and those
// they do not.
func (o *occupation) cover(words string) (found, missing []string) {
	for i, t := range o.topics {
		if slices.ContainsFunc(o.topicPhrases[i], func(p phrase) bool { return p.in(words) }) {
			found = append(found, t.name)
		} else {
			missing = append(missing, t.name)
		}
	}
	return found, missing
}

// topicShare is the share of an occupation's topics a complete CV shows:
// nobody does every part of a job, so full marks do not need every topic.
const topicShare = 0.8

// topicScore is 0-100 for found of total topics.
func topicScore(found, total int) int {
	if total == 0 {
		return 0
	}
	return clamp(int(float64(found)*100/(topicShare*float64(total))+0.5), 0, 100)
}

// cvEvidence is everything the CV says the person has done or learnt, as
// normalised words: the text, and the skills, jobs and schools filled in on
// the CV page.
func cvEvidence(cvText string, f *extraction.CVFields) string {
	parts := []string{cvText}
	if f != nil {
		parts = append(parts, f.Bio, f.Education)
		for _, list := range [][]string{f.StrongSkills, f.WorkingSkills, f.ToolsFrameworks, f.Certifications} {
			parts = append(parts, list...)
		}
		for _, w := range f.WorkHistory {
			parts = append(parts, w.Title, w.Summary)
		}
		for _, e := range f.EducationHistory {
			parts = append(parts, e.Degree, e.Field, e.Notes)
		}
	}
	return normaliseWords(strings.Join(parts, "\n"))
}

// genericTitleWords say how senior a job is or how it is done, not what it is.
var genericTitleWords = map[string]bool{
	"senior": true, "junior": true, "mid": true, "level": true, "lead": true, "head": true, "chief": true,
	"assistant": true, "officer": true, "manager": true, "supervisor": true, "trainee": true, "intern": true,
	"internship": true, "graduate": true, "experienced": true, "qualified": true, "registered": true,
	"certified": true, "professional": true, "specialist": true, "worker": true, "any": true, "job": true,
	"jobs": true, "work": true, "role": true, "roles": true, "position": true, "positions": true, "part": true,
	"full": true, "time": true, "remote": true, "engineer": true, "technician": true, "operator": true, "agent": true,
	"associate": true, "staff": true, "service": true, "services": true, "team": true, "member": true, "executive": true, "and": true, "the": true, "for": true, "with": true, "of": true,
}

// sharesTitleWord reports whether two titles share a word that says what
// the job is.
func sharesTitleWord(a, b string) bool {
	bw := normaliseWords(b)
	for _, w := range strings.Fields(normaliseWords(a)) {
		if len([]rune(w)) >= 3 && !genericTitleWords[w] && strings.Contains(bw, " "+w+" ") {
			return true
		}
	}
	return false
}

func sameCategory(a, b string) bool {
	ca := opportunity.ClassifyCategory("job", a)
	return ca != "" && ca != "management" && ca == opportunity.ClassifyCategory("job", b)
}

// minLanguageRunes is the shortest text whose language can be told.
const minLanguageRunes = 200

// readsAsEnglish is false only when the CV is clearly in another language:
// the word checks know English alone.
func readsAsEnglish(cvText string) bool {
	if len([]rune(cvText)) < minLanguageRunes {
		return true
	}
	info := whatlanggo.Detect(cvText)
	return info.Lang == whatlanggo.Eng || !info.IsReliable()
}
