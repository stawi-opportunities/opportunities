package pdfadverts

import (
	"encoding/json"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"
)

func TestLoadProfiles_BundledProfilesCompile(t *testing.T) {
	all, err := LoadProfiles()

	require.NoError(t, err)
	require.NotEmpty(t, all)
	for base, p := range all {
		require.Equal(t, base, p.BaseURL)
		require.GreaterOrEqual(t, p.interval(), minDocumentInterval, p.ID)
	}
}

func validProfile() map[string]any {
	return map[string]any{
		"id": "example", "base_url": "https://example.go.ke/careers/", "employer": "Example Board",
		"country": "KE", "time_zone": "Africa/Nairobi",
		"discover": []any{map[string]any{"link_pattern": `\.pdf$`, "max": 2}},
		"post":     map[string]any{"pattern": `(?m)^(?P<number>\d+)\.\s+`},
		"labels":   []any{map[string]any{"field": "duties", "pattern": `Duties:`}},
	}
}

func loadOne(t *testing.T, mutate func(map[string]any)) error {
	t.Helper()
	p := validProfile()
	mutate(p)
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	_, err = loadProfiles(fstest.MapFS{"profiles/p.json": {Data: raw}}, "profiles")
	return err
}

func TestLoadProfiles_RejectsBadProfiles(t *testing.T) {
	cases := map[string]func(map[string]any){
		"id with a colon":        func(p map[string]any) { p["id"] = "a:b" },
		"http base url":          func(p map[string]any) { p["base_url"] = "http://example.go.ke/" },
		"no employer":            func(p map[string]any) { p["employer"] = "" },
		"bad country":            func(p map[string]any) { p["country"] = "Kenya" },
		"bad time zone":          func(p map[string]any) { p["time_zone"] = "Mars/Olympus" },
		"delay over the lease":   func(p map[string]any) { p["delay_ms"] = 121000 },
		"pages over the ceiling": func(p map[string]any) { p["max_pages"] = maxPagesCeiling + 1 },
		"unknown layout":         func(p map[string]any) { p["layout"] = "ocr" },
		"no hops":                func(p map[string]any) { p["discover"] = []any{} },
		"hop keeps too many":     func(p map[string]any) { p["discover"] = []any{map[string]any{"link_pattern": "x", "max": 11}} },
		"hops multiply past cap": func(p map[string]any) {
			p["discover"] = []any{map[string]any{"link_pattern": "x", "max": 4}, map[string]any{"link_pattern": "y", "max": 4}}
		},
		"bad regex":                 func(p map[string]any) { p["tail"] = "(" },
		"post without number":       func(p map[string]any) { p["post"] = map[string]any{"pattern": `^\d+\.`} },
		"unknown label field":       func(p map[string]any) { p["labels"] = []any{map[string]any{"field": "salary_band", "pattern": "x"}} },
		"closing date no group":     func(p map[string]any) { p["closing_date"] = "on or before" },
		"first section is a sub":    func(p map[string]any) { p["sections"] = []any{map[string]any{"pattern": "x", "sub": true}} },
		"unknown key (typo)":        func(p map[string]any) { p["closing_dates"] = "x" },
		"industry rule no industry": func(p map[string]any) { p["industry_rules"] = []any{map[string]any{"pattern": "x"}} },
	}
	require.NoError(t, loadOne(t, func(map[string]any) {}), "the base profile is valid")
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			require.Error(t, loadOne(t, mutate))
		})
	}
}

func TestLoadProfiles_RejectsDuplicates(t *testing.T) {
	a, err := json.Marshal(validProfile())
	require.NoError(t, err)
	other := validProfile()
	other["base_url"] = "https://other.go.ke/"
	b, err := json.Marshal(other)
	require.NoError(t, err)

	_, err = loadProfiles(fstest.MapFS{"profiles/a.json": {Data: a}, "profiles/b.json": {Data: b}}, "profiles")

	require.ErrorContains(t, err, "id")
}
