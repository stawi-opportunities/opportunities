package pdfadverts

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

var months = map[string]time.Month{
	"jan": time.January, "feb": time.February, "mar": time.March, "apr": time.April,
	"may": time.May, "jun": time.June, "jul": time.July, "aug": time.August,
	"sep": time.September, "sept": time.September, "oct": time.October, "nov": time.November, "dec": time.December,
}

const monthRe = `(jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sep(?:t(?:ember)?)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)`

var (
	// "11 December 2026", "7th September, 2026", "1st of May 2026".
	dayMonthYear = regexp.MustCompile(`(?i)\b(\d{1,2})(?:st|nd|rd|th)?\s*(?:of\s+)?` + monthRe + `\.?,?\s+(\d{4})\b`)
	// "December 11, 2026".
	monthDayYear = regexp.MustCompile(`(?i)\b` + monthRe + `\.?\s+(\d{1,2})(?:st|nd|rd|th)?,?\s+(\d{4})\b`)
	// "11/12/2026", "11.12.2026", "11-12-2026": day first, as every
	// publisher onboarded writes it.
	numericDate = regexp.MustCompile(`\b(\d{1,2})[/.\-](\d{1,2})[/.\-](\d{4})\b`)
	// "at 23h59", "at 16:00", "16.00", "4:00 pm", "noon". Only read right
	// after the date.
	clockTime = regexp.MustCompile(`(?i)^[\s,]*(?:at|by|before|not later than)?\s*(\d{1,2})[:h.](\d{2})\s*(am|pm|a\.m\.|p\.m\.|hrs|hours)?`)
)

// parseClosingDate reads the first date in s as a closing date in loc. A
// stated time of day is kept; a date alone closes at the end of that day.
// ok is false when s holds no valid date.
func parseClosingDate(s string, loc *time.Location) (time.Time, bool) {
	type cand struct {
		at, end int
		y, d    int
		m       time.Month
	}
	var best *cand
	consider := func(c cand) {
		if best == nil || c.at < best.at {
			best = &c
		}
	}
	if m := dayMonthYear.FindStringSubmatchIndex(s); m != nil {
		d, _ := strconv.Atoi(s[m[2]:m[3]])
		y, _ := strconv.Atoi(s[m[6]:m[7]])
		consider(cand{at: m[0], end: m[1], y: y, d: d, m: monthOf(s[m[4]:m[5]])})
	}
	if m := monthDayYear.FindStringSubmatchIndex(s); m != nil {
		d, _ := strconv.Atoi(s[m[4]:m[5]])
		y, _ := strconv.Atoi(s[m[6]:m[7]])
		consider(cand{at: m[0], end: m[1], y: y, d: d, m: monthOf(s[m[2]:m[3]])})
	}
	if m := numericDate.FindStringSubmatchIndex(s); m != nil {
		d, _ := strconv.Atoi(s[m[2]:m[3]])
		mo, _ := strconv.Atoi(s[m[4]:m[5]])
		y, _ := strconv.Atoi(s[m[6]:m[7]])
		if mo >= 1 && mo <= 12 {
			consider(cand{at: m[0], end: m[1], y: y, d: d, m: time.Month(mo)})
		}
	}
	if best == nil || best.m == 0 || best.d < 1 || best.y < 2000 || best.y > 2100 {
		return time.Time{}, false
	}
	day := time.Date(best.y, best.m, best.d, 0, 0, 0, 0, loc)
	if day.Day() != best.d || day.Month() != best.m {
		return time.Time{}, false // 31 June and the like
	}
	hour, minute := 23, 59
	if c := clockTime.FindStringSubmatch(s[best.end:]); c != nil {
		h, _ := strconv.Atoi(c[1])
		mi, _ := strconv.Atoi(c[2])
		switch strings.ToLower(strings.ReplaceAll(c[3], ".", "")) {
		case "pm":
			if h < 12 {
				h += 12
			}
		case "am":
			if h == 12 {
				h = 0
			}
		}
		if h <= 23 && mi <= 59 {
			hour, minute = h, mi
		}
	}
	return time.Date(best.y, best.m, best.d, hour, minute, 0, 0, loc), true
}

func monthOf(s string) time.Month {
	s = strings.ToLower(s)
	if m, ok := months[s]; ok {
		return m
	}
	if len(s) >= 3 {
		return months[s[:3]]
	}
	return 0
}
