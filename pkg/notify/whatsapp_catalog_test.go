package notify_test

import (
	"context"
	"testing"

	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// The WhatsApp alert template carries the Meta template service-notification
// sends, in both languages, with the count as its only parameter.
func TestWhatsAppCatalog_NamesTheMetaTemplate(t *testing.T) {
	defs := notify.WhatsAppCatalog("")
	require.Len(t, defs, 2)
	langs := map[string]bool{}
	for _, d := range defs {
		langs[d.LanguageCode] = true
		require.Equal(t, notify.DefaultTemplateMatchesWhatsApp, d.Name)
		wa, ok := d.Extra["whatsapp"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, notify.MetaTemplateMatches, wa["name"])
		require.Equal(t, map[string]any{"en": "en", "sw": "sw"}, wa["languages"])
		require.Equal(t, []any{"count"}, wa["params"])
		require.Contains(t, d.Data["whatsapp"], "{{.count}}")
	}
	require.Equal(t, map[string]bool{"en": true, "sw": true}, langs)
}

// A definition's extra is saved with the description and product.
func TestEnsureOne_SavesExtra(t *testing.T) {
	cli := &extraAdmin{}
	require.NoError(t, notify.EnsureDefinitions(t.Context(), cli, notify.WhatsAppCatalog("x.wa")))
	require.Len(t, cli.saved, 2)
	extra := cli.saved[0].GetExtra().AsMap()
	require.Equal(t, "opportunities", extra["product"])
	require.Equal(t, notify.MetaTemplateMatches, extra["whatsapp"].(map[string]any)["name"])
}

type extraAdmin struct {
	ensureAdmin
	saved []*notificationv1.TemplateSaveRequest
}

func (a *extraAdmin) TemplateSave(ctx context.Context, req *notificationv1.TemplateSaveRequest) (*notificationv1.TemplateSaveResponse, error) {
	a.saved = append(a.saved, req)
	return a.ensureAdmin.TemplateSave(ctx, req)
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
		require.Equal(t, []any{"job_title"}, wa["params"])
		return
	}
	t.Fatal("applicant.new is not in the catalog")
}
