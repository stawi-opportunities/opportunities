package notify_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

func TestSyncCatalog_SavesThePostReviewTemplates(t *testing.T) {
	byName := map[string]notify.Definition{}
	for _, d := range notify.SyncCatalog(notify.Templates{}) {
		byName[d.Name] = d
	}
	for name, vars := range map[string][]string{
		notify.DefaultTemplatePostReviewReleased: {"job_title", "job_url"},
		notify.DefaultTemplatePostReviewRejected: {"job_title", "reason"},
	} {
		d, ok := byName[name]
		require.True(t, ok, "the setup Job saves %s", name)
		for _, part := range []string{"subject", "html", "text", "sms", "whatsapp"} {
			for _, v := range vars {
				if part == "subject" && v != "job_title" {
					continue
				}
				require.Contains(t, d.Data[part], v, "%s %s", name, part)
			}
		}
	}
	h, ok := byName[notify.DefaultTemplatePostReviewHeld]
	require.True(t, ok, "the setup Job saves the moderator notice")
	held := &h
	for _, part := range []string{"subject", "html", "text", "sms"} {
		require.Contains(t, held.Data[part], "job_title", part)
	}
	require.NotContains(t, held.Data, "whatsapp", "never a free-form WhatsApp message (postreview sends on the SMS channel)")
	require.Contains(t, held.Data["html"], "{{html .review_url}}", "payload values are escaped in html")
	require.False(t, strings.Contains(held.Data["sms"], "usually quick"))
}
