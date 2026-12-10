package publish

import (
	"regexp"
	"strings"
)

// Pieces of the statement patterns. Stored descriptions are sanitised HTML,
// so quotes, pipes and ampersands in text may arrive entity-encoded.
const (
	quote = `(?:"|'|&#34;|&#39;|&quot;|&#x27;|&apos;)`
	or    = `(?:\|\||&#124;&#124;|&#x7[cC];&#x7[cC];)`
	// call is a parenthesised argument list with at most one level of
	// nested parentheses ("new Date()").
	call = `\((?:[^()]|\([^()]*\))*\)`
)

// adStatements are the ad, analytics and tracking bootstrap statements
// boards embed in job pages. Extraction sometimes keeps a script's text, so
// they appear in descriptions as prose ("(adsbygoogle = window.adsbygoogle
// || []).push({});"). Each pattern needs the statement's code shape, not
// just a keyword, so a job that talks about AdSense or Google Tag Manager
// keeps its text.
var adStatements = []string{
	// AdSense: (adsbygoogle = window.adsbygoogle || []).push({...});
	`\(\s*adsbygoogle\s*=\s*window\.adsbygoogle\s*` + or + `\s*\[\s*\]\s*\)\s*\.push\(\s*\{[^{}]*\}\s*\)\s*;?`,
	// Google tag: window.dataLayer = window.dataLayer || [];
	`window\.dataLayer\s*=\s*window\.dataLayer\s*` + or + `\s*\[\s*\]\s*;?`,
	// function gtag(){dataLayer.push(arguments);}
	`function\s+gtag\s*\(\s*\)\s*\{\s*(?:window\.)?dataLayer\.push\(\s*arguments\s*\)\s*;?\s*\}\s*;?`,
	// gtag('config', 'G-…'); gtag('js', new Date());
	`\bgtag\(\s*` + quote + `(?:js|config|event|set|consent|get)` + quote + `\s*,(?:[^()]|\([^()]*\))*\)\s*;?`,
	// dataLayer.push({...}); / dataLayer.push(arguments);
	`\b(?:window\.)?dataLayer\.push\(\s*(?:\{[^{}]*\}|arguments)\s*\)\s*;?`,
	// googletag.cmd.push(function() { googletag.display('div-gpt-ad-…'); });
	`\bgoogletag\.cmd\.push\(\s*function\s*\(\s*\)\s*\{[^{}]*\}\s*\)\s*;?`,
	// googletag.pubads().enableSingleRequest(); googletag.enableServices();
	`\bgoogletag\.[A-Za-z]+` + call + `(?:\.[A-Za-z]+` + call + `)*\s*;?`,
	// The Meta pixel loader: !function(f,b,e,v,n,t,s){…}(window, document,'script','…fbevents.js');
	`!function\s*\(\s*f\s*,\s*b\s*,\s*e\s*,\s*v\s*,\s*n\s*,\s*t\s*,\s*s\s*\)(?s:.{0,1000}?)fbevents\.js\s*` + quote + `\s*\)\s*;?`,
	// fbq('init', '…'); fbq('track', 'PageView');
	`\bfbq\(\s*` + quote + `(?:init|track|trackCustom|trackSingle|consent)` + quote + `[^()]*\)\s*;?`,
	// An empty <ins>: AdSense's slot, its attributes removed by the sanitiser.
	`<ins(?:\s[^>]*)?>\s*</ins>`,
}

// adRun matches one or more ad statements in a row with the whitespace
// before and after them.
var adRun = regexp.MustCompile(`(\s*)(?:(?:` + strings.Join(adStatements, `|`) + `)\s*)+`)

// emptyParagraph is a paragraph the strip left without content.
var emptyParagraph = regexp.MustCompile(`<p>(?:\s|&nbsp;|<br\s*/?>)*</p>`)

// adElements are ad and tracking elements removed from incoming HTML before
// sanitising: an AdSense slot, and noscript fallbacks (tracking pixels,
// which the sanitiser would otherwise keep as an <img>).
var adElements = regexp.MustCompile(`(?is)<ins\b[^>]*\badsbygoogle\b[^>]*>.*?</ins>|<noscript\b[^>]*>.*?</noscript>`)

// StripAdScripts removes ad, analytics and tracking script fragments
// (adStatements) from description HTML or text, and the paragraphs left
// empty by it. Text around a removed run keeps one separating space; none
// is left before a tag or at either end. Text without such a fragment is
// returned unchanged. Idempotent.
func StripAdScripts(s string) string {
	locs := adRun.FindAllStringSubmatchIndex(s, -1)
	if len(locs) == 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	last := 0
	for _, loc := range locs {
		start, end, lead := loc[0], loc[1], loc[3]-loc[2]
		b.WriteString(s[last:start])
		before := s[:start]
		after := s[end:]
		// Keep the separating space only between two pieces of text.
		if lead > 0 && start > 0 && after != "" && !strings.HasPrefix(after, "<") &&
			!strings.HasSuffix(before, ">") {
			b.WriteByte(' ')
		}
		last = end
	}
	b.WriteString(s[last:])
	return emptyParagraph.ReplaceAllString(b.String(), "")
}

// stripAdElements removes ad and tracking elements (adElements) from
// incoming HTML.
func stripAdElements(s string) string {
	if !strings.Contains(s, "<") {
		return s
	}
	return adElements.ReplaceAllString(s, "")
}

// adStatement matches one ad statement (adStatements).
var adStatement = regexp.MustCompile(`(?:` + strings.Join(adStatements, `|`) + `)`)

// AdScriptFragments lists the distinct ad and tracking fragments
// StripAdScripts would remove from s, in order of first appearance: the
// audit record of a cleanup.
func AdScriptFragments(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, m := range adStatement.FindAllString(s, -1) {
		m = strings.TrimSpace(m)
		if !seen[m] {
			seen[m] = true
			out = append(out, m)
		}
	}
	return out
}
