package jobqueue

import "testing"

func TestEmbedPriorCurrent(t *testing.T) {
	h1, h2 := "h1", "h2"
	yes, no := true, false
	live := embedPrior{Exists: true, HasEmbedding: true, Status: "active", SourceHash: &h1, SourceActive: &yes}
	with := func(f func(*embedPrior)) embedPrior { p := live; f(&p); return p }
	cases := []struct {
		name  string
		prior embedPrior
		hash  string
		want  bool
	}{
		{"unchanged live listing", live, "h1", true},
		{"new listing", embedPrior{}, "h1", false},
		{"content changed", live, "h2", false},
		{"no incoming hash", live, "", false},
		{"no stored hash", with(func(p *embedPrior) { p.SourceHash = nil }), "h1", false},
		{"new source lineage", with(func(p *embedPrior) { p.SourceHash, p.SourceActive = nil, nil }), "h1", false},
		{"no embedding", with(func(p *embedPrior) { p.HasEmbedding = false }), "h1", false},
		{"hidden", with(func(p *embedPrior) { p.Hidden = true }), "h1", false},
		{"expired", with(func(p *embedPrior) { p.Status = "expired" }), "h1", false},
		{"lineage inactive", with(func(p *embedPrior) { p.SourceActive = &no }), "h1", false},
		{"other stored hash", with(func(p *embedPrior) { p.SourceHash = &h2 }), "h1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.prior.current(tc.hash); got != tc.want {
				t.Fatalf("current(%q) = %v, want %v", tc.hash, got, tc.want)
			}
		})
	}
}
