package business

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
	"github.com/stawi-opportunities/opportunities/pkg/phonenumber"
)

// Post field limits and choices.
const (
	PostDescriptionMin    = 20
	PostDescriptionMax    = 1000
	postTitleMax          = 80
	postOccupationMax     = 60
	postTownMax           = 60
	postBusinessNameMax   = 100
	postPayMax            = 1_000_000_000
	postStartAheadDays    = 90
	postRenewAfterExpired = 60 * 24 * time.Hour
)

// PostDurations are the listing lives a poster can pick, in days: the free
// post's length and every length on sale (the posting catalog's), shortest
// first. The free length is posted only as the free post or with a credit
// of it (bought from an earlier price list) when it is not on sale.
func PostDurations() []int {
	out := append([]int{billing.Posting().FreePostDays}, postingDays()...)
	slices.Sort(out)
	return slices.Compact(out)
}

// DefaultPostDays is the length a post gets when none is picked: the free
// post's.
func DefaultPostDays() int { return billing.Posting().FreePostDays }

// DefaultPaidPostDays is the length offered first to a poster whose free
// post is used: a month where it is on sale, else the shortest length.
func DefaultPaidPostDays() int {
	days := postingDays()
	if slices.Contains(days, 30) || len(days) == 0 {
		return 30
	}
	return days[0]
}

var (
	currencyRe = regexp.MustCompile(`^[A-Z]{3}$`)
	// urlRe: a web address in free text (scheme, www, or a name ending in a
	// common top-level domain).
	urlRe   = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://|\bwww\.|\b[a-z0-9-]+\.(?:com|co|ke|org|net|info|io|me|biz|tz|ug|rw|africa|site|online|xyz|link|ly|app|shop|store)\b)`)
	emailRe = regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`)
	// phoneRunRe: digits with separators that may be a phone number.
	// Any script's digits count, with the separators people put between
	// them ("0712 345 678", "0712/345/678", "０７１２…").
	phoneRunRe = regexp.MustCompile(`\+?\p{Nd}[\p{Nd}\s().,/_·*+-]{6,}\p{Nd}`)
)

var payPeriods = map[string]bool{
	eventsv1.PayPeriodHour: true, eventsv1.PayPeriodDay: true, eventsv1.PayPeriodWeek: true,
	eventsv1.PayPeriodMonth: true, eventsv1.PayPeriodJob: true,
}

var employmentTypes = map[string]bool{"full_time": true, "part_time": true, "temporary": true, "casual": true}

// NormalizePhone returns raw as E.164 ("+254712345678"), reading a number
// written the local way ("0712 345 678") in phoneCountry, the country the
// phone itself is known to be from ("" when it is not). A number in
// international digits is kept even when its range is not a known one. ok is
// false when raw is not a phone number.
func NormalizePhone(raw, phoneCountry string) (string, bool) {
	if n, ok := phonenumber.Normalize(raw, phoneCountry); ok {
		return n, true
	}
	return phonenumber.Plain(raw)
}

// plainText rejects markup and control characters.
func plainText(field, s string) error {
	if strings.IndexFunc(s, func(r rune) bool {
		return (unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t') || unicode.Is(unicode.Cf, r) || r == '<' || r == '>'
	}) >= 0 {
		return fmt.Errorf("%w: %s must be plain text (no < or >)", models.ErrInvalid, field)
	}
	return nil
}

// contactLeak reports why free text must not be published: it holds a web
// address, an email address or a phone number. Seekers apply on the site
// and the poster reaches them through Stawi CV Hire, so a post carries no
// contact details (scrapers and scammers harvest them). country is the
// post's, for numbers written the local way there.
func contactLeak(s, country string) string {
	switch {
	case emailRe.MatchString(s):
		return "an email address"
	case urlRe.MatchString(s):
		return "a web address"
	}
	for _, at := range phoneRunRe.FindAllStringIndex(s, -1) {
		run := s[at[0]:at[1]]
		if looksLikePhone(run) || (phonenumber.LooksLocal(run, country) && !payOrReference(s[:at[0]], s[at[1]:])) {
			return "a phone number"
		}
	}
	return ""
}

const currencyWords = `usd|eur|gbp|chf|kes|ksh|ugx|tzs|rwf|ngn|ghs|zar|egp|aed|sar|qar|inr|rs|pkr|bdt|lkr|php|idr|rp|myr|sgd|thb|vnd|jpy|brl|mxn|cop|ars|clp|cad|aud|nzd|pln|czk|huf|ron|sek|nok|dkk|try`

var (
	// callWordRe ends the text before a number someone is asked to call.
	callWordRe = regexp.MustCompile(`(?i)(?:\b(?:call|calls|tel|telephone|phone|mobile|cell|whats ?app|sms|text|contact|dial|ring|ligue|fone|telefone|celular|telefon|handy|anruf|rufen|appelez|llama|llame|tel[eé]fono|hubungi|telp|hp)|☎|📞)[^\pL\pN]*$`)
	// figureWordRe ends the text before a pay figure or a reference number.
	figureWordRe = regexp.MustCompile(`(?i)(?:\b(?:ref|reference|requisition|req|id|code|licen[cs]e|permit|registration|invoice|salary|pay|paid|pays|wages?|budget|earn|sal[aá]rio|sueldo|salaire|gehalt|lohn|gaji|` +
		`(?:job|vacancy|position|ref|reference|requisition|licen[cs]e|permit|registration|invoice)\s+(?:no|nr|id|code|number)|` + currencyWords + `)|[$€£₹₦₱])[^\pL\pN(+]*$`)
	// payAfterRe starts the text after a pay figure.
	payAfterRe = regexp.MustCompile(`(?i)^\s*(?:/-|[$€£₹₦₱]|(?:` + currencyWords + `)\b|/?\s*(?:an?|per|por|pro|par|im)?\s*(?:month|week|day|hour|year|annum|pm|m[eê]s|monat|mois|bulan|stunde|hora)(?:ly)?\b)`)
)

// payOrReference reports whether the text around a figure says it is pay or
// a reference ("Job ref 98765 43210", "Salary 35500 45750 a month") and not
// a number to call.
func payOrReference(before, after string) bool {
	return !callWordRe.MatchString(before) && (figureWordRe.MatchString(before) || payAfterRe.MatchString(after))
}

// looksLikePhone tells a phone number written any way ("+254 712 345 678",
// "0712/345/678", "712345678") from figures that sit side by side in a job
// ad ("8000-12000 a month", "12,000 - 15,000"): some run of its digit
// groups must read as a whole number. This catches the mobile numbers of
// 0/7/1-prefixed plans in any spacing; phonenumber.LooksLocal reads the
// rest by the rules of the post's country.
func looksLikePhone(run string) bool {
	var groups []string
	var cur strings.Builder
	for _, r := range run {
		if d := digitValue(r); d >= 0 {
			cur.WriteByte(byte('0' + d))
			continue
		}
		if unicode.IsDigit(r) {
			cur.WriteByte('5') // a digit of a script not listed: still a digit
			continue
		}
		if cur.Len() > 0 {
			groups = append(groups, cur.String())
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		groups = append(groups, cur.String())
	}
	if strings.HasPrefix(strings.TrimSpace(run), "+") {
		return len(strings.Join(groups, "")) >= 9
	}
	for i := range groups {
		joined, small := "", true
		for j := i; j < len(groups); j++ {
			joined += groups[j]
			small = small && len(groups[j]) <= 3
			if phoneDigits(joined, small || j == i) {
				return true
			}
		}
	}
	return false
}

// phoneDigits: a local mobile number ("0712345678"), an international one
// without its plus ("254712345678"), or a bare national one ("712345678",
// written as one figure or in short groups).
func phoneDigits(d string, compact bool) bool {
	switch len(d) {
	case 10:
		return d[0] == '0' && (d[1] == '7' || d[1] == '1')
	case 12:
		return d[0] == '2' && (d[3] == '7' || d[3] == '1') && phonenumber.IsValid("+"+d)
	case 9:
		return compact && (d[0] == '7' || d[0] == '1')
	}
	return false
}

// digitValue is r's value as a decimal digit in any script, or -1.
func digitValue(r rune) int {
	for _, zero := range []rune{'0', '０', '٠', '۰', '०'} {
		if r >= zero && r <= zero+9 {
			return int(r - zero)
		}
	}
	return -1
}

// PostContent is a validated post.
type PostContent struct {
	Occupation, Title, Description, Town, Country string
	PayMin, PayMax                                int64
	PayCurrency, PayPeriod, EmploymentType        string
	StartDate                                     *time.Time
	BusinessName                                  string
}

// PostInput is a post as the poster wrote it.
type PostInput struct {
	Occupation, Title, Description, Town, Country string
	PayMin, PayMax                                int64
	PayCurrency, PayPeriod, EmploymentType        string
	StartDate                                     string
	BusinessName                                  string
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// ValidatePost checks and normalises a post (now is the poster's day).
func ValidatePost(in PostInput, now time.Time) (PostContent, error) {
	out := PostContent{
		Occupation:  oneLine(in.Occupation),
		Title:       oneLine(in.Title),
		Description: strings.TrimSpace(strings.ReplaceAll(in.Description, "\r\n", "\n")),
		Town:        oneLine(in.Town),
		Country:     strings.ToUpper(strings.TrimSpace(in.Country)),
	}
	if out.Country == "" {
		return PostContent{}, fmt.Errorf("%w: say which country the job is in", models.ErrInvalid)
	}
	if !locale.IsCountry(out.Country) {
		return PostContent{}, fmt.Errorf("%w: country must be a 2-letter country code", models.ErrInvalid)
	}
	fields := []struct{ name, val string }{
		{"job type", out.Occupation}, {"title", out.Title}, {"description", out.Description}, {"town", out.Town},
	}
	for _, f := range fields {
		if err := plainText(f.name, f.val); err != nil {
			return PostContent{}, err
		}
	}
	switch n := len([]rune(out.Occupation)); {
	case n < 2 || n > postOccupationMax:
		return PostContent{}, fmt.Errorf("%w: pick a job type", models.ErrInvalid)
	}
	if out.Title == "" {
		out.Title = out.Occupation
	}
	if len([]rune(out.Title)) > postTitleMax {
		return PostContent{}, fmt.Errorf("%w: title over %d characters", models.ErrInvalid, postTitleMax)
	}
	switch n := len([]rune(out.Description)); {
	case n < PostDescriptionMin:
		return PostContent{}, fmt.Errorf("%w: describe the job in at least %d characters", models.ErrInvalid, PostDescriptionMin)
	case n > PostDescriptionMax:
		return PostContent{}, fmt.Errorf("%w: description over %d characters", models.ErrInvalid, PostDescriptionMax)
	}
	// Every field that is shown publicly is checked, not only the text.
	for _, f := range []struct{ name, val string }{
		{"job type", out.Occupation}, {"title", out.Title}, {"description", out.Description},
		{"town", out.Town}, {"business name", in.BusinessName},
	} {
		if leak := contactLeak(f.val, out.Country); leak != "" {
			return PostContent{}, fmt.Errorf("%w: the %s has %s; leave contact details out: seekers apply on Stawi CV and you see them in your applicants", models.ErrInvalid, f.name, leak)
		}
	}
	if n := len([]rune(out.Town)); n < 2 || n > postTownMax {
		return PostContent{}, fmt.Errorf("%w: say which town the job is in", models.ErrInvalid)
	}
	if err := validatePay(in, &out); err != nil {
		return PostContent{}, err
	}
	if t := strings.TrimSpace(in.EmploymentType); t != "" {
		if !employmentTypes[t] {
			return PostContent{}, fmt.Errorf("%w: employment type must be full_time, part_time, temporary or casual", models.ErrInvalid)
		}
		out.EmploymentType = t
	}
	if d := strings.TrimSpace(in.StartDate); d != "" {
		day, err := time.Parse(time.DateOnly, d)
		if err != nil {
			return PostContent{}, fmt.Errorf("%w: start date must be YYYY-MM-DD", models.ErrInvalid)
		}
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		if day.Before(today.AddDate(0, 0, -1)) || day.After(today.AddDate(0, 0, postStartAheadDays)) {
			return PostContent{}, fmt.Errorf("%w: start date must be within the next %d days", models.ErrInvalid, postStartAheadDays)
		}
		out.StartDate = &day
	}
	if b := strings.TrimSpace(in.BusinessName); b != "" {
		display, _, err := NormalizeWorkspaceName(b)
		if err != nil {
			return PostContent{}, fmt.Errorf("%w: business name must be a plain name of 2-%d characters (no links)", models.ErrInvalid, postBusinessNameMax)
		}
		out.BusinessName = display
	}
	return out, nil
}

func validatePay(in PostInput, out *PostContent) error {
	if in.PayMin == 0 && in.PayMax == 0 {
		return nil
	}
	if in.PayMin < 0 || in.PayMax < 0 || in.PayMin > postPayMax || in.PayMax > postPayMax {
		return fmt.Errorf("%w: pay is out of range", models.ErrInvalid)
	}
	if in.PayMin > 0 && in.PayMax > 0 && in.PayMin > in.PayMax {
		return fmt.Errorf("%w: lowest pay is above the highest", models.ErrInvalid)
	}
	period := strings.TrimSpace(in.PayPeriod)
	if !payPeriods[period] {
		return fmt.Errorf("%w: say whether the pay is per hour, day, week, month or for the job", models.ErrInvalid)
	}
	cur := strings.ToUpper(strings.TrimSpace(in.PayCurrency))
	if cur == "" {
		cur = locale.Currency(out.Country)
	}
	if !currencyRe.MatchString(cur) {
		return fmt.Errorf("%w: pay currency must be a 3-letter code", models.ErrInvalid)
	}
	out.PayMin, out.PayMax, out.PayCurrency, out.PayPeriod = in.PayMin, in.PayMax, cur, period
	return nil
}

// validDuration returns the listing life in days (0: the default).
func validDuration(days int32) (int, error) {
	if days == 0 {
		return DefaultPostDays(), nil
	}
	all := PostDurations()
	if slices.Contains(all, int(days)) {
		return int(days), nil
	}
	parts := make([]string, len(all))
	for i, d := range all {
		parts[i] = strconv.Itoa(d)
	}
	return 0, fmt.Errorf("%w: a post runs for %s days", models.ErrInvalid, strings.Join(parts, ", "))
}

// contentHash fingerprints what the public sees of a post.
func contentHash(c PostContent) string {
	h := sha256.New()
	for _, part := range []string{
		c.Occupation, c.Title, c.Description, c.Town, c.Country, c.BusinessName,
		strconv.FormatInt(c.PayMin, 10), strconv.FormatInt(c.PayMax, 10), c.PayCurrency, c.PayPeriod,
	} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
