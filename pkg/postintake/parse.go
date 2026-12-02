// Package postintake reads a job post sent as a WhatsApp or SMS message
// into a draft the poster confirms on the site. Posters write it in English
// or Swahili, one field per line:
//
//	KAZI: Mfanyakazi wa nyumbani        JOB: House help
//	MJI: Kisumu                         TOWN: Kisumu
//	MSHAHARA: 12,000 kwa mwezi          PAY: 12,000 a month
//	KUANZA: sasa                        START: now
//	MAWASILIANO: whatsapp               CONTACT: call / whatsapp / both
//	MAELEZO: Kupika na kufua nguo.      DETAILS: Cook and wash clothes.
//
// The parse never publishes anything: it only fills a form the poster
// reviews after signing in with the same phone number.
package postintake

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/stawi-opportunities/opportunities/pkg/roles"
)

// Field names a draft can miss (the help reply lists them).
const (
	FieldJob     = "job"
	FieldTown    = "town"
	FieldDetails = "details"
)

// Draft is what a message said, in the post form's terms.
type Draft struct {
	Occupation string `json:"occupation"`
	Town       string `json:"town"`
	// Description is the details line(s), as written.
	Description string `json:"description"`
	PayMin      int64  `json:"pay_min,omitempty"`
	PayMax      int64  `json:"pay_max,omitempty"`
	// PayPeriod is hour, day, week, month or job ("" when not said).
	PayPeriod string `json:"pay_period,omitempty"`
	// StartDate is YYYY-MM-DD; "" is as soon as possible.
	StartDate string `json:"start_date,omitempty"`
	// ContactMethod is call, whatsapp or both.
	ContactMethod string `json:"contact_method"`
	// Lang is "sw" when the message used the Swahili keys, else "en".
	Lang string `json:"lang"`
}

// Result is a parsed message: the draft and the required fields it lacks.
type Result struct {
	Draft   Draft
	Missing []string
	// Labelled is true when the message used at least one label: it was
	// meant as a job post (a bare "hi" is not, and gets no reply).
	Labelled bool
}

// Complete reports whether the draft has every required field.
func (r Result) Complete() bool { return len(r.Missing) == 0 }

type key struct {
	field string
	sw    bool
}

// keys maps each label (lower case) to its field.
var keys = map[string]key{
	"job": {FieldJob, false}, "job type": {FieldJob, false}, "work": {FieldJob, false},
	"kazi": {FieldJob, true}, "aina ya kazi": {FieldJob, true},
	"town": {FieldTown, false}, "place": {FieldTown, false}, "location": {FieldTown, false},
	"mji": {FieldTown, true}, "mahali": {FieldTown, true}, "eneo": {FieldTown, true},
	"pay": {"pay", false}, "salary": {"pay", false}, "mshahara": {"pay", true}, "malipo": {"pay", true},
	"start": {"start", false}, "starts": {"start", false}, "kuanza": {"start", true}, "anza": {"start", true},
	"contact": {"contact", false}, "mawasiliano": {"contact", true}, "simu": {"contact", true},
	"details": {FieldDetails, false}, "description": {FieldDetails, false}, "about": {FieldDetails, false},
	"maelezo": {FieldDetails, true}, "maelezo ya kazi": {FieldDetails, true},
}

// labelRe: "KEY: value", "KEY - value", "KEY = value" (the key one to four
// words long).
var labelRe = regexp.MustCompile(`^\s*\*?([A-Za-z]+(?:\s+[A-Za-z]+){0,3})\*?\s*([:=\-–])\s*(.*)$`)

// maxMessage bounds the text read (WhatsApp allows 4096 characters).
const maxMessage = 4096

// Parse reads a message sent on day now (the poster's local day).
func Parse(text string, now time.Time) Result {
	if len(text) > maxMessage {
		text = text[:maxMessage]
	}
	values := map[string]string{}
	var swahili, english int
	current := ""
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if m := labelRe.FindStringSubmatch(line); m != nil {
			k, ok := keys[strings.ToLower(strings.Join(strings.Fields(m[1]), " "))]
			// Inside the details only "KEY:" starts a new field ("Work -
			// Monday to Saturday" is part of the details), and a field
			// already given keeps its first value.
			if current == FieldDetails && m[2] != ":" {
				ok = false
			}
			if ok && values[k.field] != "" && k.field != FieldDetails {
				ok = false
			}
			if ok {
				current = k.field
				if k.sw {
					swahili++
				} else {
					english++
				}
				values[current] = appendLine(values[current], m[3])
				continue
			}
		}
		// A line without a known label continues the details (the only
		// field that runs over several lines).
		if current == FieldDetails {
			values[current] = appendLine(values[current], line)
		}
	}
	d := Draft{
		Occupation:    occupation(values[FieldJob]),
		Town:          oneLine(values[FieldTown]),
		Description:   strings.TrimSpace(values[FieldDetails]),
		StartDate:     startDate(values["start"], now),
		ContactMethod: contactMethod(values["contact"]),
		Lang:          "en",
	}
	if swahili > english {
		d.Lang = "sw"
	}
	d.PayMin, d.PayMax, d.PayPeriod = pay(values["pay"])
	var missing []string
	for _, f := range []struct{ name, val string }{
		{FieldJob, d.Occupation}, {FieldTown, d.Town}, {FieldDetails, d.Description},
	} {
		if f.val == "" {
			missing = append(missing, f.name)
		}
	}
	return Result{Draft: d, Missing: missing, Labelled: swahili+english > 0}
}

func appendLine(have, line string) string {
	line = strings.TrimSpace(line)
	switch {
	case line == "":
		return have
	case have == "":
		return line
	}
	return have + "\n" + line
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// occupation names the job by its usual English name when it is a known
// occupation ("Mpishi" → "Cook"), else as written.
func occupation(s string) string {
	s = oneLine(s)
	if s == "" {
		return ""
	}
	if en, ok := roles.Canonical(s); ok {
		s = en
	}
	r := []rune(s)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

var (
	// amountRe: "12000", "12,000", "12,500.50", "12k", "1.5k".
	amountRe = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)*)\s*(k)?\b`)
	// rangeRe: two amounts joined as a range ("12k-15k", "800 to 1000",
	// "12000 hadi 15000").
	rangeRe = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)*)\s*(k)?\s*(?:-|–|to|hadi|mpaka)\s*(\d+(?:[.,]\d+)*)\s*(k)?\b`)
	periods = []struct {
		re     *regexp.Regexp
		period string
	}{
		{regexp.MustCompile(`(?i)\b(?:per\s+|a\s+|kwa\s+)?(?:hour|hr|saa)\b|/\s*hr?\b|hourly`), "hour"},
		{regexp.MustCompile(`(?i)\b(?:per\s+|a\s+|kwa\s+)?(?:day|siku)\b|daily|/\s*day\b`), "day"},
		{regexp.MustCompile(`(?i)\b(?:per\s+|a\s+|kwa\s+)?(?:week|wiki)\b|weekly|/\s*wk\b`), "week"},
		// "15000 pm" is a month's pay; "8 pm" is a time, so pm counts only
		// right after an amount of three or more figures (or "15k pm").
		{regexp.MustCompile(`(?i)\b(?:per\s+|a\s+|kwa\s+)?(?:month|mwezi)\b|monthly|(?:\d{3,}|\d\s*k)\s*/?\s*p\.?m\b|/\s*month\b`), "month"},
		{regexp.MustCompile(`(?i)\b(?:per\s+|for\s+the\s+|kwa\s+)?(?:job|kazi\s+yote|contract)\b`), "job"},
	}
)

// pay reads "12,000 kwa mwezi", "12k-15k per month", "800 a day". Only
// amounts joined as a range make one ("500 per day, 6 days a week" is 500).
func pay(s string) (lo, hi int64, period string) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0, ""
	}
	if m := rangeRe.FindStringSubmatch(s); m != nil {
		a, okA := amount(m[1], m[2] != "")
		b, okB := amount(m[3], m[4] != "")
		// "12-15k" is 12k to 15k; "800-1k" is 800 to 1000.
		if m[2] == "" && m[4] != "" && a*1000 <= b {
			a *= 1000
		}
		if okA && okB {
			lo, hi = min(a, b), max(a, b)
		}
	}
	if hi == 0 {
		m := amountRe.FindStringSubmatch(s)
		if m == nil {
			return 0, 0, ""
		}
		n, ok := amount(m[1], m[2] != "")
		if !ok {
			return 0, 0, ""
		}
		lo, hi = 0, n
	}
	for _, p := range periods {
		if p.re.MatchString(s) {
			return lo, hi, p.period
		}
	}
	return lo, hi, ""
}

// amount is a figure written "12,000", "12.000" or "12,500.50" (the cents
// dropped); with k it is thousands ("1.5k").
func amount(digits string, thousands bool) (int64, bool) {
	whole, frac := digits, ""
	// A last separator followed by one or two figures is a decimal point.
	if i := strings.LastIndexAny(digits, ".,"); i >= 0 && len(digits)-i-1 <= 2 {
		whole, frac = digits[:i], digits[i+1:]
	}
	whole = strings.NewReplacer(",", "", ".", "").Replace(whole)
	n, err := strconv.ParseInt(whole, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}
	if thousands {
		f, _ := strconv.ParseFloat("0."+frac, 64)
		n = n*1000 + int64(f*1000)
	}
	if n <= 0 || n > 1_000_000_000 {
		return 0, false
	}
	return n, true
}

var eat = time.FixedZone("EAT", 3*60*60)

var (
	soonRe     = regexp.MustCompile(`(?i)\b(?:now|asap|immediately|today|sasa|haraka|leo|mara\s+moja)\b`)
	tomorrowRe = regexp.MustCompile(`(?i)\b(?:tomorrow|kesho)\b`)
	dmyRe      = regexp.MustCompile(`\b(\d{1,2})[/.\-](\d{1,2})(?:[/.\-](\d{2,4}))?\b`)
	isoRe      = regexp.MustCompile(`\b(\d{4})-(\d{2})-(\d{2})\b`)
)

// startDate reads "now", "kesho", "5/12", "05/12/2026" (day first, as
// East Africa writes dates) or "2026-12-05"; "" for as soon as possible
// or anything unclear (the poster sets it on the form).
func startDate(s string, now time.Time) string {
	s = strings.TrimSpace(s)
	// "kesho" is tomorrow where the poster is: East Africa Time (UTC+3,
	// no daylight saving) covers Kenya, Uganda and Tanzania.
	local := now.In(eat)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	switch {
	case s == "", soonRe.MatchString(s):
		return ""
	case tomorrowRe.MatchString(s):
		return today.AddDate(0, 0, 1).Format(time.DateOnly)
	}
	if m := isoRe.FindStringSubmatch(s); m != nil {
		if t, err := time.Parse(time.DateOnly, m[0]); err == nil && !t.Before(today) {
			return t.Format(time.DateOnly)
		}
		return ""
	}
	if m := dmyRe.FindStringSubmatch(s); m != nil {
		day, _ := strconv.Atoi(m[1])
		month, _ := strconv.Atoi(m[2])
		year := today.Year()
		if m[3] != "" {
			year, _ = strconv.Atoi(m[3])
			if year < 100 {
				year += 2000
			}
		}
		t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
		if t.Day() != day || int(t.Month()) != month {
			return "" // 31/02
		}
		if m[3] == "" && t.Before(today) {
			t = t.AddDate(1, 0, 0) // "5/1" in December is next January
		}
		if t.Before(today) {
			return ""
		}
		return t.Format(time.DateOnly)
	}
	return ""
}

var (
	bothRe     = regexp.MustCompile(`(?i)\b(?:both|zote|vyote|all|call\s+(?:or|and|&|/)\s+whatsapp|whatsapp\s+(?:or|and|&|/)\s+call)\b`)
	whatsappRe = regexp.MustCompile(`(?i)\b(?:whatsapp|watsapp|whatsap|wtsp|wap)\b`)
	callRe     = regexp.MustCompile(`(?i)\b(?:call|piga|phone|simu|sms)\b`)
)

func contactMethod(s string) string {
	switch {
	case bothRe.MatchString(s):
		return "both"
	case whatsappRe.MatchString(s) && callRe.MatchString(s):
		return "both"
	case whatsappRe.MatchString(s):
		return "whatsapp"
	case callRe.MatchString(s):
		return "call"
	}
	return "both"
}
