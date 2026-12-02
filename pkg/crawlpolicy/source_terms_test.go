package crawlpolicy

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSourceTerms_ByTheSourcesOwnHost(t *testing.T) {
	cases := []struct {
		name, source, want string
	}{
		{"himalayas", "https://himalayas.app", SourceTermsNoRedistribution},
		{"himalayas api endpoint", "https://himalayas.app/jobs/api?limit=20", SourceTermsNoRedistribution},
		{"himalayas subdomain", "https://www.himalayas.app/", SourceTermsNoRedistribution},
		{"bare host", "himalayas.app", SourceTermsNoRedistribution},
		{"remoteok", "https://remoteok.com/api", SourceTermsLinkBack},
		{"remoteok io", "https://remoteok.io", SourceTermsLinkBack},
		{"jobicy", "https://jobicy.com/api/v2/remote-jobs", SourceTermsLinkBack},
		{"lookalike host", "https://nothimalayas.app", ""},
		{"suffix trick", "https://himalayas.app.evil.test", ""},
		{"other board", "https://www.myjobmag.co.ke", ""},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, SourceTerms(tc.source))
		})
	}
}

func TestRedistributionForbidden_ReadsTheSourceStampFirst(t *testing.T) {
	stamped := map[string]any{SourceTermsAttr: SourceTermsNoRedistribution}
	cases := []struct {
		name     string
		attrs    map[string]any
		applyURL string
		want     bool
	}{
		{"stamped, apply url elsewhere", stamped, "https://careers.acme.example/jobs/1", true},
		{"legacy row on the source host", nil, "https://himalayas.app/companies/acme/jobs/x", true},
		{"link-back source may be redistributed", map[string]any{SourceTermsAttr: SourceTermsLinkBack}, "https://remoteok.com/x", false},
		{"ordinary listing", map[string]any{}, "https://careers.acme.example/jobs/1", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, RedistributionForbidden(tc.attrs, tc.applyURL))
		})
	}
}
