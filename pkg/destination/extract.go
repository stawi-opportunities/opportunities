package destination

import (
	"context"
	"encoding/json"
	"html"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/PuerkitoBio/goquery"
	"github.com/microcosm-cc/bluemonday"

	"github.com/stawi-opportunities/opportunities/pkg/connectors/spec/schemaorgjsonld"
	"github.com/stawi-opportunities/opportunities/pkg/content"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/publish"
)

// Extraction methods, most trusted first.
const (
	MethodJSONLD    = "jsonld"
	MethodMicrodata = "microdata"
	MethodReadable  = "readable"
	MethodLLM       = "llm"
)

// Posting is the job as its destination publishes it.
type Posting struct {
	Title   string
	Company string
	// DescriptionHTML is sanitised HTML (see cleanDescription).
	DescriptionHTML string
	City            string
	Region          string
	// Country is ISO 3166-1 alpha-2 when known.
	Country   string
	Remote    bool
	PostedAt  *time.Time
	Deadline  *time.Time
	SalaryMin float64
	SalaryMax float64
	Currency  string
	// ApplyURL is the posting's own canonical or apply URL, when it states
	// one.
	ApplyURL string
	// Closed: the destination says the job is closed or gone.
	Closed       bool
	ClosedReason string
	// Method is how the posting was read: an ATS name ("ats:lever"), or
	// one of the Method* constants.
	Method string
}

// DescriptionText is the posting's description as plain text.
func (p *Posting) DescriptionText() string { return plainText(p.DescriptionHTML) }

// LLMExtractor is the bounded last-resort extraction (*extraction.Extractor).
type LLMExtractor interface {
	Extract(ctx context.Context, html string, sourceKinds []string, sourceExtension string) (*domain.ExternalOpportunity, error)
}

// fromOpportunity maps a schema.org-shaped ExternalOpportunity (JSON-LD
// mapper, LLM) to a Posting.
func fromOpportunity(o *domain.ExternalOpportunity, method string) *Posting {
	p := &Posting{
		Title:           strings.TrimSpace(o.Title),
		Company:         strings.TrimSpace(o.IssuingEntity),
		DescriptionHTML: cleanDescription(o.Description),
		Remote:          o.Remote,
		PostedAt:        o.PostedAt,
		Deadline:        o.Deadline,
		SalaryMin:       o.AmountMin,
		SalaryMax:       o.AmountMax,
		Currency:        strings.ToUpper(strings.TrimSpace(o.Currency)),
		ApplyURL:        strings.TrimSpace(o.ApplyURL),
		Method:          method,
	}
	if l := o.AnchorLocation; l != nil {
		p.City, p.Region, p.Country = strings.TrimSpace(l.City), strings.TrimSpace(l.Region), normCountry(l.Country)
	}
	return p
}

// fromJSONLD returns the page's JSON-LD JobPosting that best matches title
// (every JobPosting when the page lists several), or nil.
func fromJSONLD(body []byte, title string) *Posting {
	var best *Posting
	bestScore := -1.0
	for _, raw := range schemaorgjsonld.ExtractJobPostings(body) {
		o, err := schemaorgjsonld.MapJobPosting(raw)
		if err != nil || o == nil || strings.TrimSpace(o.Title) == "" {
			continue
		}
		p := fromOpportunity(o, MethodJSONLD)
		if remoteJobLocation(raw) {
			p.Remote = true
		}
		if s := titleSimilarity(title, p.Title); s > bestScore {
			best, bestScore = p, s
		}
	}
	return best
}

func remoteJobLocation(raw json.RawMessage) bool {
	var v struct {
		JobLocationType any `json:"jobLocationType"`
	}
	if json.Unmarshal(raw, &v) != nil {
		return false
	}
	s, _ := v.JobLocationType.(string)
	return strings.EqualFold(s, "TELECOMMUTE")
}

// fromMicrodata reads a schema.org JobPosting marked up with microdata
// (itemtype=".../JobPosting" and itemprop children).
func fromMicrodata(d *doc) *Posting {
	if d.q == nil {
		return nil
	}
	scope := d.q.Find(`[itemtype*="schema.org/JobPosting"]`).First()
	if scope.Length() == 0 {
		return nil
	}
	prop := func(name string) *goquery.Selection { return scope.Find(`[itemprop="` + name + `"]`).First() }
	val := func(s *goquery.Selection) string {
		for _, a := range []string{"content", "datetime", "href"} {
			if v, ok := s.Attr(a); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return strings.Join(strings.Fields(s.Text()), " ")
	}
	p := &Posting{Method: MethodMicrodata, Title: val(prop("title"))}
	if desc := prop("description"); desc.Length() > 0 {
		h, _ := desc.Html()
		p.DescriptionHTML = cleanDescription(h)
	}
	org := prop("hiringOrganization")
	if n := org.Find(`[itemprop="name"]`).First(); n.Length() > 0 {
		p.Company = val(n)
	} else if org.Length() > 0 {
		p.Company = val(org)
	}
	p.City = val(scope.Find(`[itemprop="addressLocality"]`).First())
	p.Region = val(scope.Find(`[itemprop="addressRegion"]`).First())
	p.Country = normCountry(val(scope.Find(`[itemprop="addressCountry"]`).First()))
	p.Deadline = parseTime(val(prop("validThrough")))
	p.PostedAt = parseTime(val(prop("datePosted")))
	if p.Title == "" {
		return nil
	}
	return p
}

// fromReadable extracts the page's main content (trafilatura) as the
// description, with the page title. Only structured-free pages get here.
func fromReadable(d *doc) *Posting {
	ex, err := content.ExtractFromHTML(string(d.raw))
	if err != nil || ex == nil {
		return nil
	}
	body := ex.HTML
	if strings.TrimSpace(body) == "" {
		body = ex.Markdown
	}
	desc := cleanDescription(body)
	if desc == "" {
		return nil
	}
	return &Posting{Title: d.title(), DescriptionHTML: desc, Method: MethodReadable}
}

// llmInputChars caps the readable text an LLM extraction is sent.
const llmInputChars = 12000

// fromLLM asks the model to read the page's main text. The caller bounds
// how often this runs.
func fromLLM(ctx context.Context, llm LLMExtractor, d *doc) (*Posting, error) {
	text := d.text
	if ex, err := content.ExtractFromHTML(string(d.raw)); err == nil && ex != nil && strings.TrimSpace(ex.Markdown) != "" {
		text = ex.Markdown
	}
	if utf8.RuneCountInString(text) > llmInputChars {
		text = string([]rune(text)[:llmInputChars])
	}
	o, err := llm.Extract(ctx, text, []string{"job"}, "")
	if err != nil {
		return nil, err
	}
	if o == nil || strings.TrimSpace(o.Title) == "" {
		return nil, nil
	}
	return fromOpportunity(o, MethodLLM), nil
}

// descriptionPolicy is a strict allow-list for destination descriptions:
// text structure and links only (no images, iframes, forms, tracking
// pixels, inline styles or event handlers).
var descriptionPolicy = func() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("p", "br", "ul", "ol", "li", "strong", "b", "em", "i", "u", "h2", "h3", "h4", "h5", "h6",
		"blockquote", "pre", "code", "table", "thead", "tbody", "tr", "th", "td", "dl", "dt", "dd", "hr")
	p.AllowAttrs("href").OnElements("a")
	p.AllowStandardURLs()
	p.RequireNoFollowOnLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	return p
}()

var hrefRe = regexp.MustCompile(`href="([^"]+)"`)

// boilerplateRe matches whole paragraphs or list items that are page
// furniture, not part of the job: share prompts, alerts sign-ups, cookie
// notices, "apply now" buttons, safety banners.
var boilerplateRe = regexp.MustCompile(`(?is)<(p|li|h[2-6])>\s*(share (this|on)[^<]{0,80}|apply( now| for this job| here)?[.!]?|sign up for (job )?alerts[^<]{0,120}|subscribe[^<]{0,120}|(this site|we) uses? cookies[^<]{0,300}|accept (all )?cookies[^<]{0,80}|back to (jobs|search|all jobs)|report (this )?job|save (this )?job|never pay (any|for)[^<]{0,200})\s*</(p|li|h[2-6])>`)

var emptyBlockRe = regexp.MustCompile(`(?is)<(p|li|h[2-6]|strong|em|b|i)>\s*(&nbsp;|\s)*\s*</(p|li|h[2-6]|strong|em|b|i)>`)

// cleanDescription turns a destination description (HTML, entity-escaped
// HTML, Markdown or text) into the house sanitised HTML: the strict
// allow-list, tracking parameters stripped from links, boilerplate blocks
// removed, then publish.DescriptionHTML (the sanitiser every stored
// description goes through).
func cleanDescription(in string) string {
	in = strings.TrimSpace(in)
	if in == "" {
		return ""
	}
	if strings.Contains(in, "&lt;") && !strings.Contains(in, "<") {
		in = html.UnescapeString(in)
	}
	// Markdown / plain text become HTML first; HTML passes through.
	h := publish.DescriptionHTML(in)
	h = descriptionPolicy.Sanitize(h)
	h = hrefRe.ReplaceAllStringFunc(h, func(m string) string {
		raw := html.UnescapeString(hrefRe.FindStringSubmatch(m)[1])
		if c := CleanURL(raw); c != "" {
			return `href="` + html.EscapeString(c) + `"`
		}
		return m
	})
	h = boilerplateRe.ReplaceAllString(h, "")
	for range 3 {
		h = emptyBlockRe.ReplaceAllString(h, "")
	}
	h = strings.TrimSpace(publish.DescriptionHTML(h))
	if plainText(h) == "" {
		return ""
	}
	return h
}

var tagRe = regexp.MustCompile(`<[^>]*>`)

// plainText is the visible text of an HTML fragment, whitespace collapsed.
func plainText(h string) string {
	return strings.Join(strings.Fields(html.UnescapeString(tagRe.ReplaceAllString(h, " "))), " ")
}

func parseTime(s string) *time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02", "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			t = t.UTC()
			return &t
		}
	}
	return nil
}

// countryNames maps the country names destinations commonly write to
// ISO-2. Unknown names are left out (the location is then not merged).
var countryNames = map[string]string{
	"kenya": "KE", "uganda": "UG", "tanzania": "TZ", "rwanda": "RW", "ethiopia": "ET", "nigeria": "NG",
	"ghana": "GH", "south africa": "ZA", "egypt": "EG", "morocco": "MA", "zambia": "ZM", "zimbabwe": "ZW",
	"botswana": "BW", "namibia": "NA", "malawi": "MW", "mozambique": "MZ", "senegal": "SN", "cameroon": "CM",
	"cote d'ivoire": "CI", "côte d'ivoire": "CI", "ivory coast": "CI", "somalia": "SO", "sudan": "SD",
	"south sudan": "SS", "burundi": "BI", "dr congo": "CD", "democratic republic of the congo": "CD",
	"united kingdom": "GB", "uk": "GB", "great britain": "GB", "england": "GB", "united states": "US",
	"united states of america": "US", "usa": "US", "germany": "DE", "deutschland": "DE", "france": "FR",
	"netherlands": "NL", "spain": "ES", "italy": "IT", "ireland": "IE", "portugal": "PT", "poland": "PL",
	"austria": "AT", "österreich": "AT", "switzerland": "CH", "schweiz": "CH", "belgium": "BE", "sweden": "SE",
	"denmark": "DK", "norway": "NO", "finland": "FI", "canada": "CA", "australia": "AU", "india": "IN",
	"united arab emirates": "AE", "uae": "AE", "saudi arabia": "SA", "qatar": "QA", "israel": "IL",
}

// normCountry returns an ISO-2 code for an ISO-2 code or a known name.
func normCountry(s string) string {
	s = strings.TrimSpace(s)
	if len(s) == 2 && isAlpha(s) {
		c := strings.ToUpper(s)
		if domain.IsPlaceholderCountry(c) {
			return ""
		}
		return c
	}
	return countryNames[strings.ToLower(s)]
}

func isAlpha(s string) bool {
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}
