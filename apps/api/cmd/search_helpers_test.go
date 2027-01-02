package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestOpportunityAPIShapesAlwaysExposeApplyURL(t *testing.T) {
	const applyURL = "https://example.test/apply/role"
	j := job{Slug: "role", Title: "Role", ApplyURL: applyURL}

	search := toSearchResult(j, nil)
	if search.ApplyURL != applyURL {
		t.Fatalf("search apply_url = %q", search.ApplyURL)
	}

	detailJSON, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(detailJSON), `"apply_url":"`+applyURL+`"`) {
		t.Fatalf("detail response omits apply_url: %s", detailJSON)
	}
}

func TestToSearchResultIncludesDeadline(t *testing.T) {
	dl := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	j := job{Slug: "s", Title: "T", ApplyURL: "https://x.test", Deadline: &dl, Kind: "scholarship"}
	search := toSearchResult(j, nil)
	if search.Deadline == nil || !search.Deadline.Equal(dl) {
		t.Fatalf("deadline = %v, want %v", search.Deadline, dl)
	}
	raw, err := json.Marshal(search)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"deadline"`) {
		t.Fatalf("search result JSON missing deadline: %s", raw)
	}
}

func TestOrderByClauseClosingSoon(t *testing.T) {
	got := orderByClause("closing_soon")
	if !strings.Contains(got, "deadline ASC") {
		t.Fatalf("closing_soon order = %q, want deadline ASC", got)
	}
	got = orderByClause("recent")
	if !strings.Contains(got, "posted_at DESC") {
		t.Fatalf("recent order = %q, want posted_at DESC", got)
	}
}

func TestPublicAttributes(t *testing.T) {
	in := map[string]any{
		"description":                   "raw",
		"title":                         "raw title",
		"content_hash":                  "h",
		"how_to_apply":                  "secret",
		"how_to_apply_peel":             "pending",
		"how_to_apply_peel_attempts":    2,
		"how_to_apply_peel_lease_owner": "w",
		"employment_type":               "full_time",
		"categories":                    []any{"nursing"},
		"field_of_study":                "medicine",
		"employer_verified":             true,
	}
	got := publicAttributes(in)
	want := map[string]any{
		"employment_type":   "full_time",
		"categories":        []any{"nursing"},
		"field_of_study":    "medicine",
		"employer_verified": true,
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("publicAttributes = %v, want %v", got, want)
	}
	if len(in) != 11 {
		t.Fatalf("input map was mutated: %v", in)
	}
	if publicAttributes(nil) != nil {
		t.Fatal("nil in, nil out")
	}
	if got := publicAttributes(map[string]any{}); got == nil || len(got) != 0 {
		t.Fatalf("empty in, empty out: %v", got)
	}
}

// A search hit says when its source forbids redistribution, from the
// source's stamp (whatever the apply URL) or, for an unstamped row, an apply
// URL on that source, so the SSR sitemap can leave it out.
func TestToSearchResult_FlagsNoRedistributionSources(t *testing.T) {
	cases := []struct {
		name     string
		attrs    map[string]any
		applyURL string
		want     bool
	}{
		{"stamped, enriched apply url", map[string]any{"source_terms": "no_redistribution"}, "https://careers.acme.example/jobs/1", true},
		{"unstamped row on the source", nil, "https://himalayas.app/companies/acme/jobs/1", true},
		{"link-back source", map[string]any{"source_terms": "link_back"}, "https://remoteok.com/remote-jobs/1", false},
		{"ordinary listing", nil, "https://careers.acme.example/jobs/1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toSearchResult(job{Slug: "s", Title: "T", ApplyURL: tc.applyURL, Attributes: tc.attrs}, nil)
			if got.RedistributionForbidden != tc.want {
				t.Fatalf("redistribution_forbidden = %v, want %v", got.RedistributionForbidden, tc.want)
			}
			raw, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			if has := strings.Contains(string(raw), `"redistribution_forbidden":true`); has != tc.want {
				t.Fatalf("wire flag present = %v, want %v: %s", has, tc.want, raw)
			}
		})
	}
}

// A list card's location is the city, a subdivision name and the country
// code: never a labour-market bucket or a bare subdivision code.
func TestBuildLocationText_NoBucketsOrCodes(t *testing.T) {
	cases := []struct {
		name                  string
		city, region, country string
		want                  string
	}{
		{"bucket", "", "southern_africa", "MW", "MW"},
		{"bucket west", "", "west_africa", "NG", "NG"},
		{"bucket americas", "", "americas", "US", "US"},
		{"city code to name", "Lilongwe", "09", "MW", "Lilongwe, Central Region, MW"},
		{"abuja", "Abuja", "16", "NG", "Abuja, Federal Capital Territory, NG"},
		{"lagos", "Lagos", "LA", "NG", "Lagos, NG"},
		{"johannesburg", "Johannesburg", "GP", "ZA", "Johannesburg, Gauteng, ZA"},
		{"abu dhabi", "Abu Dhabi", "AZ", "AE", "Abu Dhabi, AE"},
		{"kano", "Kano", "KN", "NG", "Kano, NG"},
		{"kampala", "Kampala", "C", "UG", "Kampala, Central Region, UG"},
		{"doha", "Doha", "DA", "QA", "Doha, QA"},
		{"nairobi", "Nairobi", "30", "KE", "Nairobi, KE"},
		{"unknown code", "Jos", "PL", "NG", "Jos, NG"},
		{"name kept", "Thika", "Kiambu", "KE", "Thika, Kiambu, KE"},
		{"three-letter state kept", "Ibadan", "Oyo", "NG", "Ibadan, Oyo, NG"},
		{"country only", "", "", "KE", "KE"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := buildLocationText(job{City: c.city, Region: c.region, Country: c.country})
			if got != c.want {
				t.Errorf("buildLocationText = %q, want %q", got, c.want)
			}
		})
	}
}
