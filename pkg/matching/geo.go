package matching

import (
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode"

	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

// Place resolution for listings and job seekers. Most of the catalogue has no
// country column (boards publish a free-text location such as "London" or
// "Remote (UK)"), so the matcher reads the location text itself: a listing
// on-site in Berlin is not a match for someone in Nairobi, and "remote, US
// only" is not open to them either.

// Region tokens a listing may be limited to.
const (
	RegionAfrica       = "africa"
	RegionEurope       = "europe"
	RegionNorthAmerica = "north_america"
	RegionLatAm        = "latam"
	RegionAsiaPacific  = "apac"
	RegionMiddleEast   = "middle_east"
	// RegionEMEA spans Europe, the Middle East and Africa.
	RegionEMEA = "emea"
)

// countryNames maps lower-case country names (and common variants) to ISO-2.
var countryNames = map[string]string{
	"kenya": "KE", "nigeria": "NG", "ghana": "GH", "uganda": "UG", "south africa": "ZA", "tanzania": "TZ",
	"rwanda": "RW", "ethiopia": "ET", "zambia": "ZM", "zimbabwe": "ZW", "botswana": "BW", "namibia": "NA",
	"malawi": "MW", "mozambique": "MZ", "cameroon": "CM", "senegal": "SN", "ivory coast": "CI",
	"côte d'ivoire": "CI", "cote d'ivoire": "CI", "egypt": "EG", "morocco": "MA", "tunisia": "TN",
	"algeria": "DZ", "sierra leone": "SL", "liberia": "LR", "gambia": "GM", "somalia": "SO", "sudan": "SD",
	"south sudan": "SS", "burundi": "BI", "dr congo": "CD", "drc": "CD", "democratic republic of the congo": "CD",
	"mauritius": "MU", "angola": "AO", "benin": "BJ", "togo": "TG", "mali": "ML", "burkina faso": "BF",
	"niger": "NE", "chad": "TD", "madagascar": "MG", "lesotho": "LS", "eswatini": "SZ",
	"united kingdom": "GB", "uk": "GB", "u.k.": "GB", "great britain": "GB", "britain": "GB", "england": "GB",
	"scotland": "GB", "wales": "GB", "northern ireland": "GB", "ireland": "IE",
	"germany": "DE", "deutschland": "DE", "france": "FR", "spain": "ES", "españa": "ES", "portugal": "PT",
	"italy": "IT", "italia": "IT", "netherlands": "NL", "nederland": "NL", "the netherlands": "NL",
	"belgium": "BE", "belgië": "BE", "belgique": "BE", "switzerland": "CH", "schweiz": "CH", "suisse": "CH",
	"austria": "AT", "österreich": "AT", "poland": "PL", "polska": "PL", "czechia": "CZ", "czech republic": "CZ",
	"slovakia": "SK", "hungary": "HU", "romania": "RO", "bulgaria": "BG", "croatia": "HR", "slovenia": "SI",
	"serbia": "RS", "greece": "GR", "cyprus": "CY", "malta": "MT", "sweden": "SE", "norway": "NO",
	"denmark": "DK", "finland": "FI", "iceland": "IS", "estonia": "EE", "latvia": "LV", "lithuania": "LT",
	"luxembourg": "LU", "ukraine": "UA", "turkey": "TR", "türkiye": "TR",
	"united states": "US", "united states of america": "US", "usa": "US", "u.s.": "US", "u.s.a.": "US", "us": "US",
	"america": "US", "canada": "CA", "mexico": "MX", "méxico": "MX", "brazil": "BR", "brasil": "BR",
	"argentina": "AR", "chile": "CL", "colombia": "CO", "peru": "PE",
	"australia": "AU", "new zealand": "NZ", "india": "IN", "singapore": "SG", "japan": "JP", "china": "CN",
	"hong kong": "HK", "philippines": "PH", "indonesia": "ID", "malaysia": "MY", "vietnam": "VN",
	"thailand": "TH", "pakistan": "PK", "bangladesh": "BD", "south korea": "KR", "korea": "KR",
	"israel": "IL", "united arab emirates": "AE", "uae": "AE", "saudi arabia": "SA", "qatar": "QA",
}

// ambiguousNames are country names that are more often something else in a
// listing's place or title: Georgia is also a US state, Jordan and Chad also
// people, Jersey also New Jersey.
var ambiguousNames = map[string]bool{"georgia": true, "jersey": true, "jordan": true, "heard and mcdonald islands": true}

func init() {
	// Every other country, by the names the crawl reads (pkg/locale), so a
	// seeker in Nepal or Ecuador is matched like one in Kenya or Germany.
	for name, cc := range locale.Names() {
		if _, known := countryNames[name]; !known && !ambiguousNames[name] {
			countryNames[name] = cc
		}
	}
}

// cityCountries maps cities (and regions) listings name on their own.
var cityCountries = map[string]string{
	// Africa
	"nairobi": "KE", "mombasa": "KE", "kisumu": "KE", "nakuru": "KE", "eldoret": "KE", "thika": "KE",
	"nyeri": "KE", "kisii": "KE", "naivasha": "KE", "westlands": "KE", "kericho": "KE", "machakos": "KE",
	"kiambu": "KE", "garissa": "KE", "malindi": "KE", "kakamega": "KE", "meru": "KE", "nanyuki": "KE", "diani": "KE",
	"warri": "NG", "onitsha": "NG", "jos": "NG", "ilorin": "NG", "abeokuta": "NG", "akure": "NG", "calabar": "NG",
	"victoria island": "NG", "yaba": "NG", "sunyani": "GH", "cape coast": "GH", "koforidua": "GH", "legon": "GH",
	"mukono": "UG", "wakiso": "UG", "lira": "UG", "mbale": "UG", "arua": "UG", "fort portal": "UG", "masaka": "UG",
	"soweto": "ZA", "polokwane": "ZA", "rustenburg": "ZA", "nelspruit": "ZA", "mbombela": "ZA", "east london": "ZA",
	"pietermaritzburg": "ZA", "kimberley": "ZA", "free state": "ZA", "north west": "ZA",
	"lilongwe": "MW", "blantyre": "MW", "gaborone": "BW", "windhoek": "NA", "maputo": "MZ", "douala": "CM", "yaoundé": "CM",
	"lagos": "NG", "abuja": "NG", "port harcourt": "NG", "ibadan": "NG", "kano": "NG", "enugu": "NG",
	"ikeja": "NG", "lekki": "NG", "benin city": "NG", "kaduna": "NG", "owerri": "NG", "uyo": "NG",
	"accra": "GH", "kumasi": "GH", "tema": "GH", "takoradi": "GH", "tamale": "GH",
	"kampala": "UG", "entebbe": "UG", "jinja": "UG", "gulu": "UG", "mbarara": "UG",
	"johannesburg": "ZA", "cape town": "ZA", "durban": "ZA", "pretoria": "ZA", "sandton": "ZA",
	"gauteng": "ZA", "kwazulu-natal": "ZA", "kwazulu natal": "ZA", "mpumalanga": "ZA", "western cape": "ZA",
	"eastern cape": "ZA", "limpopo": "ZA", "centurion": "ZA", "midrand": "ZA", "stellenbosch": "ZA",
	"port elizabeth": "ZA", "gqeberha": "ZA", "bloemfontein": "ZA",
	"dar es salaam": "TZ", "arusha": "TZ", "kigali": "RW", "addis ababa": "ET", "lusaka": "ZM", "harare": "ZW",
	"cairo": "EG", "casablanca": "MA", "dakar": "SN", "abidjan": "CI",
	// Europe
	"london": "GB", "manchester": "GB", "birmingham": "GB", "edinburgh": "GB", "glasgow": "GB", "leeds": "GB",
	"bristol": "GB", "cardiff": "GB", "belfast": "GB", "liverpool": "GB", "cambridge": "GB", "oxford": "GB",
	"chatham": "GB", "winnersh": "GB", "leamington spa": "GB", "reading": "GB", "moorgate": "GB",
	"greater london": "GB", "dublin": "IE", "cork": "IE",
	"berlin": "DE", "munich": "DE", "münchen": "DE", "hamburg": "DE", "cologne": "DE", "köln": "DE",
	"frankfurt": "DE", "frankfurt am main": "DE", "düsseldorf": "DE", "dusseldorf": "DE", "stuttgart": "DE",
	"hanover": "DE", "hannover": "DE", "nuremberg": "DE", "nürnberg": "DE", "leipzig": "DE", "dresden": "DE",
	"bonn": "DE", "dortmund": "DE", "essen": "DE", "bremen": "DE", "mannheim": "DE", "karlsruhe": "DE",
	"augsburg": "DE", "würzburg": "DE", "magdeburg": "DE", "bochum": "DE", "aachen": "DE", "duisburg": "DE",
	"rostock": "DE", "heidelberg": "DE", "bielefeld": "DE", "kassel": "DE", "münster": "DE", "regensburg": "DE",
	"osnabrück": "DE", "fürth": "DE", "paderborn": "DE", "darmstadt": "DE", "konstanz": "DE", "ludwigsburg": "DE",
	"leonberg": "DE", "gilching": "DE", "cottbus": "DE", "halle": "DE", "bavaria": "DE", "bayern": "DE",
	"baden-württemberg": "DE", "nordrhein-westfalen": "DE", "north rhine-westphalia": "DE", "hessen": "DE",
	"niedersachsen": "DE", "sachsen": "DE",
	"paris": "FR", "lyon": "FR", "toulouse": "FR", "marseille": "FR", "bordeaux": "FR", "lille": "FR",
	"nantes": "FR", "saint-denis": "FR", "boulogne-billancourt": "FR", "la défense": "FR", "île-de-france": "FR",
	"amsterdam": "NL", "rotterdam": "NL", "utrecht": "NL", "eindhoven": "NL", "the hague": "NL", "den haag": "NL",
	"breda": "NL", "noord-holland": "NL", "zuid-holland": "NL",
	"zurich": "CH", "zürich": "CH", "geneva": "CH", "genève": "CH", "basel": "CH", "bern": "CH", "lausanne": "CH",
	"zug": "CH", "baar": "CH", "opfikon": "CH", "aargau": "CH",
	"vienna": "AT", "wien": "AT", "brussels": "BE", "antwerp": "BE", "madrid": "ES", "barcelona": "ES",
	"valencia": "ES", "lisbon": "PT", "porto": "PT", "milan": "IT", "milano": "IT", "rome": "IT", "roma": "IT",
	"warsaw": "PL", "krakow": "PL", "kraków": "PL", "wroclaw": "PL", "prague": "CZ", "budapest": "HU",
	"bucharest": "RO", "sofia": "BG", "athens": "GR", "stockholm": "SE", "oslo": "NO", "copenhagen": "DK",
	"helsinki": "FI", "tallinn": "EE", "riga": "LV", "vilnius": "LT", "istanbul": "TR",
	"brazzaville": "CG", "kinshasa": "CD",
	// Americas, Asia-Pacific, Middle East
	"new mexico": "US", "new jersey": "US", "new hampshire": "US",
	"new york": "US", "san francisco": "US", "seattle": "US", "austin": "US", "boston": "US", "chicago": "US",
	"los angeles": "US", "denver": "US", "atlanta": "US", "miami": "US", "washington": "US",
	"toronto": "CA", "vancouver": "CA", "montreal": "CA", "ottawa": "CA", "calgary": "CA",
	"mexico city": "MX", "são paulo": "BR", "sao paulo": "BR", "buenos aires": "AR", "bogotá": "CO", "bogota": "CO",
	"sydney": "AU", "melbourne": "AU", "brisbane": "AU", "perth": "AU", "auckland": "NZ",
	"bangalore": "IN", "bengaluru": "IN", "mumbai": "IN", "delhi": "IN", "hyderabad": "IN", "pune": "IN",
	"tokyo": "JP", "manila": "PH", "jakarta": "ID", "kuala lumpur": "MY", "tel aviv": "IL", "dubai": "AE",
	"abu dhabi": "AE", "riyadh": "SA", "doha": "QA",
}

var regionNames = map[string]string{
	"africa": RegionAfrica, "pan-africa": RegionAfrica, "sub-saharan africa": RegionAfrica, "east africa": RegionAfrica,
	"west africa": RegionAfrica, "southern africa": RegionAfrica,
	"europe": RegionEurope, "eu": RegionEurope, "european union": RegionEurope, "eea": RegionEurope,
	"emea": RegionEMEA, "dach": RegionEurope, "nordics": RegionEurope,
	"north america": RegionNorthAmerica, "americas": RegionNorthAmerica,
	"latam": RegionLatAm, "latin america": RegionLatAm, "south america": RegionLatAm,
	"apac": RegionAsiaPacific, "asia": RegionAsiaPacific, "asia pacific": RegionAsiaPacific,
	"middle east": RegionMiddleEast, "mena": RegionMiddleEast,
}

// worldwideWords mark a remote listing open to everyone.
var worldwideWords = []string{"worldwide", "anywhere", "global", "globally", "international", "any location", "all countries", "remote only", "fully remote", "work from anywhere"}

// regionHas reports whether country cc lies in region r.
func regionHas(r, cc string) bool {
	switch region := locale.RegionOf(cc); r {
	case RegionAfrica:
		return africaRegions[region]
	case RegionEurope:
		return inEurope(cc)
	case RegionEMEA:
		return africaRegions[region] || inEurope(cc) || region == locale.RegionMiddleEast
	case RegionMiddleEast:
		return region == locale.RegionMiddleEast || cc == "EG"
	case RegionNorthAmerica:
		return region == locale.RegionNorthAmerica || cc == "MX"
	case RegionLatAm:
		return region == locale.RegionLatinAmerica || cc == "MX"
	case RegionAsiaPacific:
		return asiaPacificRegions[region]
	}
	return false
}

// inEurope reports whether a listing open to "Europe" is open to residents of
// cc. Employers that say so do not hire in Russia or Belarus.
func inEurope(cc string) bool {
	return europeRegions[locale.RegionOf(cc)] && cc != "RU" && cc != "BY"
}

var (
	africaRegions = map[locale.Region]bool{
		locale.RegionEastAfrica: true, locale.RegionWestAfrica: true, locale.RegionSouthernAfrica: true,
		locale.RegionNorthAfrica: true, locale.RegionCentralAfrica: true,
	}
	europeRegions = map[locale.Region]bool{
		locale.RegionWesternEurope: true, locale.RegionNorthernEurope: true,
		locale.RegionSouthernEurope: true, locale.RegionEasternEurope: true,
	}
	asiaPacificRegions = map[locale.Region]bool{
		locale.RegionSouthAsia: true, locale.RegionSoutheastAsia: true,
		locale.RegionEastAsia: true, locale.RegionOceania: true,
	}
)

// Place is what a free-text location says about where someone may work.
type Place struct {
	Countries []string // ISO-2, de-duplicated, in order of appearance
	Regions   []string
	Worldwide bool
	// RemoteWord is true when the text itself says remote / home office.
	RemoteWord bool
}

var (
	reLocSplit  = regexp.MustCompile(`[,;/|()\[\]\-–—·]+|\s+-\s+`)
	reRemoteCue = regexp.MustCompile(`(?i)\b(remote|home\s?office|homeoffice|work from home|wfh|télétravail|à distance|telearbeit|mobiles arbeiten)\b`)
	reISOPair   = regexp.MustCompile(`\b([A-Z]{2})\b`)
	reWord      = regexp.MustCompile(`[\pL.]+`)
)

// ParsePlace resolves a free-text location ("Nairobi, Kenya", "Remote (UK)",
// "Berlin, Berlin, Deutschland", "Nigeria, NG") into countries and regions.
// Countries are ordered by where they first appear in the text.
func ParsePlace(text string) Place { return parsePlace(text, true) }

// parsePlaceInTitle reads places out of a listing title: like ParsePlace but
// without bare two-letter codes, which in titles are usually departments
// ("Officer (HR)", "Support (IT)").
func parsePlaceInTitle(text string) Place { return parsePlace(text, false) }

func parsePlace(text string, isoSegments bool) (p Place) {
	text = strings.TrimSpace(text)
	if text == "" {
		return p
	}
	if reRemoteCue.MatchString(text) {
		p.RemoteWord = true
	}
	if isoSegments {
		text = withoutTownNames(text)
	}
	lower := strings.ToLower(text)
	worldwide := false
	for _, w := range worldwideWords {
		if containsPhrase(lower, w) {
			worldwide = true
		}
	}
	at := map[string]int{} // country -> first position in the text
	add := func(cc string, pos int) {
		if cc == "" {
			return
		}
		if old, ok := at[cc]; !ok || pos < old {
			at[cc] = pos
		}
	}
	seenRegion := map[string]bool{}
	addRegion := func(r string) {
		if !seenRegion[r] {
			seenRegion[r] = true
			p.Regions = append(p.Regions, r)
		}
	}
	// A name inside a longer one is not the place ("Guinea" in "Papua New
	// Guinea", "Mexico" in "New Mexico").
	var named []namedPlace
	for name, cc := range countryNames {
		if len(name) > 3 || name == "uae" {
			if i := phraseIndex(lower, name); i >= 0 && !reStreet.MatchString(lower[i+len(name):]) {
				named = append(named, namedPlace{i, i + len(name), cc})
			}
		}
	}
	for name, cc := range cityCountries {
		if i := phraseIndex(lower, name); i >= 0 {
			named = append(named, namedPlace{i, i + len(name), cc})
		}
	}
	for _, n := range named {
		if !slices.ContainsFunc(named, n.within) {
			add(n.cc, n.start)
		}
	}
	for name, r := range regionNames {
		if containsPhrase(lower, name) {
			addRegion(r)
		}
	}
	for _, loc := range reWord.FindAllStringIndex(text, -1) {
		switch text[loc[0]:loc[1]] {
		case "US", "USA", "U.S.":
			add("US", loc[0])
		case "UK":
			add("GB", loc[0])
		case "EU", "EEA", "DACH":
			addRegion(RegionEurope)
		case "EMEA":
			addRegion(RegionEMEA)
		}
	}
	if isoSegments {
		pos := 0
		for _, seg := range reLocSplit.Split(text, -1) {
			i := strings.Index(text[pos:], seg)
			if i >= 0 {
				pos += i
			}
			seg = strings.TrimSpace(seg)
			if seg == "" {
				continue
			}
			if cc, ok := countryNames[strings.ToLower(seg)]; ok {
				add(cc, pos)
				continue
			}
			// A bare upper-case ISO code segment ("Nigeria, NG", "Darmstadt, DE").
			if m := reISOPair.FindStringSubmatch(seg); m != nil && len(seg) == 2 {
				add(segmentCode(text, m[1]), pos)
			}
		}
	}
	for cc := range at {
		p.Countries = append(p.Countries, cc)
	}
	sort.Slice(p.Countries, func(a, b int) bool {
		if at[p.Countries[a]] != at[p.Countries[b]] {
			return at[p.Countries[a]] < at[p.Countries[b]]
		}
		return p.Countries[a] < p.Countries[b]
	})
	sort.Strings(p.Regions)
	// "Anywhere in the Netherlands" names a place: worldwide only when no
	// place is named.
	p.Worldwide = worldwide && len(p.Countries) == 0 && len(p.Regions) == 0
	return p
}

// usTownNames are towns of the United States that carry the name of a country
// or of a city abroad.
var usTownNames = map[string]bool{
	"angola": true, "brazil": true, "china": true, "cuba": true, "denmark": true, "dublin": true, "egypt": true,
	"finland": true, "greece": true, "holland": true, "italy": true, "jamaica": true, "lebanon": true, "malta": true,
	"mexico": true, "monaco": true, "monrovia": true, "morocco": true, "norway": true, "palestine": true,
	"panama": true, "panama city": true, "peru": true, "poland": true, "san marino": true, "sudan": true,
	"sweden": true, "turkey": true,
}

// reTownState is a town and what follows its comma ("Remote - Lebanon, TN
// 37087, USA") in one of the places reEachPlace finds.
var (
	reEachPlace = regexp.MustCompile(`[^;/|]+`)
	reTownState = regexp.MustCompile(`^([^,]*[(:\-–—]\s*)?([\pL ]+),([\pL\d .]+)(.*)$`)
)

// withoutTownNames replaces a place's name that the state after it shows to
// be a town's: "Lebanon, PA" and "Cuba, Missouri" are in the United States.
// "Israel, IL" is not: the code is the country's own; nor is "Monrovia, MO,
// Liberia", which goes on to name the country.
func withoutTownNames(text string) string {
	if !strings.Contains(text, ",") {
		return text
	}
	return reEachPlace.ReplaceAllStringFunc(text, func(place string) string {
		m := reTownState.FindStringSubmatch(place)
		if m == nil {
			return place
		}
		before, name, state, rest := m[1], strings.ToLower(strings.TrimSpace(m[2])), strings.TrimSpace(m[3]), m[4]
		if !usTownNames[name] || !locale.IsUSState(state) ||
			strings.EqualFold(state, countryNames[strings.TrimSuffix(name, " city")]) {
			return place
		}
		if next, found := strings.CutPrefix(rest, ","); found {
			next, _, _ = strings.Cut(next, ",")
			if cc := countryNames[strings.ToLower(strings.TrimSpace(next))]; cc != "" && cc != "US" {
				return place
			}
		}
		return before + "US" + rest
	})
}

// reStreet is what follows a place's name in a street's or a district's:
// "Guinea Street, Leeds", "Jamaica Plain, MA".
var reStreet = regexp.MustCompile(`^\s+(?:street|st|road|rd|avenue|ave|lane|drive|close|crescent|terrace|wharf|plain)\b`)

// namedPlace is one place name found in a text.
type namedPlace struct {
	start, end int
	cc         string
}

// within reports whether n lies inside the longer name o.
func (n namedPlace) within(o namedPlace) bool {
	return o.start <= n.start && n.end <= o.end && o.end-o.start > n.end-n.start
}

// postalCountries are ISO codes that are also a US state's or a Canadian
// province's, and that boards write after a town of that country they do not
// name otherwise ("Leonberg, DE", "Pune, IN").
var postalCountries = map[string]bool{"DE": true, "IN": true, "CO": true, "MA": true, "AR": true, "IL": true, "ID": true, "TN": true}

// segmentCode is the country of a two-letter part of a location ("Nigeria,
// NG"): "" when it is not one. One that is also a state or province is read
// with the town beside it ("San Diego, CA" is the United States); alone, or
// with a town nobody knows, only postalCountries count.
func segmentCode(text, code string) string {
	if code == "UK" {
		return "GB"
	}
	if !locale.IsSubdivisionCode(code) || len(strings.TrimSpace(text)) == 2 {
		if locale.IsCountry(code) {
			return code
		}
		return ""
	}
	if cc := locale.LocationCountry(text); cc != "" {
		return cc
	}
	if postalCountries[code] {
		return code
	}
	return ""
}

// containsPhrase reports whether phrase occurs in s on word boundaries.
func containsPhrase(s, phrase string) bool { return phraseIndex(s, phrase) >= 0 }

// phraseIndex is the byte offset of phrase in s on word boundaries (-1 if absent).
func phraseIndex(s, phrase string) int {
	for i := 0; i < len(s); {
		j := strings.Index(s[i:], phrase)
		if j < 0 {
			return -1
		}
		start := i + j
		if boundaryBefore(s, start) && boundaryAfter(s, start+len(phrase)) {
			return start
		}
		i = start + 1
	}
	return -1
}

func boundaryBefore(s string, i int) bool {
	if i == 0 {
		return true
	}
	r := lastRune(s[:i])
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

func boundaryAfter(s string, i int) bool {
	if i >= len(s) {
		return true
	}
	r := []rune(s[i:])[0]
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

func lastRune(s string) rune {
	r := []rune(s)
	return r[len(r)-1]
}

// CountryCode normalises a stored country value ("KE", "Kenya", "SOUTH
// AFRICA") to ISO-2; "" when unknown.
func CountryCode(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if len(s) == 2 {
		up := strings.ToUpper(s)
		if up == "UK" {
			return "GB"
		}
		return up
	}
	if cc, ok := countryNames[strings.ToLower(s)]; ok {
		return cc
	}
	return locale.CountryCode(s)
}

// CountryName is the display name of an ISO-2 code ("" when unknown).
func CountryName(cc string) string { return locale.CountryName(cc) }
