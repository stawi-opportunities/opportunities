package publish_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/html"

	"github.com/stawi-opportunities/opportunities/pkg/publish"
)

// The ngojobsinafrica Cook listing and 266 others carried these statements
// as text: the board's page put its ad bootstrap inside the job body and the
// extraction kept the script's text.
const adsPush = `(adsbygoogle = window.adsbygoogle || []).push({});`
const adsPushClient = `(adsbygoogle = window.adsbygoogle || []).push({ google_ad_client: &#34;ca-pub-0246961137609187&#34;, enable_page_level_ads: true });`

func TestStripAdScripts(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"adsense push at the start, glued to prose", `<p>` + adsPush + ` ` + adsPushClient + `JOB ADVERTISEMENT</p>`, `<p>JOB ADVERTISEMENT</p>`},
		{"adsense push mid-text keeps the sentence break", `<p>requirements. ` + adsPush + `2. Project Outcome</p>`, `<p>requirements. 2. Project Outcome</p>`},
		{"adsense push before closing tag", `<p>recruitment. ` + adsPush + `</p>`, `<p>recruitment.</p>`},
		{"adsense push with entity quotes", `Cook needed. (adsbygoogle = window.adsbygoogle || []).push({ google_ad_client: &quot;ca-pub-1&quot;, enable_page_level_ads: true }); Apply now.`, `Cook needed. Apply now.`},
		// A literal double quote delimits attributes in sanitised HTML: no
		// match takes one (DescriptionHTML removes the statement in its
		// sanitised, &#34; form).
		{"raw double quotes are not crossed", `Cook needed. (adsbygoogle = window.adsbygoogle || []).push({ google_ad_client: "ca-pub-1" }); Apply now.`, `Cook needed. (adsbygoogle = window.adsbygoogle || []).push({ google_ad_client: "ca-pub-1" }); Apply now.`},
		{"no match across a tag", `<p>(adsbygoogle = window.adsbygoogle || []).push({</p><p>});</p>`, `<p>(adsbygoogle = window.adsbygoogle || []).push({</p><p>});</p>`},
		{"adsense push without spaces or semicolon", `Cook.(adsbygoogle=window.adsbygoogle||[]).push({})Apply.`, `Cook.Apply.`},
		{"adsense push with escaped pipes", `Cook. (adsbygoogle = window.adsbygoogle &#124;&#124; []).push({}); Apply.`, `Cook. Apply.`},
		{"adsense ins element", `<p>Cook</p><ins class="adsbygoogle" style="display:block" data-ad-client="ca-pub-1" data-ad-slot="2"></ins><p>Apply</p>`, `<p>Cook</p><p>Apply</p>`},
		{"empty ins left by the sanitiser", `<p>Cook</p><ins></ins><p>Apply</p>`, `<p>Cook</p><p>Apply</p>`},
		{"gtag bootstrap", `Driver. window.dataLayer = window.dataLayer || []; function gtag(){dataLayer.push(arguments);} gtag('js', new Date()); gtag('config', 'G-ABC123'); Apply.`, `Driver. Apply.`},
		{"gtag with entity quotes", `Driver. gtag(&#39;config&#39;, &#39;UA-1-1&#39;); Apply.`, `Driver. Apply.`},
		{"dataLayer push object", `Driver. dataLayer.push({&#34;event&#34;: &#34;job_view&#34;}); Apply.`, `Driver. Apply.`},
		{"googletag display", `Nurse. googletag.cmd.push(function() { googletag.display('div-gpt-ad-1'); }); Apply.`, `Nurse. Apply.`},
		{"facebook pixel", `Nurse. !function(f,b,e,v,n,t,s){if(f.fbq)return;n=f.fbq=function(){n.callMethod?n.callMethod.apply(n,arguments):n.queue.push(arguments)};t=b.createElement(e);t.async=!0;t.src=v;s=b.getElementsByTagName(e)[0];s.parentNode.insertBefore(t,s)}(window, document,'script','https://connect.facebook.net/en_US/fbevents.js'); fbq('init', '1234'); fbq('track', 'PageView'); Apply.`, `Nurse. Apply.`},
		{"paragraph left empty is dropped", `<p>Cook</p><p>` + adsPush + `</p><p>Apply</p>`, `<p>Cook</p><p>Apply</p>`},
		// Prose that merely talks about these things stays.
		{"prose about adsense", `<p>Manage AdSense and adsbygoogle placements for our publishers.</p>`, `<p>Manage AdSense and adsbygoogle placements for our publishers.</p>`},
		{"prose about google tag manager", `<p>Experience with Google Tag Manager, gtag and the dataLayer is a plus.</p>`, `<p>Experience with Google Tag Manager, gtag and the dataLayer is a plus.</p>`},
		{"prose about pushing", `<p>Push the team to deliver (window cleaning || floors).</p>`, `<p>Push the team to deliver (window cleaning || floors).</p>`},
		{"code sample of javascript in a developer job", `<p>Write code like <code>items.push({id: 1});</code></p>`, `<p>Write code like <code>items.push({id: 1});</code></p>`},
		{"ins used for an insertion", `<p>Salary <ins>increased</ins></p>`, `<p>Salary <ins>increased</ins></p>`},
		{"whitespace only after the run", `Driver.gtag('js', new Date()); Apply.`, `Driver. Apply.`},
		{"inline tag before the run", `<p><strong>Cook</strong> ` + adsPush + ` wanted.</p>`, `<p><strong>Cook</strong> wanted.</p>`},
		{"inline tag after the run", `<p>Cook ` + adsPush + ` <b>now</b></p>`, `<p>Cook <b>now</b></p>`},
		{"line break after the run", `<p>Cook ` + adsPush + `<br/>Apply</p>`, `<p>Cook<br/>Apply</p>`},
		{"tracking pixel image", `<p>Cook</p><img src="https://www.facebook.com/tr?id=1&amp;ev=PageView&amp;noscript=1" height="1" width="1"><p>Apply</p>`, `<p>Cook</p><p>Apply</p>`},
		{"ordinary image stays", `<p>Cook</p><img src="https://example.org/kitchen.jpg"><p>Apply</p>`, `<p>Cook</p><img src="https://example.org/kitchen.jpg"><p>Apply</p>`},
		{"empty", ``, ``},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, publish.StripAdScripts(tc.in))
		})
	}
}

func TestStripAdScripts_Idempotent(t *testing.T) {
	in := `<p>` + adsPush + adsPushClient + `Cook</p>`
	once := publish.StripAdScripts(in)
	require.Equal(t, once, publish.StripAdScripts(once))
}

func TestDescriptionHTML_StripsAdScripts(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{"plain text", adsPush + " " + `(adsbygoogle = window.adsbygoogle || []).push({ google_ad_client: "ca-pub-1", enable_page_level_ads: true });Cook needed in Nairobi.`},
		{"html", `<div><p>` + adsPush + `Cook needed in Nairobi.</p><script>(adsbygoogle = window.adsbygoogle || []).push({});</script><ins class="adsbygoogle"></ins></div>`},
		{"entity-escaped html", `&lt;p&gt;(adsbygoogle = window.adsbygoogle || []).push({});Cook needed in Nairobi.&lt;/p&gt;`},
		{"noscript tracking pixel", `<p>Cook needed in Nairobi.</p><noscript><img height="1" width="1" src="https://www.facebook.com/tr?id=1&ev=PageView&noscript=1"/></noscript>`},
		{"entity-escaped noscript pixel", `&lt;p&gt;Cook needed in Nairobi.&lt;/p&gt;&lt;noscript&gt;&lt;img height=&quot;1&quot; src=&quot;https://www.facebook.com/tr?id=1&amp;ev=PageView&quot;/&gt;&lt;/noscript&gt;`},
		{"meta pixel loader as plain text", `Cook needed in Nairobi. !function(f,b,e,v,n,t,s){if(f.fbq)return;n=f.fbq=function(){n.callMethod?n.callMethod.apply(n,arguments):n.queue.push(arguments)};if(!f._fbq)f._fbq=n;n.push=n;n.loaded=!0;n.version='2.0';n.queue=[];t=b.createElement(e);t.async=!0;t.src=v;s=b.getElementsByTagName(e)[0];s.parentNode.insertBefore(t,s)}(window, document,'script','https://connect.facebook.net/en_US/fbevents.js'); fbq('init', '1234'); fbq('track', 'PageView');`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			out := publish.DescriptionHTML(tc.in)
			require.Contains(t, out, "Cook needed in Nairobi.")
			for _, junk := range []string{"adsbygoogle", "push(", "<ins", "<img", "facebook.com/tr"} {
				require.NotContains(t, out, junk)
			}
			require.Equal(t, out, publish.DescriptionHTML(out), "sanitising stored HTML again changes nothing")
		})
	}
}

func TestIdentityHTML_KeepsTheLegacyForm(t *testing.T) {
	// Identity (content hash, hash-derived posting ids) is computed from the
	// sanitised description as it was before ad stripping, so cleaning the
	// stored text does not fork a listing into a new canonical.
	in := `<p>` + adsPush + `Cook</p>`
	require.True(t, strings.Contains(publish.IdentityHTML(in), "adsbygoogle"))
	require.NotContains(t, publish.DescriptionHTML(in), "adsbygoogle")
}

func TestAdScriptFragments(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{"none", `<p>Cook</p>`, nil},
		{"distinct fragments in order", `<p>` + adsPush + ` ` + adsPushClient + `Cook ` + adsPush + `</p>`, []string{adsPush, adsPushClient}},
		{"empty ins", `<p>a</p><ins></ins>`, []string{`<ins></ins>`}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, publish.AdScriptFragments(tc.in))
		})
	}
}

// Removing ad text must never assemble markup the sanitiser did not see:
// whatever DescriptionHTML and CleanStoredHTML return is the sanitiser's
// own output, with no script, event handler or javascript: URL.
func TestAdStrip_CannotSpliceMarkup(t *testing.T) {
	const ad = `(adsbygoogle = window.adsbygoogle || []).push({});`
	hostile := []string{
		`<scr` + ad + `ipt>alert(1)</scr` + ad + `ipt>`,
		`<p>x</p><scr` + ad + `ipt src="https://evil.test/x.js"></scr` + ad + `ipt>`,
		`&lt;scr` + ad + `ipt&gt;alert(1)&lt;/script&gt;`,
		`&lt;img src=x on` + ad + `error=alert(1)&gt;`,
		`<img src=x on` + ad + `error=alert(1)>`,
		`<a href="java` + ad + `script:alert(1)">x</a>`,
		`<a href="jav&#x61;` + ad + `script:alert(1)">x</a>`,
		`&lt;a href=&quot;java` + ad + `script:alert(1)&quot;&gt;x&lt;/a&gt;`,
		// A fragment opening inside an attribute and closing in the text.
		`<a title="(adsbygoogle = window.adsbygoogle || []).push({" href="https://x.test">}); onmouseover=alert(1) x</a>`,
		`<p title="gtag('config', ">'); <img src=x onerror=alert(1)></p>`,
		`<p>dataLayer.push({"a": "</p><script>alert(1)</script>"});</p>`,
		`<div>googletag.cmd.push(function() { </div><img src=x onerror=alert(1)><div> });</div>`,
		`<p>!function(f,b,e,v,n,t,s){</p><script>alert(1)</script><p>}(window,document,'script','fbevents.js');</p>`,
		`<ins class="adsbygoogle"><scr</ins>ipt>alert(1)</script>`,
		`<noscript><scr</noscript>ipt>alert(1)</script>`,
		`<<script>alert(1)//<</script>` + ad,
		"plain " + ad + " <svg onload=alert(1)>",
	}
	for _, in := range hostile {
		t.Run(in, func(t *testing.T) {
			for name, out := range map[string]string{
				"DescriptionHTML":        publish.DescriptionHTML(in),
				"CleanStoredHTML":        publish.CleanStoredHTML(in),
				"CleanStoredHTML(clean)": publish.CleanStoredHTML(publish.DescriptionHTML(in)),
			} {
				requireInert(t, name, out)
			}
		})
	}
}

// requireInert parses out as a browser would and fails on any script-ish
// element, event-handler attribute or script URL.
func requireInert(t *testing.T, name, out string) {
	t.Helper()
	z := html.NewTokenizer(strings.NewReader(out))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			break
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		tok := z.Token()
		switch tok.Data {
		case "script", "svg", "iframe", "object", "embed", "style", "math":
			t.Fatalf("%s produced a <%s> element: %q", name, tok.Data, out)
		}
		for _, a := range tok.Attr {
			v := strings.ToLower(strings.Join(strings.Fields(a.Val), ""))
			if strings.HasPrefix(strings.ToLower(a.Key), "on") || strings.HasPrefix(v, "javascript:") ||
				strings.HasPrefix(v, "vbscript:") || strings.HasPrefix(v, "data:") {
				t.Fatalf("%s produced a live attribute %s=%q: %q", name, a.Key, a.Val, out)
			}
		}
	}
	require.Equal(t, out, publish.SanitizeHTML(out), "%s output is not the sanitiser's own output: %q", name, out)
}

// Many separate runs in one large body stay linear: each removal looks only
// at the tag next to it.
func TestStripAdScripts_ManyRunsInALargeBody(t *testing.T) {
	var in, want strings.Builder
	for i := range 20000 {
		in.WriteString("a gtag('js', 1); ")
		want.WriteString("a")
		if i < 19999 {
			want.WriteString(" ")
		}
	}
	require.Equal(t, want.String(), publish.StripAdScripts(in.String()))
}
