package business

import "testing"

func TestValidCompanyWebsite(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"https://acme.test", true},
		{"http://www.acme.co.ke/about", true},
		{"https://acme.test:8443", true},
		{"https://", false},
		{"acme.test", false},
		{"ftp://acme.test", false},
		{"https://user:pass@acme.test", false},
		{"https://localhost", false},
		{"https://", false},
		{"https://.acme.test", false},
		{"https://acme.test.", false},
		{"not a url", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := validCompanyWebsite(tc.raw); got != tc.want {
			t.Errorf("validCompanyWebsite(%q) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}
