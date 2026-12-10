package main

import (
	"testing"

	"github.com/stretchr/testify/require"

	atsconfig "github.com/stawi-opportunities/opportunities/apps/ats/config"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// The ATS's email-only messages stay on email when one phone channel is
// live: the decorator knows which channels each ATS template has text for.
func TestATSTemplates_EmailOnlyMessagesStayOnEmail(t *testing.T) {
	cfg := &atsconfig.Config{
		MessageTemplateInterviewScheduled: notify.DefaultTemplateATSInterviewScheduled,
		MessageTemplateApplicationUpdated: notify.DefaultTemplateATSApplicationUpdated,
		MessageTemplateInterviewProposed:  notify.DefaultTemplateATSInterviewProposed,
	}
	channels := notify.TemplateChannels(notify.SyncCatalog(atsTemplates(cfg)))
	whatsAppOnly := notify.PhoneChannels{WhatsApp: true}
	for _, tpl := range []string{cfg.MessageTemplateInterviewScheduled, cfg.MessageTemplateApplicationUpdated, cfg.MessageTemplateInterviewProposed} {
		got := channels(tpl)
		require.NotNil(t, got, "%s is in the catalog", tpl)
		require.Equal(t, notify.RouteDecision{Type: notify.ChannelEmail, Pin: true},
			notify.DecideRoute(notify.ChannelPrefs{}, whatsAppOnly, got), tpl)
	}
}
