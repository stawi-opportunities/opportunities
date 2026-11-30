//go:build eval

package matchingeval

import (
	"regexp"
	"strings"
)

// The hard rule checks are written independently of the matching code on
// purpose: the eval must not share the system's own location or seniority
// logic, or it would grade the system against itself.

// Location compatibility outcomes.
const (
	LocOK           = "ok"
	LocIncompatible = "incompatible"
	LocUnknown      = "unknown"
)

// africaPlaces lists, per accepted country, the names a listing uses for it.
var africaPlaces = map[string][]string{
	"KE": {"kenya", "nairobi", "mombasa", "kisumu", "nakuru", "eldoret", "thika"},
	"NG": {"nigeria", "lagos", "abuja", "port harcourt", "ibadan", "kano", "enugu", "benin city", "ikeja", "lekki"},
	"GH": {"ghana", "accra", "kumasi", "tema", "takoradi", "tamale"},
	"UG": {"uganda", "kampala", "entebbe", "jinja", "gulu", "mbarara"},
	"ZA": {"south africa", "johannesburg", "cape town", "durban", "pretoria", "sandton", "gauteng", "kwazulu", "mpumalanga", "western cape", "port elizabeth", "gqeberha", "centurion", "midrand", "stellenbosch"},
	"TZ": {"tanzania", "dar es salaam", "arusha", "dodoma"},
	"RW": {"rwanda", "kigali"},
	"ET": {"ethiopia", "addis ababa"},
}

// remoteRestrictions are places a remote listing is commonly limited to.
var remoteRestrictions = []string{
	"uk", "u.k.", "united kingdom", "england", "scotland", "wales", "ireland", "london", "manchester", "belfast",
	"us", "u.s.", "usa", "united states", "america", "canada", "mexico", "brazil", "latam", "latin america",
	"europe", "eu", "emea", "germany", "deutschland", "france", "spain", "portugal", "italy", "netherlands",
	"nederland", "belgium", "switzerland", "schweiz", "austria", "poland", "sweden", "denmark", "norway", "finland",
	"australia", "new zealand", "india", "israel", "singapore", "japan", "philippines", "apac", "berlin", "munich",
	"hamburg", "paris", "amsterdam", "zurich", "zürich", "homeoffice",
}

var openWorld = []string{"worldwide", "anywhere", "global", "africa", "any location", "international"}

// countryCodes maps names a listing's country column may hold onto ISO-2.
var countryCodes = map[string]string{
	"kenya": "KE", "nigeria": "NG", "ghana": "GH", "uganda": "UG", "south africa": "ZA",
	"tanzania": "TZ", "rwanda": "RW", "ethiopia": "ET",
}

func normCountry(s string) string {
	s = strings.TrimSpace(s)
	if len(s) == 2 {
		return strings.ToUpper(s)
	}
	if c, ok := countryCodes[strings.ToLower(s)]; ok {
		return c
	}
	return strings.ToUpper(s)
}

func hasWord(text, word string) bool {
	re := regexp.MustCompile(`(^|[^\pL])` + regexp.QuoteMeta(word) + `($|[^\pL])`)
	return re.MatchString(text)
}

func anyWord(text string, words []string) bool {
	for _, w := range words {
		if hasWord(text, w) {
			return true
		}
	}
	return false
}

func jobIsRemote(j Job) bool {
	if j.Remote {
		return true
	}
	rt := strings.ToLower(j.Attr("remote_type"))
	return rt == "remote"
}

func jobLocationText(j Job) string {
	return strings.ToLower(strings.Join([]string{j.Attr("location_text"), j.City, j.Region}, " "))
}

// jobInCountry reports whether the listing names the given country.
func jobInCountry(j Job, cc string) bool {
	if normCountry(j.Country) == cc || normCountry(j.Attr("country")) == cc {
		return true
	}
	loc := jobLocationText(j)
	if hasWord(loc, strings.ToLower(cc)) {
		return true
	}
	return anyWord(loc, africaPlaces[cc])
}

// LocationCompat judges whether a listing's location suits the case.
func LocationCompat(c Case, j Job) string {
	loc := jobLocationText(j)
	if jobIsRemote(j) {
		if !c.RemoteOK && !c.RemoteOnly {
			// Remote work they did not ask for is still workable unless it is
			// limited to somewhere they are not.
			for _, cc := range c.AcceptCountries {
				if jobInCountry(j, cc) {
					return LocOK
				}
			}
		}
		for _, cc := range append([]string{c.HomeCountry}, c.AcceptCountries...) {
			if jobInCountry(j, cc) {
				return LocOK
			}
		}
		if anyWord(loc, openWorld) {
			return LocOK
		}
		if anyWord(loc, remoteRestrictions) {
			return LocIncompatible
		}
		country := normCountry(firstNonEmpty(j.Country, j.Attr("country")))
		if country != "" && !contains(c.AcceptCountries, country) && country != c.HomeCountry {
			return LocIncompatible
		}
		return LocOK
	}
	if c.RemoteOnly {
		return LocIncompatible
	}
	for _, cc := range c.AcceptCountries {
		if jobInCountry(j, cc) {
			return LocOK
		}
	}
	if strings.TrimSpace(loc) == "" && j.Country == "" && j.Attr("country") == "" {
		return LocUnknown
	}
	return LocIncompatible
}

// Seniority bands, ordered.
var bandRank = map[string]int{"intern": 0, "entry": 1, "junior": 1, "mid": 2, "senior": 3, "lead": 4, "executive": 5}

var (
	reIntern = regexp.MustCompile(`(?i)\b(intern|internship|trainee|attachment|werkstudent|praktikum|praktikant|apprentice|ausbildung|stagiaire|stage|alternance|working student)\b`)
	reEntry  = regexp.MustCompile(`(?i)\b(junior|jr\.?|entry[- ]level|graduate|grad|new grad|associate)\b`)
	reSenior = regexp.MustCompile(`(?i)\b(senior|sr\.?|principal|staff)\b`)
	reLead   = regexp.MustCompile(`(?i)\b(lead|head|manager|supervisor|team lead)\b`)
	reExec   = regexp.MustCompile(`(?i)\b(director|chief|vp|vice president|cto|ceo|cfo|coo|cmo|partner|managing director|general manager|country manager)\b`)
)

// TitleBand infers a listing's seniority band from its title ("" = no cue).
func TitleBand(title string) string {
	switch {
	case reIntern.MatchString(title):
		return "intern"
	case reExec.MatchString(title):
		return "executive"
	case reSenior.MatchString(title):
		return "senior"
	case reEntry.MatchString(title):
		return "entry"
	case reLead.MatchString(title):
		return "lead"
	}
	return ""
}

// SeniorityGap is how many bands the listing is from the nearest acceptable
// band (0 = fits or no cue). Negative = too junior, positive = too senior.
func SeniorityGap(c Case, j Job) int {
	band := TitleBand(j.Title)
	if band == "" {
		return 0
	}
	r := bandRank[band]
	best := 99
	for _, a := range c.AcceptableSeniority {
		ar, ok := bandRank[a]
		if !ok {
			continue
		}
		d := r - ar
		if abs(d) < abs(best) {
			best = d
		}
	}
	if best == 99 {
		return 0
	}
	// "Manager"/"lead" titles span mid to senior: one band of slack upward.
	if band == "lead" && best == 1 {
		return 0
	}
	return best
}

// LanguageOK reports whether the listing's language is one the case works in.
func LanguageOK(c Case, j Job) bool {
	lang := strings.ToLower(strings.TrimSpace(j.Attr("language")))
	if lang == "" {
		return true
	}
	return contains(c.Languages, lang)
}

// WrongRoleHit returns the case's wrong-role phrase the title contains, if any.
func WrongRoleHit(c Case, j Job) string {
	t := strings.ToLower(j.Title)
	for _, w := range c.WrongRoles {
		if w != "" && hasWord(t, strings.ToLower(w)) {
			return w
		}
	}
	return ""
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if strings.EqualFold(v, x) {
			return true
		}
	}
	return false
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func firstNonEmpty(xs ...string) string {
	for _, x := range xs {
		if strings.TrimSpace(x) != "" {
			return x
		}
	}
	return ""
}
