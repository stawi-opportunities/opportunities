package destination

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func fixturePage(t *testing.T, u, name string, code int, hdr http.Header) (*Page, *doc) {
	t.Helper()
	if hdr == nil {
		hdr = http.Header{}
	}
	p := &Page{URL: u, Status: code, Header: hdr, Body: []byte(fixture(t, name))}
	return p, parseDoc(p)
}

func TestDetectTrap_ClassifiesUnusablePages(t *testing.T) {
	cfHeader := http.Header{"Cf-Mitigated": []string{"challenge"}}
	cases := []struct {
		name, url, fixture string
		code               int
		hdr                http.Header
		want               string
	}{
		{"cloudflare challenge page", "https://careers.acme.example/jobs/1", "challenge_cloudflare.html", 403, nil, TrapChallenge},
		{"cloudflare challenge header", "https://careers.acme.example/jobs/1", "dest_readable.html", 403, cfHeader, TrapChallenge},
		{"captcha wall", "https://careers.acme.example/jobs/1", "captcha.html", 200, nil, TrapCaptcha},
		{"login form", "https://careers.acme.example/jobs/1", "login.html", 200, nil, TrapLogin},
		{"login path", "https://board.example/account/login?next=/jobs/1", "dest_readable.html", 200, nil, TrapLogin},
		{"javascript-only shell", "https://careers.acme.example/jobs/1", "js_shell.html", 200, nil, TrapJSRequired},
		{"redirect interstitial", "https://board.example/out/1", "interstitial.html", 200, nil, TrapInterstitial},
		{"real job page", "https://careers.acme.example/jobs/1", "dest_jsonld.html", 200, nil, ""},
		{"real readable page", "https://careers.acme.example/jobs/1", "dest_readable.html", 200, nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, d := fixturePage(t, tc.url, tc.fixture, tc.code, tc.hdr)
			require.Equal(t, tc.want, detectTrap(p, d))
		})
	}
}

func TestApplyCandidates_FindsTheEmployerLink(t *testing.T) {
	t.Run("board apply redirector labelled with the employer's host", func(t *testing.T) {
		_, d := fixturePage(t, "https://www.myjobmag.example/job/senior-backend-engineer", "board_redirector.html", 200, nil)
		c, loginOnly := applyCandidates(d, "myjobmag.example")
		require.False(t, loginOnly)
		require.NotEmpty(t, c)
		require.Equal(t, "https://www.myjobmag.example/apply-now/1402262", c[0].url)
		for _, x := range c {
			require.NotContains(t, x.url, "ads.example", "unlabeled sponsor links are not candidates")
			require.NotContains(t, x.url, "facebook", "share links are not candidates")
			require.NotContains(t, x.url, "/terms")
		}
	})
	t.Run("company portal link beats ATS legal pages", func(t *testing.T) {
		_, d := fixturePage(t, "https://board.example/jobs/companies/acme/senior-backend-engineer-1", "board_portal.html", 200, nil)
		c, _ := applyCandidates(d, "board.example")
		require.Len(t, c, 1)
		require.True(t, strings.HasSuffix(c[0].url, "/apply"))
	})
	t.Run("board that wants a login to apply", func(t *testing.T) {
		_, d := fixturePage(t, "https://board.example/listings/senior-backend-engineer", "board_login.html", 200, nil)
		c, loginOnly := applyCandidates(d, "board.example")
		require.Empty(t, c)
		require.True(t, loginOnly)
	})
	t.Run("email application has no destination", func(t *testing.T) {
		_, d := fixturePage(t, "https://board.example/job/finance-officer", "board_email.html", 200, nil)
		c, loginOnly := applyCandidates(d, "board.example")
		require.Empty(t, c)
		require.False(t, loginOnly)
	})
}

func TestClosedSignal(t *testing.T) {
	_, d := fixturePage(t, "https://careers.acme.example/jobs/1", "dest_closed.html", 200, nil)
	require.NotEmpty(t, closedSignal(d))
	_, d = fixturePage(t, "https://careers.acme.example/jobs/1", "dest_jsonld.html", 200, nil)
	require.Empty(t, closedSignal(d))
}
