package jobqueue

import (
	"testing"
	"time"
)

func TestEmbedPriorCurrent(t *testing.T) {
	k1, k2 := "k1", "k2"
	yes, no := true, false
	live := embedPrior{Exists: true, HasEmbedding: true, Status: "active", EmbeddedKey: &k1, SourceActive: &yes}
	with := func(f func(*embedPrior)) embedPrior { p := live; f(&p); return p }
	cases := []struct {
		name  string
		prior embedPrior
		key   string
		want  bool
	}{
		{"unchanged live listing", live, "k1", true},
		{"new listing", embedPrior{}, "k1", false},
		{"content changed", live, "k2", false},
		{"no incoming key", live, "", false},
		{"never embedded under a key", with(func(p *embedPrior) { p.EmbeddedKey = nil }), "k1", false},
		{"new source lineage", with(func(p *embedPrior) { p.SourceActive = nil }), "k1", false},
		{"no embedding", with(func(p *embedPrior) { p.HasEmbedding = false }), "k1", false},
		{"hidden", with(func(p *embedPrior) { p.Hidden = true }), "k1", false},
		{"expired", with(func(p *embedPrior) { p.Status = "expired" }), "k1", false},
		{"lineage inactive", with(func(p *embedPrior) { p.SourceActive = &no }), "k1", false},
		{"other embedded key", with(func(p *embedPrior) { p.EmbeddedKey = &k2 }), "k1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.prior.current(tc.key); got != tc.want {
				t.Fatalf("current(%q) = %v, want %v", tc.key, got, tc.want)
			}
		})
	}
}

func TestFreshnessKey(t *testing.T) {
	day := time.Date(2026, 11, 29, 8, 0, 0, 0, time.UTC)
	laterSameDay := day.Add(10 * time.Hour)
	nextDay := day.Add(24 * time.Hour)
	base := func() Canonical {
		return Canonical{Kind: "job", Country: "KE", AmountMax: 100, PostedAt: &day,
			Attributes: map[string]any{"content_hash": "abc"}}
	}
	same := base()
	same.PostedAt = &laterSameDay
	tests := []struct {
		name   string
		mutate func(*Canonical)
		equal  bool
	}{
		{"identical", func(*Canonical) {}, true},
		{"posted_at later the same day", func(c *Canonical) { c.PostedAt = &laterSameDay }, true},
		{"posted_at next day", func(c *Canonical) { c.PostedAt = &nextDay }, false},
		{"posted_at removed", func(c *Canonical) { c.PostedAt = nil }, false},
		{"kind", func(c *Canonical) { c.Kind = "tender" }, false},
		{"country", func(c *Canonical) { c.Country = "UG" }, false},
		{"amount_max", func(c *Canonical) { c.AmountMax = 200 }, false},
		{"content hash", func(c *Canonical) { c.Attributes = map[string]any{"content_hash": "abd"} }, false},
	}
	want := FreshnessKey(base())
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := base()
			tc.mutate(&c)
			if got := FreshnessKey(c) == want; got != tc.equal {
				t.Fatalf("equal = %v, want %v", got, tc.equal)
			}
		})
	}
	if FreshnessKey(Canonical{Kind: "job"}) != "" {
		t.Fatal("no content hash must give no key")
	}
}
