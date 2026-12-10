package locale

import "testing"

func TestIsGeoBucket(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"southern_africa", true},
		{"west_africa", true},
		{" east_africa ", true},
		{"east-africa", true},
		{"north_africa", true},
		{"central_africa", true},
		{"middle_east", true},
		{"europe", true},
		{"americas", true},
		{"asia", true},
		{"oceania", true},
		{"unknown", true},
		// Real places, and a board's own words, are not buckets.
		{"Southern Africa", false},
		{"Europe", false},
		{"Gauteng", false},
		{"Central Region", false},
		{"Lagos", false},
		{"", false},
	}
	for _, c := range cases {
		if got := IsGeoBucket(c.in); got != c.want {
			t.Errorf("IsGeoBucket(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}
