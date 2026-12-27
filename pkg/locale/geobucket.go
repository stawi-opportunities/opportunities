package locale

import "strings"

// geoBuckets are the labour-market bucket ids the catalog has stored in a
// listing's region when it knew only the country: this package's Region
// values and the coarser ids of the old ingest region map ("europe",
// "americas", "asia"). They group countries; they are not a place.
var geoBuckets = func() map[string]bool {
	m := map[string]bool{"europe": true, "americas": true, "asia": true, "africa": true}
	for _, r := range []Region{
		RegionEastAfrica, RegionWestAfrica, RegionSouthernAfrica, RegionNorthAfrica, RegionCentralAfrica,
		RegionNorthAmerica, RegionLatinAmerica, RegionWesternEurope, RegionNorthernEurope, RegionSouthernEurope,
		RegionEasternEurope, RegionMiddleEast, RegionSouthAsia, RegionSoutheastAsia, RegionEastAsia,
		RegionCentralAsia, RegionOceania, RegionUnknown,
	} {
		m[string(r)] = true
	}
	return m
}()

// IsGeoBucket reports whether s is a stored bucket id ("southern_africa",
// or its hyphenated form "southern-africa"; "europe") rather than a place
// name. Only the lower-case ids match: a board's own "Southern Africa" or
// "Europe" is its text, not our bucket. The UI's isGeoBucket matches the
// same set.
func IsGeoBucket(s string) bool {
	return geoBuckets[strings.ReplaceAll(strings.TrimSpace(s), "-", "_")]
}
