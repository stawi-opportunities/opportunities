package notify

import (
	"regexp"
	"strings"

	"github.com/microcosm-cc/bluemonday"
)

// TrustedHTMLSuffix marks a payload variable whose value is HTML markup
// (e.g. report_html): html email bodies output it as markup, not escaped
// text. Every such value must come through SanitizeHTML first; every other
// variable is escaped (escapeHTMLVars).
const TrustedHTMLSuffix = "_html"

// Inline style values an email may keep (every other property or value is
// dropped, so url(), expression(), position and the like never survive).
// Kept identical to service-notification's pkg/templating policy (same
// elements, attributes, link schemes and rel, dropped-content elements and
// styles); change both together.
var (
	styleColor      = regexp.MustCompile(`^(#[0-9a-fA-F]{3}|#[0-9a-fA-F]{6}|rgb\(\s*\d{1,3}\s*,\s*\d{1,3}\s*,\s*\d{1,3}\s*\))$`)
	styleFontWeight = regexp.MustCompile(`^(normal|bold|[1-9]00)$`)
	styleFontSize   = regexp.MustCompile(`^\d{1,3}(\.\d{1,2})?(px|em)$`)
	styleTextAlign  = regexp.MustCompile(`^(left|right|center)$`)
	styleBox        = regexp.MustCompile(`^(0|\d{1,3}px)( (0|\d{1,3}px)){0,3}$`)
	styleBorder     = regexp.MustCompile(`^\d{1,2}px solid #([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$`)
	styleWidth      = regexp.MustCompile(`^\d{1,4}(px|%)$`)
	styleLineHeight = regexp.MustCompile(`^\d(\.\d{1,2})?$|^\d{1,3}px$`)
)

// trustedHTMLPolicy is a strict allowlist for HTML that goes into an email:
// text formatting, headings, lists, tables, http/https/mailto links and a
// few inline styles with safe values. No script, style element, iframe,
// form, image, event handler or class.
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
	p.RequireNoReferrerOnLinks(true)
	p.AddTargetBlankToFullyQualifiedLinks(true) // also rel=noopener
	// Dropped with their content (script and style are by default).
	p.SkipElementsContent("head", "title", "noscript", "template", "iframe", "object", "embed", "svg", "math")
	p.AllowStyles("color", "background-color").Matching(styleColor).Globally()
	p.AllowStyles("font-weight").Matching(styleFontWeight).Globally()
	p.AllowStyles("font-size").Matching(styleFontSize).Globally()
	p.AllowStyles("text-align").Matching(styleTextAlign).Globally()
	p.AllowStyles("margin", "padding").Matching(styleBox).Globally()
	p.AllowStyles("border").Matching(styleBorder).Globally()
	p.AllowStyles("width").Matching(styleWidth).Globally()
	p.AllowStyles("line-height").Matching(styleLineHeight).Globally()
	return p
}()

// SanitizeHTML makes CV- or AI-derived HTML safe to send as a trusted
// (_html) email variable: whatever the allowlist does not name is removed
// (script and style with their content).
func SanitizeHTML(in string) string {
	return strings.TrimSpace(trustedHTMLPolicy.Sanitize(in))
}
