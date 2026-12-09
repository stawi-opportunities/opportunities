// Package crawlpolicy holds the crawl rules that do not come from a page
// itself: the owner-managed opt-out list (a site that asked us to stop) and
// the reuse terms stamped on listings (source_terms.go).
//
// What is crawled (owner's decision, 2026-12-09): a site on the open
// internet that answers the crawler's honest User-Agent is crawled. Neither
// robots.txt nor a site's terms of use gates it; robots.txt Crawl-delay is
// honoured as a politeness hint. What is never done: bypassing a technical
// protection (a challenge, captcha, login, 403 or 429 ban is a refusal),
// selling or reselling the data, or republishing personal contact details
// from adverts. A site that asks us to stop goes on the opt-out list, which
// refuses every fetch of it.
package crawlpolicy

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// ErrOptedOut is a fetch refused because the site is on the opt-out list.
var ErrOptedOut = errors.New("site is on the crawl opt-out list")

// ErrOptOutUnavailable is a fetch refused because the opt-out list could not
// be read: nothing is fetched unchecked. It is transient (the list's
// database), so callers back off rather than fail the URL or the source.
var ErrOptOutUnavailable = errors.New("crawl opt-out list unavailable")

// OptOutKind is how an opt-out entry names a site.
type OptOutKind string

const (
	// OptOutDomain: a registrable domain or host and every subdomain of it
	// ("example.com" covers careers.example.com).
	OptOutDomain OptOutKind = "domain"
	// OptOutBrand: every domain of a brand in every country, by the label
	// before the public suffix ("jobberman" covers jobberman.com and
	// www.jobberman.com.gh, not jobberman.com.evil.test).
	OptOutBrand OptOutKind = "brand"
	// OptOutURLPrefix: one site on a host shared with others (an employer's
	// board on an ATS), by host and path prefix, matched on a path
	// boundary ("https://boards.greenhouse.io/acme" covers
	// /acme/jobs/1, not /acmex).
	OptOutURLPrefix OptOutKind = "url_prefix"
)

// OptOutKinds lists the kinds in display order.
var OptOutKinds = []OptOutKind{OptOutDomain, OptOutBrand, OptOutURLPrefix}

// OptOutRule is one entry of the opt-out list.
type OptOutRule struct {
	Kind  OptOutKind
	Value string
}

// String names the rule for errors and logs.
func (r OptOutRule) String() string { return string(r.Kind) + ":" + r.Value }

var (
	labelRe  = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	escapeRe = regexp.MustCompile(`%[0-9A-Fa-f]{2}`)
)

// NormalizeOptOut validates an entry and returns its canonical value: a
// lowercase host for a domain, a lowercase label for a brand, and
// "host/clean/path" (no scheme, query or trailing slash) for a URL prefix.
func NormalizeOptOut(kind OptOutKind, value string) (string, error) {
	v := strings.TrimSpace(value)
	switch kind {
	case OptOutDomain:
		h := hostOf(v)
		if h == "" || !strings.Contains(h, ".") || !validHost(h) {
			return "", fmt.Errorf("opt-out domain %q: not a host name", value)
		}
		return strings.TrimPrefix(h, "www."), nil
	case OptOutBrand:
		b := strings.ToLower(v)
		if !labelRe.MatchString(b) || len(b) < 3 {
			return "", fmt.Errorf("opt-out brand %q: one domain label of at least 3 letters, digits or hyphens", value)
		}
		return b, nil
	case OptOutURLPrefix:
		p := prefixKey(v)
		if p == "" || !strings.Contains(p, "/") {
			return "", fmt.Errorf("opt-out url prefix %q: a host and a path", value)
		}
		return p, nil
	default:
		return "", fmt.Errorf("opt-out kind %q: want one of %v", kind, OptOutKinds)
	}
}

func validHost(h string) bool {
	for _, l := range strings.Split(h, ".") {
		if !labelRe.MatchString(l) {
			return false
		}
	}
	return true
}

// prefixKey is a URL's host (lowercase, no "www.", no port) and its
// decoded, cleaned path without a trailing slash: what a URL prefix entry
// is compared on. "" for a URL without a host.
func prefixKey(raw string) string {
	h := hostOf(raw)
	if h == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + strings.TrimSpace(raw)
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	p := path.Clean("/" + decodeLoose(u.EscapedPath()))
	return strings.TrimPrefix(h, "www.") + strings.TrimSuffix(strings.ToLower(p), "/")
}

// decodeLoose percent-decodes every valid escape, twice (a double-encoded
// URL), and leaves invalid ones as they are, so one malformed escape cannot
// hide the rest of the URL from the matcher.
func decodeLoose(s string) string {
	for range 2 {
		s = escapeRe.ReplaceAllStringFunc(s, func(e string) string {
			if d, err := url.PathUnescape(e); err == nil {
				return d
			}
			return e
		})
	}
	return s
}

// OptOutList is an immutable snapshot of the opt-out list.
type OptOutList struct {
	rules   []OptOutRule
	dropped []OptOutRule
}

// NewOptOutList builds a snapshot; entries that do not normalise are
// dropped (the store validates on write, so none should be; Dropped
// reports them).
func NewOptOutList(rules []OptOutRule) OptOutList {
	out := make([]OptOutRule, 0, len(rules))
	var dropped []OptOutRule
	for _, r := range rules {
		v, err := NormalizeOptOut(r.Kind, r.Value)
		if err != nil {
			dropped = append(dropped, r)
			continue
		}
		out = append(out, OptOutRule{Kind: r.Kind, Value: v})
	}
	return OptOutList{rules: out, dropped: dropped}
}

// Dropped returns the entries NewOptOutList could not read.
func (l OptOutList) Dropped() []OptOutRule { return append([]OptOutRule(nil), l.dropped...) }

// Len is the number of entries.
func (l OptOutList) Len() int { return len(l.rules) }

// Match returns the first entry covering rawURL (a URL or a bare host).
func (l OptOutList) Match(rawURL string) (OptOutRule, bool) {
	if len(l.rules) == 0 {
		return OptOutRule{}, false
	}
	host := strings.TrimPrefix(hostOf(rawURL), "www.")
	if host == "" {
		return OptOutRule{}, false
	}
	var key string
	for _, r := range l.rules {
		switch r.Kind {
		case OptOutDomain:
			if host == r.Value || strings.HasSuffix(host, "."+r.Value) {
				return r, true
			}
		case OptOutBrand:
			if BrandHost(host, r.Value) {
				return r, true
			}
		case OptOutURLPrefix:
			if key == "" {
				key = prefixKey(rawURL)
			}
			if key == r.Value || strings.HasPrefix(key, r.Value+"/") {
				return r, true
			}
		}
	}
	return OptOutRule{}, false
}

// BrandHost reports whether host (lowercase) has brand as its registrable
// name: the brand label followed only by public-suffix-like labels (com,
// co.ke, com.gh), so jobberman.com.evil.test is not the brand.
func BrandHost(host, brand string) bool {
	labels := strings.Split(host, ".")
	for i, l := range labels {
		if l != brand || i == len(labels)-1 {
			continue
		}
		suffixOnly := true
		for _, s := range labels[i+1:] {
			if len(s) > 3 {
				suffixOnly = false
				break
			}
		}
		if suffixOnly {
			return true
		}
	}
	return false
}

// OptOuts serves the current opt-out list (pkg/optout.Provider).
type OptOuts interface {
	OptOutList(ctx context.Context) (OptOutList, error)
}

// CheckOptOut returns ErrOptedOut (wrapped, naming the entry) when rawURL is
// on the list; the error of a list that cannot be read; nil otherwise. A nil
// source checks nothing.
func CheckOptOut(ctx context.Context, src OptOuts, rawURL string) error {
	if src == nil {
		return nil
	}
	list, err := src.OptOutList(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w: %w", rawURL, ErrOptOutUnavailable, err)
	}
	if r, ok := list.Match(rawURL); ok {
		return fmt.Errorf("%s (%s): %w", rawURL, r, ErrOptedOut)
	}
	return nil
}

// StaticOptOuts is a fixed list (tests, CLIs without a database).
type StaticOptOuts OptOutList

// OptOutList implements OptOuts.
func (s StaticOptOuts) OptOutList(context.Context) (OptOutList, error) { return OptOutList(s), nil }
