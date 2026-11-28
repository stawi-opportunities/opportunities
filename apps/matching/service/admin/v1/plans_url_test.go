package v1

import "testing"

func TestResolvePlansURL(t *testing.T) {
	tests := []struct {
		name, plans, site, want string
	}{
		{name: "explicit wins", plans: "https://x.test/plans", site: "https://site.test", want: "https://x.test/plans"},
		{name: "derived from public site", site: "https://opportunities.example.test", want: "https://opportunities.example.test/pricing/"},
		{name: "trailing slash on site", site: "https://opportunities.example.test/", want: "https://opportunities.example.test/pricing/"},
		{name: "nothing configured falls back to the opportunities site", want: "https://opportunities.stawi.org/pricing/"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolvePlansURL(tc.plans, tc.site); got != tc.want {
				t.Fatalf("ResolvePlansURL(%q, %q) = %q, want %q", tc.plans, tc.site, got, tc.want)
			}
		})
	}
}
