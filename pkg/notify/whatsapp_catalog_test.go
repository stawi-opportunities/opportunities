package notify_test

import (
	"strings"
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// Every match alert template carries the Meta template service-notification
// sends when it delivers the alert on WhatsApp, with the count as {{1}}, and
// a WhatsApp body that renders the count without decimals.
func TestMatchAlertTemplatesNameTheMetaTemplate(t *testing.T) {
	want := map[string]bool{
		notify.DefaultTemplateMatchesReady:  false,
		notify.DefaultTemplateMatchesFree:   false,
		notify.DefaultTemplateMatchesDigest: false,
	}
	for _, d := range notify.Catalog(notify.Templates{}) {
		if _, ok := want[d.Name]; !ok {
			continue
		}
		want[d.Name] = true
		wa, ok := d.Extra["whatsapp"].(map[string]any)
		require.True(t, ok, d.Name)
		require.Equal(t, notify.MetaTemplateMatches, wa["name"], d.Name)
		requireEnglishOnly(t, wa, d.Name)
		require.Equal(t, []any{"count"}, wa["params"], d.Name)

		if d.Name == notify.DefaultTemplateMatchesFree {
			continue // the teaser's own body: TestCatalog_FreeTeaserRenders
		}
		tmpl, err := template.New(d.Name).Parse(d.Data["whatsapp"])
		require.NoError(t, err, d.Name)
		var b strings.Builder
		require.NoError(t, tmpl.Execute(&b, map[string]any{"count": float64(3), "dashboard_url": "https://site.test/dashboard/#matches"}))
		require.Contains(t, b.String(), "You have new job matches on Stawi CV (3).", d.Name)
		require.Contains(t, b.String(), "https://site.test/dashboard/#matches", d.Name)
	}
	for name, seen := range want {
		require.True(t, seen, "%s is not in the catalog", name)
	}
}

// The free teaser keeps the approved stawi_job_matches until the owner sets
// WHATSAPP_TEMPLATE_FREE_TEASER to the teaser template Meta approved; then
// it names that one, with the title, the count of more matches and the
// price as {{1}}..{{3}}.
func TestFreeTeaserWhatsAppTemplateSwitch(t *testing.T) {
	extra := func(cfg notify.Templates) map[string]any {
		for _, d := range notify.Catalog(cfg) {
			if d.Name == notify.DefaultTemplateMatchesFree {
				return d.Extra["whatsapp"].(map[string]any)
			}
		}
		t.Fatal("matches.free is not in the catalog")
		return nil
	}
	old := extra(notify.Templates{})
	require.Equal(t, notify.MetaTemplateMatches, old["name"])
	require.Equal(t, []any{"count"}, old["params"])

	approved := extra(notify.Templates{WhatsAppFreeTeaser: notify.MetaTemplateFreeTeaser})
	require.Equal(t, notify.MetaTemplateFreeTeaser, approved["name"])
	requireEnglishOnly(t, approved, "matches.free")
	require.Equal(t, []any{"title", "more_count", "price"}, approved["params"])
}

// A definition's extra is saved with the description and product.
func TestEnsureOne_SavesExtra(t *testing.T) {
	cli := &recordingAdmin{}
	require.NoError(t, notify.SyncAll(t.Context(), cli, notify.Templates{}))
	req, ok := cli.saved[notify.DefaultTemplateMatchesReady+"/en"]
	require.True(t, ok)
	extra := req.GetExtra().AsMap()
	require.Equal(t, "opportunities", extra["product"])
	require.Equal(t, notify.MetaTemplateMatches, extra["whatsapp"].(map[string]any)["name"])
}

// The new-applicant notice reaches a phone-only poster on WhatsApp outside the 24-hour
// window through the Meta utility template, with the job title as its parameter.
func TestApplicantNewNamesTheMetaTemplate(t *testing.T) {
	for _, d := range notify.Catalog(notify.Templates{}) {
		if d.Name != notify.DefaultTemplateATSApplicantNew {
			continue
		}
		wa, ok := d.Extra["whatsapp"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, notify.MetaTemplateNewApplicant, wa["name"])
		requireEnglishOnly(t, wa, d.Name)
		require.Equal(t, []any{"job_title"}, wa["params"])
		return
	}
	t.Fatal("applicant.new is not in the catalog")
}

// Meta templates are approved in English only: no catalog template may name a
// Meta template in another language, or service-notification would ask Meta
// for a template that was never approved.
func TestEveryMetaTemplateIsEnglishOnly(t *testing.T) {
	seen := 0
	for _, d := range notify.Catalog(notify.Templates{}) {
		wa, ok := d.Extra["whatsapp"].(map[string]any)
		if !ok {
			continue
		}
		seen++
		requireEnglishOnly(t, wa, d.Name)
	}
	require.Equal(t, 4, seen, "applicant.new and the three match alert templates name a Meta template")
}

func requireEnglishOnly(t *testing.T, wa map[string]any, name string) {
	t.Helper()
	require.Equal(t, "en", wa["language"], name)
	require.Equal(t, map[string]any{"en": "en"}, wa["languages"], name)
}
