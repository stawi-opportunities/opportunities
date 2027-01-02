package fairness

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
)

var reFourDigitYear = regexp.MustCompile(`\b(19|20)\d{2}\b`)

// GraduationYearBand derives a fixed band from structured education history
// rows. Only end_date values are read: free-text education, start_date and
// "present" are ignored. If no row has a parseable completion year, the
// explicit unknown band is returned. The latest completion year across all
// rows is used (for example a degree after secondary school).
func GraduationYearBand(history []map[string]any) string {
	latest := 0
	for _, row := range history {
		if row == nil {
			continue
		}
		for _, key := range []string{"end_date", "endDate", "graduation_year", "completion_year"} {
			raw, ok := row[key]
			if !ok {
				continue
			}
			if y := latestYear(raw); y > latest {
				latest = y
			}
		}
	}
	return GraduationBandForYear(latest)
}

// GraduationYearBandJSON is GraduationYearBand for the stored jsonb text.
func GraduationYearBandJSON(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "[]" || raw == "null" {
		return GraduationBandUnknown
	}
	var history []map[string]any
	if err := json.Unmarshal([]byte(raw), &history); err != nil {
		return GraduationBandUnknown
	}
	return GraduationYearBand(history)
}

// GraduationBandForYear maps a completion year to its fixed band; zero or an
// out-of-range year maps to unknown.
func GraduationBandForYear(year int) string {
	switch {
	case year <= 0:
		return GraduationBandUnknown
	case year <= 2009:
		return GraduationBandThrough2009
	case year <= 2014:
		return GraduationBand2010_2014
	case year <= 2019:
		return GraduationBand2015_2019
	case year <= 2024:
		return GraduationBand2020_2024
	default:
		return GraduationBand2025Plus
	}
}

func latestYear(v any) int {
	var text string
	switch x := v.(type) {
	case string:
		text = x
	case json.Number:
		text = x.String()
	case float64:
		if x != float64(int64(x)) {
			return 0
		}
		text = strconv.FormatInt(int64(x), 10)
	case int:
		text = strconv.Itoa(x)
	case int64:
		text = strconv.FormatInt(x, 10)
	default:
		return 0
	}
	text = strings.TrimSpace(text)
	if text == "" || strings.EqualFold(text, "present") || strings.EqualFold(text, "current") {
		return 0
	}
	matches := reFourDigitYear.FindAllString(text, -1)
	latest := 0
	for _, m := range matches {
		y, err := strconv.Atoi(m)
		if err != nil {
			continue
		}
		// Bounds reject phone numbers, dates and other stray digit runs while
		// allowing normal career spans.
		if y < 1940 || y > 2100 {
			continue
		}
		if y > latest {
			latest = y
		}
	}
	return latest
}

// SchoolTier always returns the explicit unknown bucket. Stored profiles have
// no school-tier field, and no tier is inferred from institution names.
func SchoolTier() string { return SchoolTierUnknown }

// OccupationFromFields derives the normalized occupation key from the same
// profile fields used by matching, falling back to the first preferred role.
func OccupationFromFields(targetTitle, currentTitle, preferredRoles string) string {
	title := strings.TrimSpace(targetTitle)
	if title == "" {
		title = strings.TrimSpace(currentTitle)
	}
	if title == "" {
		for _, part := range domain.SplitList(preferredRoles) {
			if p := strings.TrimSpace(part); p != "" {
				title = p
				break
			}
		}
	}
	return NormalizeOccupation(title)
}

// NormalizeOccupation mirrors matching.NormalizeOccupation and maps empty
// titles to the explicit unknown bucket.
func NormalizeOccupation(title string) string {
	if strings.TrimSpace(title) == "" {
		return OccupationUnknown
	}
	return matching.NormalizeOccupation(title)
}

// NormalizeSeniority maps a listing seniority string to a stable lower-case
// key; missing values are explicit unknown.
func NormalizeSeniority(s string) string {
	s = strings.ToLower(strings.Join(strings.Fields(s), " "))
	if s == "" {
		return "unknown"
	}
	return s
}

// NormalizeLocation maps a listing to a location cell: remote or ISO country.
func NormalizeLocation(country string, remote bool) string {
	if remote {
		return "remote"
	}
	return NormalizeLocationCell(country)
}

// NormalizeLocationCell normalizes an already chosen location value, keeping
// the remote marker lower case and country codes upper case.
func NormalizeLocationCell(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	if strings.EqualFold(s, "remote") {
		return "remote"
	}
	return strings.ToUpper(s)
}

// WindowFor returns the bounded window for a requested number of days.
func WindowFor(days int, now time.Time) (since, until time.Time) {
	if days < 1 {
		days = DefaultWindowDays
	}
	if days > MaximumWindowDays {
		days = MaximumWindowDays
	}
	until = now.UTC()
	since = until.Add(-time.Duration(days) * 24 * time.Hour)
	return since, until
}
