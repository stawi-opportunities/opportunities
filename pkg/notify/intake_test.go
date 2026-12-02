package notify_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"text/template"

	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

func TestIntakeCatalog_BothLanguagesAndChannels(t *testing.T) {
	t.Parallel()
	defs := notify.IntakeCatalog("", "", "https://stawicv.test/")
	langs := map[string][]string{}
	for _, d := range defs {
		langs[d.Name] = append(langs[d.Name], d.LanguageCode)
		require.NotEmpty(t, d.Data["sms"], d.Name)
		require.Equal(t, d.Data["sms"], d.Data["whatsapp"], d.Name)
		tpl, err := template.New(d.Name).Parse(d.Data["sms"])
		require.NoError(t, err, d.Name)
		var out bytes.Buffer
		require.NoError(t, tpl.Execute(&out, map[string]any{"job": "Cook", "link": "https://stawicv.test/post-job/?draft=t"}))
		if d.Name == notify.DefaultTemplatePostIntakeLink {
			require.Contains(t, out.String(), "https://stawicv.test/post-job/?draft=t")
			require.Contains(t, out.String(), "Cook")
		} else {
			require.Contains(t, out.String(), "https://stawicv.test/post-job/")
		}
		require.LessOrEqual(t, len(out.String()), 480, "fits in three SMS parts: %s", d.Name)
	}
	require.ElementsMatch(t, []string{"en", "sw"}, langs[notify.DefaultTemplatePostIntakeLink])
	require.ElementsMatch(t, []string{"en", "sw"}, langs[notify.DefaultTemplatePostIntakeHelp])
}

// Each language is saved even when the other is already stored.
func TestEnsureDefinitions_SavesEachLanguage(t *testing.T) {
	t.Parallel()
	admin := &langAdmin{}
	require.NoError(t, notify.EnsureDefinitions(context.Background(), admin, notify.IntakeCatalog("", "", "https://x.test")))
	require.Len(t, admin.saved, 4)
	require.Contains(t, strings.Join(admin.saved, ","), notify.DefaultTemplatePostIntakeHelp+"/sw")
	require.Error(t, notify.EnsureDefinitions(context.Background(), nil, nil))
}

type langAdmin struct {
	ensureAdmin
	saved []string
}

func (a *langAdmin) TemplateSave(ctx context.Context, req *notificationv1.TemplateSaveRequest) (*notificationv1.TemplateSaveResponse, error) {
	a.saved = append(a.saved, req.GetName()+"/"+req.GetLanguageCode())
	return a.ensureAdmin.TemplateSave(ctx, req)
}
