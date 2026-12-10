package notify_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

func TestSyncCatalog_SavesThePostReviewTemplates(t *testing.T) {
	var held *notify.Definition
	for _, d := range notify.SyncCatalog(notify.Templates{}) {
		if d.Name == notify.DefaultTemplatePostReviewHeld {
			held = &d
		}
	}
	require.NotNil(t, held, "the setup Job saves the moderator notice")
	for _, part := range []string{"subject", "html", "text", "sms", "whatsapp"} {
		require.Contains(t, held.Data[part], "job_title", part)
	}
	require.Contains(t, held.Data["html"], "{{html .review_url}}", "payload values are escaped in html")
	require.False(t, strings.Contains(held.Data["sms"], "usually quick"))
}
