package crawlpolicy

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/attribution"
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

// The link-back sources are exactly the credited ones: every host and base
// URL in the source-credit list is link_back (or stricter), so a source the
// listing page credits always keeps its own apply URL.
func TestSourceTerms_LinkBackHostsComeFromTheCreditList(t *testing.T) {
	credits, err := attribution.Credits()
	require.NoError(t, err)
	require.NotEmpty(t, credits)
	var want []string
	for _, c := range credits {
		require.NotEqual(t, "", SourceTerms(c.BaseURL), "credited source %s has reuse terms", c.Name)
		for _, h := range c.Hosts {
			want = append(want, h)
			require.Contains(t, []string{SourceTermsLinkBack, SourceTermsNoRedistribution}, SourceTerms("https://"+h+"/x"), h)
		}
	}
	require.ElementsMatch(t, want, linkBackSourceHosts())
	require.Subset(t, RestrictedSourceHosts(), want)
}
