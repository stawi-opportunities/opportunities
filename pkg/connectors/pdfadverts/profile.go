package pdfadverts

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/andybalholm/cascadia"
)

// A Profile is one publisher's layout: where its advert PDFs are listed and
// how one of its documents splits into posts. Profiles are data
// (profiles/*.json, embedded), keyed by the source's base_url: onboarding a
// publisher is a profile plus a seed, not code.
type Profile struct {
	// ID names the publisher. It namespaces every post's external id, so it
	// must never change once the source has crawled.
	ID string `json:"id"`
	// BaseURL is the source's base_url: the index page the discovery starts
	// from.
	BaseURL string `json:"base_url"`
	// Employer is the issuing entity when the document names no section
	// employer.
	Employer string `json:"employer"`
	// Country is the ISO 3166-1 alpha-2 country of every post.
	Country string `json:"country"`
	// TimeZone is the IANA zone closing dates are read in.
	TimeZone string `json:"time_zone"`
	// Location is where posts are when a post names no centre of its own.
	Location string `json:"location,omitempty"`
	// Industry describes the employer for the category classifier when a
	// title alone says nothing (see opportunity.CategoryTexts).
	Industry string `json:"industry,omitempty"`
	// DelayMS spaces requests to the publisher's host (never below
	// minDocumentInterval; robots.txt Crawl-delay raises it further).
	DelayMS int `json:"delay_ms,omitempty"`

	// Discover is the chain of pages from BaseURL to the advert PDFs: each
	// hop reads the links of the pages the previous hop chose. The last
	// hop's links are the documents.
	Discover []Hop `json:"discover"`

	// MaxPages caps a document's page count (default and ceiling below).
	MaxPages int `json:"max_pages,omitempty"`
	// Layout is how page text is read (pdftext.Layout): "rows" (lines by
	// text matrix, the default; Word and Acrobat output), "positioned"
	// (lines rebuilt from every glyph's position; LibreOffice output) or
	// "plain" (content-stream order).
	Layout string `json:"layout,omitempty"`

	// DropLines removes whole lines (running headers, footers, page
	// numbers) before parsing.
	DropLines []string `json:"drop_lines,omitempty"`
	// Strip removes matching text anywhere (part headings that share a
	// line with a post).
	Strip []string `json:"strip,omitempty"`
	// Start: posts begin at the first match (an introduction before it is
	// skipped). Empty: at the start of the document.
	Start string `json:"start,omitempty"`
	// Tail: posts end at the first match after the first post; the text
	// from there on is the document's application instructions.
	Tail string `json:"tail,omitempty"`
	// Sections mark employer sections (a department's annexure, and a
	// department inside a provincial annexure). Posts take the employer,
	// closing date and application route of their section.
	Sections []SectionRule `json:"sections,omitempty"`
	// Post marks and reads one post.
	Post PostRule `json:"post"`
	// Labels name a post's (or a section's) fields: each label's value is
	// the text up to the next label.
	Labels []Label `json:"labels"`
	// ClosingDate reads a document-wide closing date (group 1), for posts
	// and sections that state none of their own.
	ClosingDate string `json:"closing_date,omitempty"`
	// AdvertRef reads the document's own reference from its text (the
	// groups, joined with "-"); empty or unmatched, the document's file
	// name is the reference. Post external ids are ID:ref:number.
	AdvertRef string `json:"advert_ref,omitempty"`
	// PreserveLines keeps a field's line breaks (lettered lists) instead
	// of joining it into one paragraph.
	PreserveLines bool `json:"preserve_lines,omitempty"`
	// IndustryRules set the industry from the section employer's name
	// when it matches (a provincial health department).
	IndustryRules []IndustryRule `json:"industry_rules,omitempty"`

	c compiled
}

// Hop is one step of the discovery chain.
type Hop struct {
	// LinkPattern selects links (absolute URLs) on the page.
	LinkPattern string `json:"link_pattern"`
	// Exclude drops selected links (application forms, results lists).
	Exclude string `json:"exclude,omitempty"`
	// Max keeps the first Max selected links, in page order (publishers
	// list the newest first).
	Max int `json:"max"`
	// Scope is a CSS selector: only links inside the elements it matches
	// count (the current-adverts tab of a page that also lists expired
	// adverts and shortlists).
	Scope string `json:"scope,omitempty"`
}

// SectionRule marks an employer section.
type SectionRule struct {
	// Pattern matches the section heading. The employer is the run of
	// capitalised words right after the match, or from the start of its
	// "employer" group when it has one.
	Pattern string `json:"pattern"`
	// Sub marks a section inside the current top-level one: it changes
	// the employer and keeps the top section's fields it does not state
	// itself.
	Sub bool `json:"sub,omitempty"`
	// Prefix is put before the employer the heading names ("Nandi County "
	// before "DEPARTMENT OF HEALTH").
	Prefix string `json:"prefix,omitempty"`
	// Qualify reads a prefix (group 1) from the top section's employer to
	// put before a sub-section's ("WESTERN CAPE " for "DEPARTMENT OF
	// HEALTH" in the Western Cape annexure).
	Qualify string `json:"qualify,omitempty"`
}

// PostRule marks and reads one post.
type PostRule struct {
	// Pattern matches a post's start; group "number" is its number in the
	// document. The heading runs from the end of the match (or the start
	// of an optional "heading" group, for a pattern that must look at the
	// heading's first characters) to HeadingEnd, the first label or the
	// next post, whichever comes first.
	Pattern string `json:"pattern"`
	// NotHeading: a heading matching it (anchored at the heading's start)
	// is not a post, such as a numbered department heading that a section
	// rule reads instead.
	NotHeading string `json:"not_heading,omitempty"`
	// PerSection: post numbers restart in every top-level section, so the
	// lineage key carries the section's name ("health-and-sanitation.5"),
	// never its position, which a re-upload may change.
	PerSection bool `json:"per_section,omitempty"`
	// HeadingEnd ends the heading (the first body sub-heading).
	HeadingEnd string `json:"heading_end,omitempty"`
	// TitleCut cuts the heading down to the title at its first match (the
	// reference, grade or post count that follows the title).
	TitleCut string `json:"title_cut,omitempty"`
	// UpperTitle: titles are set in capitals, so the title ends at the
	// first word with a lower-case letter (a unit or district named after
	// it: "CLEANER Overberg District").
	UpperTitle bool `json:"upper_title,omitempty"`
	// Positions reads the number of posts (group 1) from the heading.
	Positions string `json:"positions,omitempty"`
	// Grade reads the grade or job group (group 1) from the heading, else
	// from the salary field.
	Grade string `json:"grade,omitempty"`
	// Reference reads the post's own reference (group 1) from the heading.
	Reference string `json:"reference,omitempty"`
	// Contract marks a fixed-term post when it matches the heading.
	Contract string `json:"contract,omitempty"`
}

// Label names one field.
type Label struct {
	Field   string `json:"field"`
	Pattern string `json:"pattern"`
}

// IndustryRule maps a section employer to an industry.
type IndustryRule struct {
	Pattern  string `json:"pattern"`
	Industry string `json:"industry"`
}

// The fields a label may fill.
const (
	fieldSalary      = "salary"
	fieldLocation    = "location"
	fieldPurpose     = "purpose"
	fieldRequirement = "requirements"
	fieldDuties      = "duties"
	fieldEnquiries   = "enquiries"
	fieldApply       = "apply"
	fieldClosing     = "closing_date"
	fieldNote        = "note"
)

// fieldTitles are the description headings, in description order.
var fieldOrder = []struct{ field, title string }{
	{fieldPurpose, "Job purpose"},
	{fieldSalary, "Salary"},
	{fieldLocation, "Centre"},
	{fieldDuties, "Duties"},
	{fieldRequirement, "Requirements"},
	{fieldNote, "Note"},
	{fieldEnquiries, "Enquiries"},
}

// Limits on every profile.
const (
	defaultMaxPages = 400
	// maxPagesCeiling: no profile reads a longer document.
	maxPagesCeiling = 600
	// maxDocumentBytes caps one advert PDF. The largest seen (a DPSA
	// weekly circular, 314 pages) is 2.3 MB.
	maxDocumentBytes = 20 << 20
	// maxDocumentText caps the text one document may yield (that circular
	// gives 1.3 MB).
	maxDocumentText = 8 << 20
	// documentCPUSeconds and documentWallClock bound the parse of one
	// document. A 367-page circular takes about a second in the service
	// binary; a race-instrumented test binary on a shared CI runner needed
	// over ten, so the CV parser's 10 s would fail real documents there.
	documentCPUSeconds = 30
	documentWallClock  = 60 * time.Second
	// maxHopLinks caps what one hop may keep.
	maxHopLinks = 10
	// maxDocumentsPerPass caps the documents a pass reads, whatever the
	// hops multiply to.
	maxDocumentsPerPass = 12
	// minDocumentInterval spaces requests to one publisher: advert PDFs
	// are large and public-sector hosts small.
	minDocumentInterval = 5 * time.Second
	// maxDelay is the slowest pacing a profile may ask for (the run lease
	// has this much slack for a wait; see crawl-framework.md).
	maxDelay = 120 * time.Second
)

type compiled struct {
	loc         *time.Location
	hops        []compiledHop
	dropLines   []*regexp.Regexp
	strip       []*regexp.Regexp
	start, tail *regexp.Regexp
	sections    []compiledSection
	post        *regexp.Regexp
	numberIdx   int
	headingIdx  int
	headingEnd  *regexp.Regexp
	notHeading  *regexp.Regexp
	titleCut    *regexp.Regexp
	positions   *regexp.Regexp
	grade       *regexp.Regexp
	reference   *regexp.Regexp
	contract    *regexp.Regexp
	labels      []compiledLabel
	closingDate *regexp.Regexp
	advertRef   *regexp.Regexp
	industry    []compiledIndustry
}

type compiledHop struct {
	link, exclude *regexp.Regexp
	max           int
	scope         string
}

type compiledSection struct {
	re          *regexp.Regexp
	prefix      string
	employerIdx int
	sub         bool
	qualify     *regexp.Regexp
}

type compiledLabel struct {
	field string
	re    *regexp.Regexp
}

type compiledIndustry struct {
	re       *regexp.Regexp
	industry string
}

var knownFields = map[string]bool{
	fieldSalary: true, fieldLocation: true, fieldPurpose: true, fieldRequirement: true,
	fieldDuties: true, fieldEnquiries: true, fieldApply: true, fieldClosing: true, fieldNote: true,
}

var countryCode = regexp.MustCompile(`^[A-Z]{2}$`)

// compile validates the profile and compiles its patterns.
func (p *Profile) compile() error {
	var errs []error
	bad := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	re := func(name, pattern string, required bool) *regexp.Regexp {
		if pattern == "" {
			if required {
				bad("%s is required", name)
			}
			return nil
		}
		r, err := regexp.Compile(pattern)
		if err != nil {
			bad("%s: %v", name, err)
			return nil
		}
		return r
	}

	if p.ID == "" || strings.ContainsAny(p.ID, ": ") {
		bad("id %q must be set, without spaces or colons", p.ID)
	}
	if u, err := url.Parse(p.BaseURL); err != nil || u.Scheme != "https" || u.Host == "" {
		bad("base_url %q must be an absolute https URL", p.BaseURL)
	}
	if strings.TrimSpace(p.Employer) == "" {
		bad("employer is required")
	}
	if !countryCode.MatchString(p.Country) {
		bad("country %q must be ISO 3166-1 alpha-2", p.Country)
	}
	loc, err := time.LoadLocation(p.TimeZone)
	if err != nil || p.TimeZone == "" {
		bad("time_zone %q: %v", p.TimeZone, err)
	}
	p.c.loc = loc
	if d := time.Duration(p.DelayMS) * time.Millisecond; d < 0 || d > maxDelay {
		bad("delay_ms %d outside [0, %d]", p.DelayMS, maxDelay.Milliseconds())
	}
	if p.MaxPages == 0 {
		p.MaxPages = defaultMaxPages
	}
	if p.MaxPages < 1 || p.MaxPages > maxPagesCeiling {
		bad("max_pages %d outside [1, %d]", p.MaxPages, maxPagesCeiling)
	}
	switch p.Layout {
	case "":
		p.Layout = "rows"
	case "rows", "plain", "positioned":
	default:
		bad("layout %q must be rows, plain or positioned", p.Layout)
	}

	if len(p.Discover) == 0 {
		bad("discover needs at least one hop")
	}
	docs := 1
	for i, h := range p.Discover {
		if h.Max < 1 || h.Max > maxHopLinks {
			bad("discover[%d].max %d outside [1, %d]", i, h.Max, maxHopLinks)
		}
		docs *= max(h.Max, 1)
		hop := compiledHop{
			link:    re(fmt.Sprintf("discover[%d].link_pattern", i), h.LinkPattern, true),
			exclude: re(fmt.Sprintf("discover[%d].exclude", i), h.Exclude, false),
			max:     h.Max,
		}
		if h.Scope != "" {
			if _, err := cascadia.Compile(h.Scope); err != nil {
				bad("discover[%d].scope: %v", i, err)
			}
			hop.scope = h.Scope
		}
		p.c.hops = append(p.c.hops, hop)
	}
	if docs > maxDocumentsPerPass {
		bad("discover reads up to %d documents a pass; the cap is %d", docs, maxDocumentsPerPass)
	}

	for i, s := range p.DropLines {
		p.c.dropLines = append(p.c.dropLines, re(fmt.Sprintf("drop_lines[%d]", i), s, true))
	}
	for i, s := range p.Strip {
		p.c.strip = append(p.c.strip, re(fmt.Sprintf("strip[%d]", i), s, true))
	}
	p.c.start = re("start", p.Start, false)
	p.c.tail = re("tail", p.Tail, false)
	for i, sec := range p.Sections {
		cs := compiledSection{
			re:      re(fmt.Sprintf("sections[%d].pattern", i), sec.Pattern, true),
			sub:     sec.Sub,
			prefix:  sec.Prefix,
			qualify: re(fmt.Sprintf("sections[%d].qualify", i), sec.Qualify, false),
		}
		if cs.re != nil {
			cs.employerIdx = cs.re.SubexpIndex("employer")
		}
		if i == 0 && sec.Sub {
			bad("sections[0] must be a top-level section")
		}
		if cs.qualify != nil && cs.qualify.NumSubexp() < 1 {
			bad("sections[%d].qualify needs a group", i)
		}
		p.c.sections = append(p.c.sections, cs)
	}
	p.c.post = re("post.pattern", p.Post.Pattern, true)
	if p.c.post != nil {
		p.c.numberIdx = p.c.post.SubexpIndex("number")
		if p.c.numberIdx < 0 {
			bad("post.pattern needs a (?P<number>...) group")
		}
		p.c.headingIdx = p.c.post.SubexpIndex("heading")
	}
	p.c.headingEnd = re("post.heading_end", p.Post.HeadingEnd, false)
	p.c.notHeading = re("post.not_heading", p.Post.NotHeading, false)
	p.c.titleCut = re("post.title_cut", p.Post.TitleCut, false)
	p.c.positions = re("post.positions", p.Post.Positions, false)
	p.c.grade = re("post.grade", p.Post.Grade, false)
	p.c.reference = re("post.reference", p.Post.Reference, false)
	p.c.contract = re("post.contract", p.Post.Contract, false)
	for i, l := range p.Labels {
		if !knownFields[l.Field] {
			bad("labels[%d]: unknown field %q", i, l.Field)
		}
		p.c.labels = append(p.c.labels, compiledLabel{field: l.Field, re: re(fmt.Sprintf("labels[%d]", i), l.Pattern, true)})
	}
	p.c.closingDate = re("closing_date", p.ClosingDate, false)
	if p.c.closingDate != nil && p.c.closingDate.NumSubexp() < 1 {
		bad("closing_date needs a group")
	}
	p.c.advertRef = re("advert_ref", p.AdvertRef, false)
	for i, r := range p.IndustryRules {
		if r.Industry == "" {
			bad("industry_rules[%d]: industry is required", i)
		}
		p.c.industry = append(p.c.industry, compiledIndustry{re: re(fmt.Sprintf("industry_rules[%d]", i), r.Pattern, true), industry: r.Industry})
	}
	if len(errs) > 0 {
		return fmt.Errorf("pdf_adverts profile %q: %w", p.ID, errors.Join(errs...))
	}
	return nil
}

//go:embed profiles/*.json
var profileFS embed.FS

// Profiles are the bundled publisher profiles, keyed by base_url.
type Profiles map[string]*Profile

// LoadProfiles reads and validates the bundled profiles. Every profile must
// compile and ids and base URLs must be unique.
func LoadProfiles() (Profiles, error) {
	return loadProfiles(profileFS, "profiles")
}

func loadProfiles(fsys fs.FS, dir string) (Profiles, error) {
	entries, err := fs.ReadDir(fsys, dir)
	if err != nil {
		return nil, fmt.Errorf("pdf_adverts: read profiles: %w", err)
	}
	out := Profiles{}
	ids := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".json" {
			continue
		}
		raw, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, fmt.Errorf("pdf_adverts: read %s: %w", e.Name(), err)
		}
		var p Profile
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&p); err != nil {
			return nil, fmt.Errorf("pdf_adverts: parse %s: %w", e.Name(), err)
		}
		if err := p.compile(); err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name(), err)
		}
		if other, dup := ids[p.ID]; dup {
			return nil, fmt.Errorf("pdf_adverts: id %q in both %s and %s", p.ID, other, e.Name())
		}
		ids[p.ID] = e.Name()
		if _, dup := out[p.BaseURL]; dup {
			return nil, fmt.Errorf("pdf_adverts: base_url %q in two profiles", p.BaseURL)
		}
		out[p.BaseURL] = &p
	}
	return out, nil
}

// interval is the pacing for the profile's host.
func (p *Profile) interval() time.Duration {
	return max(time.Duration(p.DelayMS)*time.Millisecond, minDocumentInterval)
}
