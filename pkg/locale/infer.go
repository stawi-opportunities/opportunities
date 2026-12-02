package locale

import (
	"regexp"
	"strings"
)

// InferCountry maps a free-form location string ("San Francisco, CA",
// "Frankfurt am Main", "Remote — UK") onto an ISO-3166 alpha-2 code.
// Empty return means "couldn't tell" — never guess wrong over guess
// nothing, because the tiered feed uses country as a hard filter for
// local/regional sections.
//
// A segment naming a country ("Paris, France", "UK Only") wins; a text
// naming several ("Portugal, Spain") is multi-country and gets none. Then the
// hand-curated city and region rules below. Add entries there when a new
// market shows up in the crawler output; normalization calls this whenever
// the extractor leaves country empty.
func InferCountry(locationText string) string {
	s := canonicalCountryForms(strings.ToLower(strings.TrimSpace(locationText)))
	if s == "" {
		return ""
	}
	if code, named := explicitCountry(s); named {
		return code
	}
	city := cityCountry(s)
	if sub, code := subdivisionCountry(foldSegments(s)); sub != "" {
		// "Paris, TX" is Texas, not France. A two-letter code that is also
		// a country ("Berlin, DE", "Pune, IN", "Cambridge, MA") is trusted
		// only when the city agrees with it; otherwise nothing is guessed.
		switch {
		case city == sub:
			return sub
		case code != "" && city == strings.ToUpper(code):
			return city
		case code == "" || CountryCode(code) == "":
			return sub
		}
		return ""
	}
	return city
}

// invertedDRC is the ISO 3166 list form of DR Congo's name, "Congo, The
// Democratic Republic of the" (and "Congo (the Democratic Republic of the)").
// Split on its comma it would read as the Republic of the Congo.
var invertedDRC = regexp.MustCompile(`(?i)\bcongo\s*[,(]\s*(?:the\s+)?democratic\s+republic\s+of(?:\s+the)?\s*\)?`)

// canonicalCountryForms rewrites inverted country names into the plain form
// before the text is split into segments.
func canonicalCountryForms(s string) string {
	return invertedDRC.ReplaceAllString(s, "democratic republic of the congo")
}

// foldSegments splits a location text into folded segments.
func foldSegments(s string) []string {
	var out []string
	for _, p := range strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case ',', ';', '/', '|', '(', ')', '[', ']', '–', '—', '·', '•':
			return true
		}
		return false
	}) {
		out = append(out, foldCountry(p))
	}
	return out
}

// cityCountry is the single country the hand-curated city and region rules
// agree on; empty for none or a conflict ("New York City or London").
func cityCountry(s string) string {
	found := ""
	for _, rule := range inferRules {
		if rule.pattern.MatchString(s) {
			if found != "" && found != rule.code {
				return ""
			}
			found = rule.code
		}
	}
	return found
}

type inferRule struct {
	code    string
	pattern *regexp.Regexp
	// alts are the rule's alternatives as written (regex syntax).
	alts []string
}

// mustRule compiles a case-insensitive word-boundary regex from a list
// of alternatives. Panics at init on bad patterns — acceptable because
// the list is a constant.
func mustRule(code string, alts ...string) inferRule {
	// Word-boundary on both sides so "india" doesn't match "indiana"
	// and "rabat" doesn't match a street name "rabat road" unless it's
	// its own token. Accented characters are escaped literally —
	// Postgres-style \m / \M don't exist in Go regexp, so we use
	// \b which handles ASCII word boundaries (good enough for
	// city/country names that don't start with accents).
	pat := `\b(?:` + strings.Join(alts, "|") + `)\b`
	return inferRule{code: code, pattern: regexp.MustCompile(`(?i)` + pat), alts: alts}
}

// inferRules — order matters: more-specific patterns first. Two
// entries referencing the same token (e.g. "dublin" for Ireland vs.
// "dublin, ohio" for US) would need a context-sensitive rule; the
// current set avoids that by using full city names or ISO country
// names only.
var inferRules = []inferRule{
	// North America
	mustRule("US",
		`united states`, `u\.s\.a?\.?`, `usa`,
		`new york`, `nyc`, `san francisco`, `los angeles`, `seattle`, `austin`,
		`boston`, `chicago`, `denver`, `atlanta`, `miami`, `washington`, `dallas`,
		`houston`, `philadelphia`, `san diego`, `portland`, `minneapolis`,
		`nashville`, `raleigh`, `charlotte`, `phoenix`, `detroit`, `columbus`,
		`california`, `texas`, `florida`, `virginia`, `massachusetts`,
		`illinois`, `washington state`, `oregon`, `colorado`, `ohio`,
	),
	mustRule("CA",
		`canada`, `toronto`, `vancouver`, `montreal`, `montréal`,
		`calgary`, `ottawa`, `edmonton`, `quebec`, `québec`, `ontario`,
	),
	mustRule("MX", `mexico`, `méxico`, `mexico city`, `ciudad de méxico`, `guadalajara`, `monterrey`),

	// Europe
	mustRule("GB",
		`united kingdom`, `u\.k\.?`, `england`, `scotland`, `wales`,
		`london`, `manchester`, `edinburgh`, `glasgow`, `bristol`, `leeds`,
		`birmingham`, `oxford`, `cardiff`, `belfast`, `liverpool`, `sheffield`,
		`nottingham`, `southampton`, `leicester`, `coventry`, `brighton`, `milton keynes`,
		`winnersh`, `newcastle upon tyne`,
	),
	mustRule("IE", `ireland`, `dublin`, `cork`, `galway`, `limerick`),
	mustRule("DE",
		`germany`, `deutschland`,
		`berlin`, `munich`, `münchen`, `muenchen`, `hamburg`, `frankfurt`,
		`leipzig`, `bocholt`, `cologne`, `köln`, `koeln`, `düsseldorf`, `duesseldorf`,
		`stuttgart`, `bremen`, `dresden`, `nuremberg`, `nürnberg`, `hannover`, `hanover`,
		`mannheim`, `dortmund`, `bonn`, `karlsruhe`, `magdeburg`, `würzburg`, `wuerzburg`,
		`augsburg`, `bochum`, `aachen`, `kassel`, `bielefeld`, `duisburg`, `rostock`, `cottbus`,
		`essen`, `münster`, `osnabrück`, `fürth`, `regensburg`, `paderborn`, `saarbrücken`,
		`heidelberg`, `wuppertal`, `ulm`, `darmstadt`, `offenbach`, `mainz`, `konstanz`,
		`ludwigsburg`, `wiesbaden`, `freiburg`, `kiel`, `lübeck`, `braunschweig`, `erlangen`,
		`ingolstadt`, `potsdam`, `chemnitz`, `gelsenkirchen`, `krefeld`, `oldenburg`,
		`göttingen`, `heilbronn`, `jena`, `erfurt`, `halle \(saale\)`, `gilching`,
		`bavaria`, `bayern`, `baden-württemberg`, `hesse`, `hessen`, `lower saxony`,
		`niedersachsen`, `saxony`, `sachsen`, `north rhine-westphalia`, `nordrhein-westfalen`,
		`nrw`, `thuringia`, `thüringen`, `schleswig-holstein`, `rhineland-palatinate`,
		`rheinland-pfalz`,
	),
	mustRule("FR", `france`, `paris`, `lyon`, `marseille`, `toulouse`, `bordeaux`, `nantes`, `nice`),
	mustRule("ES", `spain`, `españa`, `espana`, `madrid`, `barcelona`, `valencia`, `sevilla`, `seville`),
	mustRule("IT", `italy`, `italia`, `rome`, `roma`, `milan`, `milano`, `turin`, `torino`, `naples`, `napoli`),
	mustRule("NL", `netherlands`, `nederland`, `holland`, `amsterdam`, `rotterdam`, `utrecht`, `the hague`, `den haag`, `eindhoven`,
		`delft`, `groningen`, `leiden`, `haarlem`, `noord-holland`, `zuid-holland`),
	mustRule("BE", `belgium`, `belgique`, `brussels`, `bruxelles`, `antwerp`, `antwerpen`, `ghent`),
	mustRule("PT", `portugal`, `lisbon`, `lisboa`, `porto`),
	mustRule("CH", `switzerland`, `zurich`, `zürich`, `geneva`, `genève`, `basel`, `lausanne`, `bern`,
		`opfikon`, `zug`, `baar`, `lucerne`, `luzern`, `aarau`, `winterthur`, `st\. gallen`, `lugano`),
	mustRule("AT", `austria`, `vienna`, `wien`, `salzburg`, `graz`),
	mustRule("SE", `sweden`, `stockholm`, `gothenburg`, `malmö`, `malmo`),
	mustRule("NO", `norway`, `oslo`, `bergen`, `trondheim`),
	mustRule("DK", `denmark`, `copenhagen`, `københavn`, `kobenhavn`, `aarhus`),
	mustRule("FI", `finland`, `helsinki`, `espoo`, `tampere`),
	mustRule("PL", `poland`, `warsaw`, `warszawa`, `kraków`, `krakow`, `wroclaw`, `wrocław`, `gdansk`, `gdańsk`),
	mustRule("CZ", `czech republic`, `czechia`, `prague`, `praha`, `brno`),
	mustRule("RO", `romania`, `bucharest`, `bucurești`, `cluj`),
	mustRule("GR", `greece`, `athens`, `athína`, `thessaloniki`),

	// Africa
	mustRule("KE", `kenya`, `nairobi`, `mombasa`, `kisumu`, `nakuru`, `eldoret`,
		`kakuma`, `dadaab`, `lodwar`, `kakamega`, `bungoma`, `busia`, `thika`, `machakos`, `garissa`),
	mustRule("UG", `uganda`, `kampala`, `entebbe`, `jinja`, `arua`, `gulu`, `lira`, `mbale`, `masaka`),
	mustRule("TZ", `tanzania`, `dar es salaam`, `dodoma`, `arusha`, `mwanza`,
		`kasulu`, `kibondo`, `zanzibar`, `mbeya`, `iringa`, `morogoro`, `mtwara`, `moshi`),
	mustRule("RW", `rwanda`, `kigali`, `huye`, `rubavu`, `musanze`),
	mustRule("ET", `ethiopia`, `addis ababa`, `jigjiga`, `jijiga`, `gambella`, `gambela`,
		`bahir dar`, `mekelle`, `hawassa`, `dire dawa`),
	mustRule("NG", `nigeria`, `lagos`, `abuja`, `port harcourt`, `kano`, `ibadan`),
	mustRule("GH", `ghana`, `accra`, `kumasi`, `takoradi`),
	mustRule("ZA", `south africa`, `johannesburg`, `joburg`, `cape town`, `pretoria`, `durban`, `sandton`,
		`gauteng`, `midrand`, `centurion`, `gqeberha`, `port elizabeth`, `bloemfontein`,
		`secunda`, `sasolburg`),
	mustRule("SS", `south sudan`, `juba`, `malakal`, `wau`, `bor`),
	mustRule("SD", `khartoum`, `port sudan`),
	mustRule("SO", `somalia`, `mogadishu`, `hargeisa`, `kismayo`, `baidoa`, `garowe`),
	mustRule("BW", `botswana`, `gaborone`, `francistown`),
	mustRule("ZM", `zambia`, `lusaka`, `ndola`, `kitwe`),
	mustRule("ZW", `zimbabwe`, `harare`, `bulawayo`),
	mustRule("MZ", `mozambique`, `moçambique`, `maputo`, `inhambane`),
	mustRule("MW", `malawi`, `lilongwe`, `blantyre`),
	mustRule("NA", `namibia`, `windhoek`),
	mustRule("MU", `mauritius`, `port louis`, `ebene`),
	mustRule("SC", `seychelles`),
	mustRule("LS", `lesotho`, `maseru`),
	mustRule("SZ", `eswatini`, `swaziland`, `mbabane`),
	mustRule("BI", `burundi`, `bujumbura`, `gitega`, `ngozi`),
	mustRule("CD", `democratic republic of the congo`, `congo, democratic republic of the`, `dr congo`, `drc`,
		`kinshasa`, `lubumbashi`, `goma`, `bukavu`, `bunia`, `kongo central`),
	mustRule("EG", `egypt`, `cairo`, `giza`, `sharm el sheikh`, `sharm el-sheikh`, `hurghada`, `soma bay`,
		`luxor`, `aswan`, `el gouna`, `marsa alam`, `ras el hekma`, `sahl hasheesh`),
	mustRule("MA", `morocco`, `casablanca`, `rabat`, `marrakech`, `marrakesh`, `tangier`),
	mustRule("TN", `tunisia`, `tunis`, `sousse`),
	mustRule("DZ", `algeria`, `algiers`),
	mustRule("SN", `senegal`, `dakar`),
	mustRule("CI", `côte d'ivoire`, `cote d'ivoire`, `ivory coast`, `abidjan`),
	mustRule("CM", `cameroon`, `douala`, `yaoundé`, `yaounde`),
	mustRule("MG", `madagascar`, `antananarivo`),
	mustRule("ML", `bamako`),
	mustRule("NE", `niamey`),
	mustRule("BF", `burkina faso`, `ouagadougou`),
	mustRule("GN", `conakry`),
	mustRule("SL", `sierra leone`, `freetown`),
	mustRule("LR", `liberia`),
	mustRule("TG", `lomé`, `lome`),
	mustRule("BJ", `cotonou`),
	mustRule("GA", `gabon`, `libreville`),
	mustRule("AO", `angola`, `luanda`),
	mustRule("LY", `libya`, `benghazi`),
	mustRule("ER", `eritrea`, `asmara`),

	// Middle East
	mustRule("AE", `united arab emirates`, `u\.a\.e\.?`, `uae`, `dubai`, `abu dhabi`, `sharjah`),
	mustRule("SA", `saudi arabia`, `riyadh`, `jeddah`, `dammam`, `mecca`, `makkah`),
	mustRule("QA", `qatar`, `doha`),
	mustRule("IL", `israel`, `tel aviv`, `tel-aviv`, `jerusalem`, `haifa`),
	mustRule("TR", `turkey`, `türkiye`, `istanbul`, `ankara`, `izmir`),

	// Asia
	mustRule("IN",
		`india`,
		`bengaluru`, `bangalore`, `mumbai`, `delhi`, `new delhi`,
		`hyderabad`, `chennai`, `pune`, `kolkata`, `ahmedabad`, `gurugram`, `gurgaon`, `noida`,
	),
	mustRule("PK", `pakistan`, `karachi`, `lahore`, `islamabad`, `rawalpindi`),
	mustRule("BD", `bangladesh`, `dhaka`, `chittagong`),
	mustRule("LK", `sri lanka`, `colombo`),
	mustRule("PH", `philippines`, `manila`, `cebu`, `davao`, `clark`, `pampanga`, `makati`, `taguig`),
	mustRule("ID", `indonesia`, `jakarta`, `surabaya`, `bandung`, `bali`),
	mustRule("SG", `singapore`),
	mustRule("MY", `malaysia`, `kuala lumpur`, `penang`, `johor`),
	mustRule("TH", `thailand`, `bangkok`, `chiang mai`),
	mustRule("VN", `vietnam`, `ho chi minh`, `hanoi`, `da nang`),
	mustRule("JP", `japan`, `tokyo`, `osaka`, `kyoto`, `yokohama`),
	mustRule("KR", `south korea`, `seoul`, `busan`, `incheon`),
	mustRule("CN", `china`, `beijing`, `shanghai`, `shenzhen`, `guangzhou`, `hangzhou`),
	mustRule("HK", `hong kong`),
	mustRule("TW", `taiwan`, `taipei`, `kaohsiung`),

	// Latin America
	mustRule("BR", `brazil`, `brasil`, `são paulo`, `sao paulo`, `rio de janeiro`, `brasília`, `brasilia`, `belo horizonte`),
	mustRule("AR", `argentina`, `buenos aires`, `córdoba`, `cordoba`, `rosario`),
	mustRule("CL", `chile`, `santiago`, `valparaíso`, `valparaiso`),
	mustRule("CO", `colombia`, `bogotá`, `bogota`, `medellín`, `medellin`, `cali`),
	mustRule("PE", `peru`, `lima`, `cusco`, `cuzco`, `arequipa`),
	mustRule("UY", `uruguay`, `montevideo`),

	// Oceania
	mustRule("AU", `australia`, `sydney`, `melbourne`, `brisbane`, `perth`, `adelaide`, `canberra`),
	mustRule("NZ", `new zealand`, `auckland`, `wellington`, `christchurch`),
}
