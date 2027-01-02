package recipe

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/PuerkitoBio/goquery"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// transformCtx carries side data some transforms need (e.g. the page URL for
// resolving relative links). Most transforms ignore it.
type transformCtx struct {
	BaseURL string
}

type transformFn func(string, transformCtx) (string, error)

var wsRe = regexp.MustCompile(`\s+`)
var moneyStripRe = regexp.MustCompile(`[^0-9.\-]`)
var moneyValidRe = regexp.MustCompile(`^-?\d+(\.\d+)?$`)

// dateLayouts are tried in order by parse_date. Output is always RFC3339 (UTC).
//
// NOTE: slash-formatted dates are interpreted DAY-first ("02/01/2006" before
// "01/02/2006"), so "01/02/2026" parses as 1 Feb 2026, not 2 Jan. This is a
// deliberate default; making it locale/recipe-configurable is a follow-up
// (the recipe's source typically knows its locale).
var dateLayouts = []string{
	time.RFC3339,
	// ISO 8601 with a colon-less offset (Saipem's job feed:
	// "2026-12-03T00:00:00+0000").
	"2006-01-02T15:04:05-0700",
	"2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02",
	"02/01/2006", "01/02/2006", "02-01-2006", "January 2, 2006", "Jan 2, 2006", "2 January 2006",
	// Recruitee's API ("2026-11-27 18:00:40 UTC").
	"2006-01-02 15:04:05 MST",
	// Java's Date.toString, which SAP SuccessFactors career sites print
	// in their microdata ("Wed Nov 04 02:00:00 UTC 2026").
	time.UnixDate,
}

// titlePlaceRe reads the last " in <Place>" before the first "|".
var titlePlaceRe = regexp.MustCompile(`^[^|]*\sin\s+([^|]+?)\s*\|`)

var transformRegistry = map[string]transformFn{
	"trim":  func(s string, _ transformCtx) (string, error) { return strings.TrimSpace(s), nil },
	"lower": func(s string, _ transformCtx) (string, error) { return strings.ToLower(s), nil },
	"collapse_ws": func(s string, _ transformCtx) (string, error) {
		return strings.TrimSpace(wsRe.ReplaceAllString(s, " ")), nil
	},
	"html_to_text": func(s string, _ transformCtx) (string, error) {
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(s))
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(wsRe.ReplaceAllString(doc.Text(), " ")), nil
	},
	"absolute_url": func(s string, tc transformCtx) (string, error) {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" || tc.BaseURL == "" {
			return s, nil
		}
		base, err := url.Parse(tc.BaseURL)
		if err != nil {
			return s, nil
		}
		ref, err := url.Parse(trimmed)
		if err != nil {
			return s, nil
		}
		return base.ResolveReference(ref).String(), nil
	},
	"parse_money": func(s string, _ transformCtx) (string, error) {
		stripped := moneyStripRe.ReplaceAllString(s, "")
		if !moneyValidRe.MatchString(stripped) {
			return "", fmt.Errorf("parse_money: cannot parse %q as a number", s)
		}
		return stripped, nil
	},
	// country_code reads an ISO 3166-1 alpha-2 code from a location field
	// (locale.LocationCountry: "ZA", "National, ZA", "SOKOTO (SKT), NG,
	// 34269", "Kenya"; "Boston, MA" is the US, not Morocco). An unknown
	// place is an error, so the field falls back.
	"country_code": func(s string, _ transformCtx) (string, error) {
		if cc := locale.LocationCountry(s); cc != "" {
			return cc, nil
		}
		return "", fmt.Errorf("country_code: no country in %q", s)
	},
	// african_country is the African country a free text, or a page URL's
	// path, names first (a country or a known town: "/job/Nairobi-National-
	// Project-Coordinator-NOA/1/" → KE); an error when it names none, so
	// the field falls back.
	"african_country": func(s string, _ transformCtx) (string, error) {
		if u, err := url.Parse(s); err == nil && u.Scheme != "" && u.Host != "" {
			// A page URL: read its decoded path ("/job/Yaound%C3%A9-…").
			s = u.Path
		}
		if cc := locale.AfricanCountryIn(s); cc != "" {
			return cc, nil
		}
		return "", fmt.Errorf("african_country: no African place in %q", s)
	},
	// title_place keeps the place of a careers-site page title written
	// "<job> in <Place> | <site>" (iCIMS: "Consultant in Kigali | Careers
	// at Rwanda" → "Kigali"), so a later country transform reads the place
	// and not the job title ("Manager, HR" is not Croatia). A value with
	// no "|" (a code or name from structured data) passes through; a title
	// that names no place is an error, so the field falls back.
	"title_place": func(s string, _ transformCtx) (string, error) {
		if m := titlePlaceRe.FindStringSubmatch(s); m != nil {
			return strings.TrimSpace(m[1]), nil
		}
		if !strings.Contains(s, "|") {
			return strings.TrimSpace(s), nil
		}
		return "", fmt.Errorf("title_place: no \" in <place> |\" in %q", s)
	},
	// infer_country maps a free-text location ("Lagos, Nigeria", "Remote,
	// Kenya") onto an ISO 3166-1 alpha-2 code; an unknown place is an
	// error, so the field falls back to the source's country.
	"infer_country": func(s string, _ transformCtx) (string, error) {
		if cc := locale.InferCountry(s); cc != "" {
			return cc, nil
		}
		return "", fmt.Errorf("infer_country: no country in %q", s)
	},
	"parse_date": func(s string, _ transformCtx) (string, error) {
		s = strings.TrimSpace(s)
		for _, layout := range dateLayouts {
			if t, err := time.Parse(layout, s); err == nil {
				return t.UTC().Format(time.RFC3339), nil
			}
		}
		return "", fmt.Errorf("parse_date: unrecognized date %q", s)
	},
	// parse_aspnet_date reads ASP.NET JSON dates ("/Date(1799441999000+0300)/",
	// as the Uganda HCM job portal returns OpenDate/CloseDate). The millisecond
	// count is UTC epoch time; the trailing offset is the server's display zone.
	"parse_aspnet_date": func(s string, _ transformCtx) (string, error) {
		m := aspnetDateRe.FindStringSubmatch(strings.TrimSpace(s))
		if m == nil {
			return "", fmt.Errorf("parse_aspnet_date: unrecognized date %q", s)
		}
		ms, err := strconv.ParseInt(m[1], 10, 64)
		if err != nil {
			return "", fmt.Errorf("parse_aspnet_date: %w", err)
		}
		return time.UnixMilli(ms).UTC().Format(time.RFC3339), nil
	},
}

var aspnetDateRe = regexp.MustCompile(`^/Date\((-?\d+)(?:[+-]\d{4})?\)/$`)

func transformExists(name string) bool {
	_, ok := transformRegistry[name]
	return ok
}

// applyTransforms pipes value through the named transforms in order.
func applyTransforms(value string, names []string, tc transformCtx) (string, error) {
	for _, name := range names {
		fn, ok := transformRegistry[name]
		if !ok {
			return "", fmt.Errorf("unknown transform %q", name)
		}
		out, err := fn(value, tc)
		if err != nil {
			return "", fmt.Errorf("transform %q: %w", name, err)
		}
		value = out
	}
	return value, nil
}
