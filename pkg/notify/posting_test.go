package notify_test

import (
	"bytes"
	"testing"
	"text/template"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// The paid-posting messages render every body with their variables, the
// links in full, and the SMS bodies fit three parts.
func TestPostingCatalog_Renders(t *testing.T) {
	t.Parallel()
	vars := map[string]any{
		"job": "Cook", "link": "https://pay.stawi.org/c/sess_1",
		"job_title": "House help", "expires_at": "5 December 2026, 10:00 UTC",
		"extend_url": "https://stawicv.test/post-job/?extend=j1",
	}
	langs := map[string][]string{}
	for _, d := range notify.PostingCatalog("", "") {
		langs[d.Name] = append(langs[d.Name], d.LanguageCode)
		require.NotEmpty(t, d.Data["sms"], d.Name)
		for body, text := range d.Data {
			tpl, err := template.New(d.Name + "/" + body).Parse(text)
			require.NoError(t, err, "%s/%s", d.Name, body)
			var out bytes.Buffer
			require.NoError(t, tpl.Execute(&out, vars))
			switch d.Name {
			case notify.DefaultTemplatePostIntakePay:
				require.Contains(t, out.String(), "https://pay.stawi.org/c/sess_1")
			case notify.DefaultTemplatePostExpiring:
				if body != "subject" {
					require.Contains(t, out.String(), "https://stawicv.test/post-job/?extend=j1", body)
				}
				require.Contains(t, out.String(), "5 December 2026, 10:00 UTC", body)
			}
			if body == "sms" {
				require.LessOrEqual(t, len(out.String()), 480, "%s fits in three SMS parts", d.Name)
			}
		}
	}
	require.ElementsMatch(t, []string{"en", "sw"}, langs[notify.DefaultTemplatePostIntakePay])
	require.ElementsMatch(t, []string{"en"}, langs[notify.DefaultTemplatePostExpiring])
	for _, d := range notify.PostingCatalog("", "") {
		if d.Name != notify.DefaultTemplatePostExpiring {
			require.Nil(t, d.Extra, "replies in the 24-hour window need no Meta template")
			continue
		}
		wa, ok := d.Extra["whatsapp"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, notify.MetaTemplatePostExpiring, wa["name"])
		require.Equal(t, "en", wa["language"])
		require.Equal(t, []any{"job_title"}, wa["params"])
	}
	custom := notify.PostingCatalog("x.pay", "x.exp")
	require.Equal(t, "x.pay", custom[0].Name)
	require.Equal(t, "x.exp", custom[2].Name)
}
