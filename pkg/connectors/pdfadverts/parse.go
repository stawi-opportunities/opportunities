package pdfadverts

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// Post problems: why a post found in a document is not emitted. Each is a
// low-cardinality metric outcome.
const (
	ProblemNoTitle        = "no_title"
	ProblemNoClosingDate  = "no_closing_date"
	ProblemClosingTooFar  = "closing_date_out_of_range"
	ProblemExpired        = "expired"
	ProblemShortBody      = "short_body"
	ProblemDuplicateKey   = "duplicate_number"
	minDescriptionLetters = 120
	// maxClosingAhead: a closing date further out is a misread.
	maxClosingAhead = 365 * 24 * time.Hour
	// maxHeading caps a post heading; a heading pattern that matched inside
	// a paragraph would otherwise swallow it.
	maxHeading = 400
	// maxTitle caps a title.
	maxTitle = 160
	// scannedLetters: a document with fewer letters than this over all its
	// pages has no usable text layer (a scan).
	scannedLetters = 200
	// maxExternalID: a longer readable id is replaced by a hash.
	maxExternalID = 120
	// maxEmployerWords and maxEmployer bound an employer run: a run of
	// capitals with no end (a hostile or broken document) must not swallow
	// the posts after it or cost a scan of the rest of the text.
	maxEmployerWords = 16
	maxEmployer      = 200
)

// Post is one post read from an advert document.
type Post struct {
	// ExternalID is the post's lineage key: profile id, advert reference
	// and post number. It is stable across re-crawls of the document.
	ExternalID  string
	Number      string
	Page        int
	Title       string
	Employer    string
	Industry    string
	Location    string
	Grade       string
	Reference   string
	Positions   int
	Contract    bool
	Salary      string
	Description string
	HowToApply  string
	Closing     time.Time
	// Problem is why the post is not emitted ("" when it is).
	Problem string
}

// Document is what one advert PDF yielded.
type Document struct {
	URL       string
	AdvertRef string
	Scanned   bool
	Posts     []Post
}

type span struct{ start, end int }

type marker struct {
	start, end int // the heading match
	section    bool
	sub        int // index of the section rule, for a section
	number     string
	employer   string
}

// parseDocument splits a document's pages into posts. It is pure: the same
// pages, URL, profile and clock always give the same posts.
func parseDocument(pages []string, docURL string, p *Profile, now time.Time) Document {
	doc := Document{URL: docURL}
	text, pageStarts := cleanPages(pages, p)
	if countLetters(text) < scannedLetters {
		doc.Scanned = true
		return doc
	}
	doc.AdvertRef = advertRef(text, docURL, p)

	region := span{0, len(text)}
	if p.c.start != nil {
		if m := p.c.start.FindStringIndex(text); m != nil {
			region.start = m[0]
		}
	}
	var marks []marker
	for _, m := range p.c.post.FindAllStringSubmatchIndex(text[region.start:], -1) {
		n, end := p.c.numberIdx, m[1]
		if m[2*n] < 0 {
			continue // an optional number group that did not take part
		}
		if h := p.c.headingIdx; h >= 0 && m[2*h] >= 0 {
			end = m[2*h]
		}
		if p.c.notHeading != nil {
			head := text[region.start+end:]
			if p.c.notHeading.MatchString(head[:runeStart(head, min(len(head), maxHeading))]) {
				continue
			}
		}
		marks = append(marks, marker{
			start: region.start + m[0], end: region.start + end,
			number: strings.Join(strings.Fields(text[region.start+m[2*n]:region.start+m[2*n+1]]), ""),
		})
	}
	if len(marks) == 0 {
		return doc
	}
	if p.c.tail != nil {
		if m := p.c.tail.FindStringIndex(text[marks[0].end:]); m != nil {
			region.end = marks[0].end + m[0]
		}
	}
	tailText := text[region.end:]
	for ri, rule := range p.c.sections {
		for _, m := range rule.re.FindAllStringSubmatchIndex(text[region.start:region.end], -1) {
			s, e := region.start+m[0], region.start+m[1]
			from := e
			if g := rule.employerIdx; g >= 0 && m[2*g] >= 0 {
				from = region.start + m[2*g]
			}
			emp, n := upperRun(text[from:])
			if emp != "" && rule.prefix != "" {
				emp = rule.prefix + emp
			}
			// The heading ends with the employer: whatever the pattern
			// matched past it (a label) belongs to the preamble.
			marks = append(marks, marker{start: s, end: from + n, section: true, sub: ri, employer: emp})
		}
	}
	kept := marks[:0]
	for _, m := range marks {
		if m.start < region.end {
			kept = append(kept, m)
		}
	}
	// By position; at one position a post wins over a section, and an
	// earlier section rule over a later one.
	sort.SliceStable(kept, func(i, j int) bool {
		a, b := kept[i], kept[j]
		if a.start != b.start {
			return a.start < b.start
		}
		if a.section != b.section {
			return !a.section
		}
		return a.sub < b.sub
	})
	marks = kept[:0]
	for _, m := range kept {
		if len(marks) > 0 && m.start < marks[len(marks)-1].end {
			prev := &marks[len(marks)-1]
			if m.section || !prev.section {
				// A heading inside the previous one (two rules matching
				// the same heading) is not a new mark.
				continue
			}
			// A post never disappears into a section heading that ran
			// on: the section ends where the post starts.
			prev.end = m.start
		}
		marks = append(marks, m)
	}

	docClosing := ""
	if p.c.closingDate != nil {
		if m := p.c.closingDate.FindStringSubmatch(text); m != nil {
			docClosing = m[1]
		}
	}
	docApply := cleanValue(tailText, p.PreserveLines)

	type sectionState struct {
		employer string
		fields   map[string]string
	}
	var top, section sectionState
	topKey := ""
	seen := map[string]int{}
	for i, m := range marks {
		next := region.end
		if i+1 < len(marks) {
			next = marks[i+1].start
		}
		if m.section {
			rule := p.c.sections[m.sub]
			_, fields := parseLabels(text[m.end:max(next, m.end)], p)
			if !rule.sub {
				topKey = sectionKey(m.employer)
				top = sectionState{employer: m.employer, fields: fields}
				section = top
				continue
			}
			emp := m.employer
			if rule.qualify != nil {
				if q := rule.qualify.FindStringSubmatch(top.employer); q != nil {
					if prefix := strings.TrimSpace(q[1]); !strings.HasPrefix(emp, prefix) {
						emp = prefix + " " + emp
					}
				}
			}
			merged := maps.Clone(top.fields)
			if merged == nil {
				merged = map[string]string{}
			}
			maps.Copy(merged, fields)
			section = sectionState{employer: emp, fields: merged}
			continue
		}
		post := readPost(text[m.end:max(next, m.end)], p)
		post.Number = m.number
		post.Page = pageOf(pageStarts, m.start)
		post.Employer = firstNonEmpty(employerCase(section.employer), p.Employer)
		post.Industry = p.Industry
		for _, r := range p.c.industry {
			if section.employer != "" && r.re.MatchString(section.employer) {
				post.Industry = r.industry
				break
			}
		}
		closingRaw := firstNonEmpty(post.fields[fieldClosing], section.fields[fieldClosing], docClosing)
		apply := firstNonEmpty(post.fields[fieldApply], section.fields[fieldApply], docApply)
		if note := section.fields[fieldNote]; note != "" && post.fields[fieldNote] == "" {
			post.fields[fieldNote] = note
		}
		post.Description = describe(post.intro, post.fields)
		post.Salary = post.fields[fieldSalary]
		post.Location = firstNonEmpty(post.fields[fieldLocation], p.Location)
		if post.Grade == "" && p.c.grade != nil {
			if g := p.c.grade.FindStringSubmatch(post.Salary); g != nil {
				post.Grade = clean(g[1])
			}
		}
		post.HowToApply = howToApply(apply, closingRaw)

		key := post.Number
		if p.Post.PerSection && topKey != "" {
			key = topKey + "." + key
		}
		seen[key]++
		if seen[key] > 1 {
			key += "~" + strconv.Itoa(seen[key])
			post.Problem = ProblemDuplicateKey
		}
		post.ExternalID = externalID(p.ID, doc.AdvertRef, key)

		if t, ok := parseClosingDate(closingRaw, p.c.loc); ok {
			post.Closing = t
		}
		if post.Problem == "" {
			post.Problem = validate(post.Post, now)
		}
		doc.Posts = append(doc.Posts, post.Post)
	}
	return doc
}

type readResult struct {
	Post
	intro  string
	fields map[string]string
}

// readPost reads one post's heading and fields from its body (the text
// after its heading match, up to the next post or section).
func readPost(body string, p *Profile) readResult {
	headEnd := runeStart(body, min(len(body), maxHeading))
	if p.c.headingEnd != nil {
		if m := p.c.headingEnd.FindStringIndex(body); m != nil {
			headEnd = min(headEnd, m[0])
		}
	}
	for _, l := range p.c.labels {
		if m := l.re.FindStringIndex(body); m != nil {
			headEnd = min(headEnd, m[0])
		}
	}
	heading := clean(body[:headEnd])
	r := readResult{}
	r.intro, r.fields = parseLabels(body[headEnd:], p)
	r.intro = cleanValue(r.intro, p.PreserveLines)

	title := heading
	if p.c.titleCut != nil {
		if m := p.c.titleCut.FindStringIndex(title); m != nil {
			title = title[:m[0]]
		}
	}
	if p.Post.UpperTitle {
		title = upperPrefix(title)
	}
	r.Title = trimTitle(title)
	if p.c.positions != nil {
		if m := p.c.positions.FindStringSubmatch(heading); m != nil {
			r.Positions, _ = strconv.Atoi(strings.TrimSpace(m[1]))
		}
	}
	if p.c.grade != nil {
		if m := p.c.grade.FindStringSubmatch(heading); m != nil {
			r.Grade = clean(m[1])
		}
	}
	if p.c.reference != nil {
		if m := p.c.reference.FindStringSubmatch(heading); m != nil {
			r.Reference = clean(m[1])
		}
	}
	r.Contract = p.c.contract != nil && p.c.contract.MatchString(heading)
	return r
}

// parseLabels splits s at every label: each label's value runs to the next
// label. The text before the first label is returned as lead. A field
// labelled twice keeps both values.
func parseLabels(s string, p *Profile) (lead string, fields map[string]string) {
	type hit struct {
		start, end int
		field      string
	}
	var hits []hit
	for _, l := range p.c.labels {
		for _, m := range l.re.FindAllStringIndex(s, -1) {
			hits = append(hits, hit{m[0], m[1], l.field})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].start < hits[j].start })
	fields = map[string]string{}
	pos := 0
	var kept []hit
	for _, h := range hits {
		if h.start < pos {
			continue // overlaps the previous label
		}
		kept = append(kept, h)
		pos = h.end
	}
	if len(kept) == 0 {
		return s, fields
	}
	lead = s[:kept[0].start]
	for i, h := range kept {
		end := len(s)
		if i+1 < len(kept) {
			end = kept[i+1].start
		}
		v := cleanValue(s[h.end:end], p.PreserveLines)
		if v == "" {
			continue
		}
		if prev := fields[h.field]; prev != "" {
			v = prev + "\n\n" + v
		}
		fields[h.field] = v
	}
	return lead, fields
}

func validate(p Post, now time.Time) string {
	switch {
	case p.Title == "":
		return ProblemNoTitle
	case p.Closing.IsZero():
		return ProblemNoClosingDate
	case p.Closing.Before(now):
		return ProblemExpired
	case p.Closing.After(now.Add(maxClosingAhead)):
		return ProblemClosingTooFar
	case countLetters(p.Description) < minDescriptionLetters:
		return ProblemShortBody
	}
	return ""
}

// cleanPages drops and strips the profile's noise and joins the pages,
// returning where each page starts in the joined text.
func cleanPages(pages []string, p *Profile) (string, []int) {
	var b strings.Builder
	starts := make([]int, 0, len(pages))
	for _, pg := range pages {
		starts = append(starts, b.Len())
		// Compatibility forms out: ligatures ("ﬁ" in "Qualiﬁcations"),
		// full-width and non-breaking spaces read as their plain letters.
		pg = norm.NFKC.String(pg)
		for _, line := range strings.Split(pg, "\n") {
			drop := false
			for _, re := range p.c.dropLines {
				if re.MatchString(line) {
					drop = true
					break
				}
			}
			if drop {
				continue
			}
			for _, re := range p.c.strip {
				line = re.ReplaceAllString(line, " ")
			}
			b.WriteString(strings.TrimRightFunc(line, unicode.IsSpace))
			b.WriteByte('\n')
		}
	}
	return b.String(), starts
}

// pageOf is the 1-based page holding offset.
func pageOf(starts []int, offset int) int {
	return sort.Search(len(starts), func(i int) bool { return starts[i] > offset })
}

// upperRun reads the employer name that starts s: the run of capitalised
// words up to a word in lower case, a field label, two spaces, or a line
// break (unless the next line carries the name on: "AND ...", or the line
// ended on a colon). It returns the name and how much of s it spans.
func upperRun(s string) (string, int) {
	pos := len(s) - len(strings.TrimLeft(s, " \t\n"))
	start, end := pos, pos
	var words []string
	for pos < len(s) {
		rest := s[pos:]
		w := rest
		if i := strings.IndexFunc(rest, unicode.IsSpace); i >= 0 {
			w = rest[:i]
		}
		if !isUpperWord(w) || isLabelWord(w) || len(words) == maxEmployerWords || pos+len(w)-start > maxEmployer {
			break
		}
		words = append(words, w)
		end = pos + len(w)
		after := s[end:]
		next := strings.TrimLeft(after, " \t\n")
		gap := after[:len(after)-len(next)]
		if next == "" ||
			strings.Contains(gap, "\n") && !strings.HasSuffix(w, ":") && !continues(next) ||
			!strings.Contains(gap, "\n") && len(gap) >= 2 {
			break
		}
		pos = end + len(gap)
	}
	name := strings.Join(words, " ")
	trimmed := strings.TrimRight(balanceBrackets(name), " :,-–")
	end -= len(name) - len(trimmed)
	return trimmed, end
}

// continues reports whether a line carries on an employer name.
func continues(line string) bool {
	for _, w := range []string{"AND ", "OF ", "FOR ", "& "} {
		if strings.HasPrefix(line, w) {
			return true
		}
	}
	return false
}

func isUpperWord(w string) bool {
	letters := 0
	for _, r := range w {
		if unicode.IsLetter(r) {
			letters++
			if !unicode.IsUpper(r) {
				return false
			}
		}
	}
	return letters > 0 || w == "&" || w == "-" || w == "–"
}

// isLabelWord: the first word of a field label is never part of a name.
func isLabelWord(w string) bool {
	switch strings.TrimRight(w, ":") {
	case "APPLICATIONS", "CLOSING", "NOTE", "OTHER", "POST", "POSTS", "ENQUIRIES":
		return true
	}
	return false
}

// upperPrefix keeps the words of s up to the first one with a lower-case
// letter.
func upperPrefix(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		if strings.IndexFunc(w, unicode.IsLower) >= 0 {
			return strings.Join(words[:i], " ")
		}
	}
	return strings.Join(words, " ")
}

// balanceBrackets drops an opening bracket the text never closes, and what
// follows it.
func balanceBrackets(s string) string {
	for strings.Count(s, "(") > strings.Count(s, ")") {
		s = strings.TrimSpace(s[:strings.LastIndex(s, "(")])
	}
	return s
}

var listItem = regexp.MustCompile(`^(?:\(?[a-z]{1,2}\)|\(?[ivx]{1,4}\)|[ivx]{1,4}\.\s|[•●▪◦➢\-–]|\d{1,2}\))\s*`)

// cleanValue tidies a field's text: one paragraph, or lines with list
// markers turned into markdown bullets when lines are preserved.
func cleanValue(s string, preserveLines bool) string {
	if !preserveLines {
		return clean(s)
	}
	var lines []string
	for _, line := range strings.Split(s, "\n") {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			continue
		}
		if listItem.MatchString(line) {
			line = "- " + escapeMarkdown(listItem.ReplaceAllString(line, ""))
		} else {
			line = escapeMarkdown(line)
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

var parenAcronym = regexp.MustCompile(`\(([A-Z][A-Z&]{1,9})\)`)

// employerCase recases a shouted employer name for display, keeping the
// acronyms it spells out in brackets ("(GPAA)").
func employerCase(s string) string {
	if s == "" {
		return ""
	}
	out := domain.DisplayCase(s)
	for _, m := range parenAcronym.FindAllStringSubmatch(s, -1) {
		out = strings.Replace(out, "("+domain.DisplayCase(m[1])+")", m[0], 1)
	}
	return out
}

// clean collapses whitespace.
func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

var markdownSpecial = strings.NewReplacer(`\`, `\\`, "*", `\*`, "_", `\_`, "`", "\\`", "[", `\[`, "]", `\]`, "<", `\<`, ">", `\>`)

func escapeMarkdown(s string) string {
	s = markdownSpecial.Replace(s)
	if strings.HasPrefix(s, "#") {
		s = `\` + s
	}
	return s
}

func trimTitle(s string) string {
	s = balanceBrackets(clean(s))
	s = strings.TrimRight(s, " ,.;:-–—(")
	s = strings.TrimLeft(s, " ,.;:-–—)")
	if countLetters(s) < 3 {
		return ""
	}
	if len(s) > maxTitle {
		s = strings.TrimSpace(s[:runeStart(s, maxTitle)])
	}
	return s
}

// describe composes the public description: the post's own text, then its
// fields under headings.
func describe(intro string, fields map[string]string) string {
	var parts []string
	if intro = strings.TrimSpace(intro); intro != "" {
		parts = append(parts, intro)
	}
	for _, f := range fieldOrder {
		if v := fields[f.field]; v != "" {
			if !strings.Contains(v, "\n") && len(v) < 200 {
				parts = append(parts, "**"+f.title+":** "+escapeIfPlain(v))
			} else {
				parts = append(parts, "**"+f.title+"**\n\n"+escapeIfPlain(v))
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

// escapeIfPlain escapes a one-paragraph value (lines were escaped as they
// were split).
func escapeIfPlain(v string) string {
	if strings.Contains(v, "\n") {
		return v
	}
	if strings.Contains(v, `\*`) || strings.Contains(v, `\_`) {
		return v
	}
	return escapeMarkdown(v)
}

func howToApply(apply, closingRaw string) string {
	var parts []string
	if apply = strings.TrimSpace(apply); apply != "" {
		parts = append(parts, escapeIfPlain(apply))
	}
	if c := clean(closingRaw); c != "" {
		parts = append(parts, "**Closing date:** "+escapeMarkdown(c))
	}
	return strings.Join(parts, "\n\n")
}

// sectionKey is a section's name as a lineage key part ("Nandi County
// Department of Health and Sanitation" → "health-and-sanitation"): the
// name, not the section's position, so a re-upload with its departments
// reordered keeps every post's key.
func sectionKey(employer string) string {
	name := strings.ToLower(employer)
	if i := strings.Index(name, "department of "); i >= 0 {
		name = name[i+len("department of "):]
	}
	var b strings.Builder
	dash := false
	for _, r := range name {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			b.WriteRune(r)
			dash = false
		default:
			dash = true
		}
	}
	return b.String()
}

// runeStart moves a byte offset back to the start of the rune it falls in,
// so a cut never splits a UTF-8 sequence.
func runeStart(s string, i int) int {
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

func countLetters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

var refUnsafe = regexp.MustCompile(`[^A-Za-z0-9._/-]+`)

// advertRef is the document's reference: the profile's pattern over the
// text, else the document's file name.
func advertRef(text, docURL string, p *Profile) string {
	if p.c.advertRef != nil {
		if m := p.c.advertRef.FindStringSubmatch(text); len(m) > 1 {
			var parts []string
			for _, g := range m[1:] {
				if g = strings.TrimSpace(g); g != "" {
					parts = append(parts, g)
				}
			}
			if len(parts) > 0 {
				return refUnsafe.ReplaceAllString(strings.Join(parts, "-"), "-")
			}
		}
	}
	name := docURL
	if u, err := url.Parse(docURL); err == nil {
		name = u.Path
		if dec, err := url.PathUnescape(name); err == nil {
			name = dec
		}
	}
	name = strings.TrimSuffix(path.Base(name), path.Ext(name))
	return strings.Trim(refUnsafe.ReplaceAllString(name, "-"), "-")
}

func externalID(profileID, ref, number string) string {
	id := profileID + ":" + ref + ":" + number
	if len(id) <= maxExternalID {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return profileID + ":" + hex.EncodeToString(sum[:16])
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
