package destination

import (
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCleanURL_StripsTrackingKeepsMeaning(t *testing.T) {
	cases := []struct{ in, board, want string }{
		{"https://Careers.Acme.example/jobs/42?utm_source=board&utm_medium=x&gclid=1#apply", "", "https://careers.acme.example/jobs/42"},
		{"https://job-boards.greenhouse.io/acme/jobs/1?gh_src=abc&gh_jid=1", "", "https://job-boards.greenhouse.io/acme/jobs/1?gh_jid=1"},
		{"https://join.com/companies/acme/1-x?pid=a06ced", "", "https://join.com/companies/acme/1-x"},
		{"https://da.mcidirecthire.com/External/Job?Ref=TEkB_x-1&utm_source=MyJobMag", "", "https://da.mcidirecthire.com/External/Job?Ref=TEkB_x-1"},
		{"https://jobs.lefourgon.com/o/logistique?source=Arbeitnow", "arbeitnow.com", "https://jobs.lefourgon.com/o/logistique"},
		{"https://example.com/view?pid=7", "", "https://example.com/view?pid=7"}, // pid is only tracking on join.com
		{"https://example.com/view?ref=myjobmag&id=3", "myjobmag.com", "https://example.com/view?id=3"},
		{"ftp://example.com/x", "", ""},
		{"https://user:pw@example.com/x", "", ""},
		{"/relative", "", ""},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, CleanURLFrom(tc.in, tc.board), tc.in)
	}
}

func TestRegistrableDomain(t *testing.T) {
	require.Equal(t, "brightermonday.co.ke", RegistrableDomain("https://www.brightermonday.co.ke/listings/x"))
	require.Equal(t, "myjobmag.co.za", RegistrableDomain("https://www.myjobmag.co.za/apply-now/1"))
	require.Equal(t, "greenhouse.io", RegistrableDomain("https://job-boards.eu.greenhouse.io/a/jobs/1"))
}

func TestIsParameterSpace(t *testing.T) {
	trap := []string{
		"https://x.example/a?" + repeatParams(30),
		"https://x.example/cal/2026/cal/2026/cal/2026/cal/2026",
		"https://x.example/?q=" + strings.Repeat("a", 1100),
	}
	for _, raw := range trap {
		u, _ := url.Parse(raw)
		require.True(t, isParameterSpace(u), raw[:40])
	}
	u, _ := url.Parse("https://x.example/jobs/42?ref=a&lang=en")
	require.False(t, isParameterSpace(u))
}

func repeatParams(n int) string {
	s := ""
	for i := range n {
		if i > 0 {
			s += "&"
		}
		s += "p" + string(rune('a'+i%26)) + string(rune('a'+i/26)) + "=1"
	}
	return s
}
