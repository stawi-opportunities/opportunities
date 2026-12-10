package jobqueue

import "testing"

// Payloads queued by older crawlers carry a bucket or a code as the
// region; the catalog stores what may be shown.
func TestNormalizeRegion(t *testing.T) {
	cases := []struct {
		name              string
		country, city, in string
		attr              any
		wantRegion        string
		wantAttr          any
		wantAttrPresent   bool
	}{
		{"bucket dropped", "MW", "", "southern_africa", "southern_africa", "", nil, false},
		{"city code named", "MW", "Lilongwe", "09", "09", "Central Region", "Central Region", true},
		{"name kept", "KE", "Thika", "Kiambu", "Kiambu", "Kiambu", "Kiambu", true},
		{"no attribute stays absent", "ZA", "Johannesburg", "GP", nil, "Gauteng", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			can := Canonical{Country: c.country, City: c.city, Region: c.in, Attributes: map[string]any{}}
			if c.attr != nil {
				can.Attributes["region"] = c.attr
			}
			normalizeRegion(&can)
			if can.Region != c.wantRegion {
				t.Errorf("region = %q, want %q", can.Region, c.wantRegion)
			}
			got, ok := can.Attributes["region"]
			if ok != c.wantAttrPresent || (ok && got != c.wantAttr) {
				t.Errorf("attributes.region = %v (present %v), want %v (present %v)", got, ok, c.wantAttr, c.wantAttrPresent)
			}
		})
	}
}
