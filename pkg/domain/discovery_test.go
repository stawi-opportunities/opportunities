package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSafeHTTPURL(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"https://acme.co.ke/terms", "https://acme.co.ke/terms"},
		{"HTTPS://Acme.CO.KE/Terms", "https://acme.co.ke/Terms"},
		{"  http://example.com/x?y=1  ", "http://example.com/x?y=1"},
		{"javascript:alert(1)", ""},
		{"JaVaScRiPt:alert(document.cookie)", ""},
		{"data:text/html,<script>alert(1)</script>", ""},
		{"DATA:text/html;base64,PHNjcmlwdD4=", ""},
		{"//evil.example.com/terms", ""},
		{"/terms", ""},
		{"vbscript:msgbox(1)", ""},
		{"https:evil", ""},
		{"https://user:pw@evil.example.com/", ""},
		{"ftp://example.com/terms", ""},
		{"", ""},
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			require.Equal(t, tc.want, SafeHTTPURL(tc.in))
		})
	}
}

func TestDiscoveryEvidenceSanitize(t *testing.T) {
	e := &DiscoveryEvidence{
		TermsURL:   "javascript:alert(1)",
		SampleURLs: []string{"https://acme.co.ke/jobs/1", "data:text/html,x", "//evil.com/a", "HTTP://ACME.co.ke/jobs/2"},
	}
	e.Sanitize()
	require.Empty(t, e.TermsURL)
	require.Equal(t, []string{"https://acme.co.ke/jobs/1", "http://acme.co.ke/jobs/2"}, e.SampleURLs)

	only := &DiscoveryEvidence{TermsURL: "https://acme.co.ke/terms", SampleURLs: []string{"javascript:x"}}
	only.Sanitize()
	require.Equal(t, "https://acme.co.ke/terms", only.TermsURL)
	require.Nil(t, only.SampleURLs)

	var none *DiscoveryEvidence
	require.NotPanics(t, none.Sanitize)
}
