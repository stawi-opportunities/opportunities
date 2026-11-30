package notify

import (
	"strings"

	"github.com/microcosm-cc/bluemonday"
)

// TrustedHTMLSuffix marks a payload variable whose value is HTML markup
// (e.g. report_html): html email bodies output it as markup, not escaped
// text. Every such value must come through SanitizeHTML first; every other
// variable is escaped (escapeHTMLVars).
const TrustedHTMLSuffix = "_html"

// trustedHTMLPolicy is a strict allowlist for HTML that goes into an email:
// text formatting, headings, lists, tables and http/https/mailto links.
// No script, style, iframe, form, image, event handler or style attribute.
var trustedHTMLPolicy = func() *bluemonday.Policy {
	p := bluemonday.NewPolicy()
	p.AllowElements("p", "br", "hr", "div", "span", "h1", "h2", "h3", "h4", "h5", "h6",
		"strong", "b", "em", "i", "u", "small", "sub", "sup", "code", "pre", "blockquote",
		"ul", "ol", "li", "dl", "dt", "dd",
		"table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption")
	p.AllowAttrs("colspan", "rowspan").Matching(bluemonday.Integer).OnElements("td", "th")
	p.AllowAttrs("href").OnElements("a")
	p.AllowURLSchemes("http", "https", "mailto")
	p.RequireParseableURLs(true)
	p.RequireNoFollowOnLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true)
	return p
}()

// SanitizeHTML makes CV- or AI-derived HTML safe to send as a trusted
// (_html) email variable: whatever the allowlist does not name is removed
// (script and style with their content).
func SanitizeHTML(in string) string {
	return strings.TrimSpace(trustedHTMLPolicy.Sanitize(in))
}
