// Package geocode provides a tiny offline gazetteer that resolves a
// (city, country) pair into Lat/Lon. The dataset is a hand-curated
// trim of GeoNames cities5000 (CC BY 4.0), bundled via go:embed and
// parsed once at construction.
//
// Misses leave coordinates zero — callers that consume Lat/Lon (e.g.
// radius search) treat zero as "no anchor" and skip
// the record from radius queries. That's the correct behaviour: a
// rural village we can't resolve simply doesn't show up in
// "opportunities near me", but is still searchable by every other
// facet.
package geocode

import (
	"bufio"
	_ "embed"
	"strconv"
	"strings"
	"sync"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

//go:embed cities.tsv
var citiesTSV string

// Geocoder resolves city names to coordinates using a bundled
// gazetteer. Constructed once at boot; safe for concurrent reads
// after construction (maps are read-only).
type Geocoder struct {
	// byKey is the primary lookup: lower(name) + "|" + upper(country).
	// A (Nairobi, KE) hit lands here.
	byKey map[string]domain.Location

	// byCity is the country-less fallback: lower(name) → first-seen
	// (highest-population) Location with that name. Used when the
	// extractor produced a city but no country.
	byCity map[string]domain.Location

	// countriesOf counts the distinct countries holding a city of each
	// lower-cased name, so a lookup can tell a unique name from a shared one.
	countriesOf map[string]map[string]struct{}

	// regionNames holds each city's admin-1 region name (the TSV's
	// seventh column) under the byKey key, with the region code that
	// row stores: a stored code is shown by name only when it is the
	// code of the listing's own city.
	regionNames map[string]regionName

	// codeNames maps upper(country) + "|" + upper(code) to the region
	// name when every gazetteer city with that code shares one name (and
	// that name is not just the city's own), for a stored code whose city
	// the gazetteer does not know.
	codeNames map[string]string
}

type regionName struct{ code, name string }

// New parses the embedded cities.tsv at construction. Cheap (~300
// rows in v1, designed to scale to ~10k without measurable cost).
// The TSV format is:
//
//	name\tcountry\tregion\tlat\tlon\tpopulation\tregion_name
//
// region is the code the gazetteer has always stored (a mix of GeoNames
// and ISO 3166-2 codes); region_name is the subdivision's English name,
// blank for a city-state.
//
// Rows missing required columns are skipped silently; a malformed
// row should not poison the whole gazetteer.
func New() *Geocoder {
	g := &Geocoder{
		byKey:  map[string]domain.Location{},
		byCity: map[string]domain.Location{},

		countriesOf: map[string]map[string]struct{}{},
		regionNames: map[string]regionName{},
		codeNames:   map[string]string{},
	}
	codeConflict := map[string]bool{}
	scanner := bufio.NewScanner(strings.NewReader(citiesTSV))
	scanner.Buffer(make([]byte, 1024*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 5 {
			continue
		}
		name := strings.TrimSpace(parts[0])
		country := strings.ToUpper(strings.TrimSpace(parts[1]))
		region := strings.TrimSpace(parts[2])
		lat, err := strconv.ParseFloat(strings.TrimSpace(parts[3]), 64)
		if err != nil {
			continue
		}
		lon, err := strconv.ParseFloat(strings.TrimSpace(parts[4]), 64)
		if err != nil {
			continue
		}
		if name == "" {
			continue
		}
		loc := domain.Location{
			Country: country,
			Region:  region,
			City:    name,
			Lat:     lat,
			Lon:     lon,
		}
		// Country-qualified key always wins on insertion order, but
		// since the source TSV is sorted by population descending the
		// first row for a given (name|country) is the most populous.
		key := strings.ToLower(name) + "|" + country
		if _, exists := g.byKey[key]; !exists {
			g.byKey[key] = loc
			rn := ""
			if len(parts) > 6 {
				rn = strings.TrimSpace(parts[6])
			}
			g.regionNames[key] = regionName{code: region, name: rn}
			// A city-province row's name is the city's own ("Kinshasa",
			// "Doha"); its code column is not always that province's
			// (Kinshasa carries BC, Kongo Central), so only rows naming a
			// wider region vouch for what a code alone means.
			if region != "" && rn != "" && !strings.EqualFold(rn, name) {
				ck := country + "|" + strings.ToUpper(region)
				if prev, seen := g.codeNames[ck]; seen && prev != rn {
					codeConflict[ck] = true
				}
				g.codeNames[ck] = rn
			}
		}
		// First-seen wins on the country-less map, which because of
		// the population sort gives us the largest city of that name
		// globally — typically what someone means by "Paris" with no
		// country qualifier.
		nameKey := strings.ToLower(name)
		if g.countriesOf[nameKey] == nil {
			g.countriesOf[nameKey] = map[string]struct{}{}
		}
		g.countriesOf[nameKey][country] = struct{}{}
		if _, exists := g.byCity[nameKey]; !exists {
			g.byCity[nameKey] = loc
		}
	}
	for ck := range codeConflict {
		delete(g.codeNames, ck)
	}
	return g
}

// Lookup returns a Location for the given city + country. country
// is optional; if blank, we return the highest-population
// (first-seen) city with that name globally. Returns ok=false if
// the city is unknown or empty.
func (g *Geocoder) Lookup(city, country string) (domain.Location, bool) {
	city = strings.TrimSpace(city)
	if city == "" {
		return domain.Location{}, false
	}
	if country != "" {
		loc, ok := g.byKey[strings.ToLower(city)+"|"+strings.ToUpper(strings.TrimSpace(country))]
		return loc, ok
	}
	loc, ok := g.byCity[strings.ToLower(city)]
	return loc, ok
}

// LookupUnique is Lookup with no country, but only for a city name held by
// exactly one country in the gazetteer: "Nairobi" resolves, "Paris" (also a
// city in the US) does not.
func (g *Geocoder) LookupUnique(city string) (domain.Location, bool) {
	key := strings.ToLower(strings.TrimSpace(city))
	if len(g.countriesOf[key]) != 1 {
		return domain.Location{}, false
	}
	loc, ok := g.byCity[key]
	return loc, ok
}

// Enrich populates AnchorLocation.Lat/Lon (and Region if missing)
// on opp when the gazetteer has a hit. No-op when extraction
// already supplied coords or when the city/country combination is
// unknown. Safe to call when AnchorLocation is nil — it short-
// circuits.
func (g *Geocoder) Enrich(opp *domain.ExternalOpportunity) {
	if opp == nil || opp.AnchorLocation == nil {
		return
	}
	if opp.AnchorLocation.City == "" {
		return
	}
	if opp.AnchorLocation.HasCoords() {
		return
	}
	loc, ok := g.Lookup(opp.AnchorLocation.City, opp.AnchorLocation.Country)
	if !ok {
		return
	}
	opp.AnchorLocation.Lat = loc.Lat
	opp.AnchorLocation.Lon = loc.Lon
	if opp.AnchorLocation.Region == "" {
		opp.AnchorLocation.Region = loc.Region
	}
}

// defaultGazetteer is the embedded gazetteer, parsed on first use.
var defaultGazetteer = sync.OnceValue(New)

// RegionName is the region of a stored listing as it may be shown: a
// subdivision name, or "" when the stored value is no place to show.
//
//   - A labour-market bucket ("southern_africa") is not a place: "".
//   - The gazetteer code of the listing's city ("09" for Lilongwe, MW) is
//     its name ("Central Region"); a city-state has none.
//   - A code the country's gazetteer cities share one name for ("GP" in
//     ZA) is that name.
//   - Any other code-like value ("13", "PL", "ESYE23": upper-case or
//     digits) is "": a code means nothing to a reader, and guessing its
//     name could be wrong. A mixed-case short value ("Oyo") is a name.
//   - Anything else is a name as stored, and is kept.
func RegionName(country, city, region string) string {
	return defaultGazetteer().RegionName(country, city, region)
}

// RegionName is the package RegionName over g.
func (g *Geocoder) RegionName(country, city, region string) string {
	r := strings.TrimSpace(region)
	if r == "" || locale.IsGeoBucket(r) {
		return ""
	}
	country = strings.ToUpper(strings.TrimSpace(country))
	if c := strings.ToLower(strings.TrimSpace(city)); c != "" {
		if rn, ok := g.regionNames[c+"|"+country]; ok &&
			(strings.EqualFold(r, rn.code) || (rn.name != "" && strings.EqualFold(r, rn.name))) {
			return rn.name
		}
	}
	if name, ok := g.codeNames[country+"|"+strings.ToUpper(r)]; ok {
		return name
	}
	if codeLike(r) {
		return ""
	}
	return r
}

// codeLike reports whether a stored region is a subdivision code rather
// than a name: one to three upper-case letters or digits ("C", "GP",
// "LA", "09"), or a short upper-case token with a digit ("ESYE21",
// "5000"). Codes are stored upper-case; a mixed-case value is a name,
// however short ("Oyo", "Edo", "Imo").
func codeLike(s string) bool {
	if len(s) > 8 {
		return false
	}
	digit := false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			digit = true
		case r >= 'A' && r <= 'Z':
		default:
			return false
		}
	}
	return len(s) <= 3 || digit
}
