package notify_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"text/template"

	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

func TestIntakeCatalog_BothLanguagesAndChannels(t *testing.T) {
	t.Parallel()
	defs := notify.IntakeCatalog("", "")
	langs := map[string][]string{}
	for _, d := range defs {
		langs[d.Name] = append(langs[d.Name], d.LanguageCode)
		require.NotEmpty(t, d.Data["sms"], d.Name)
		require.Equal(t, d.Data["sms"], d.Data["whatsapp"], d.Name)
		require.Nil(t, d.Extra, "%s/%s: a reply in the 24-hour window names no Meta template", d.Name, d.LanguageCode)
		tpl, err := template.New(d.Name).Option("missingkey=error").Parse(d.Data["sms"])
		require.NoError(t, err, d.Name)
		var out bytes.Buffer
		require.NoError(t, tpl.Execute(&out, map[string]any{
			"job": "Cook", "link": "https://stawicv.test/post-job/?draft=t",
			"missing": []any{"town"}, "post_url": "https://stawicv.test/post-job/",
		}))
		if d.Name == notify.DefaultTemplatePostIntakeLink {
			require.Contains(t, out.String(), "https://stawicv.test/post-job/?draft=t")
			require.Contains(t, out.String(), "Cook")
		} else {
			require.Contains(t, out.String(), "https://stawicv.test/post-job/")
		}
		require.NotContains(t, d.Data["sms"], "https://", "%s: links come from the payload", d.Name)
		require.LessOrEqual(t, len(out.String()), 480, "fits in three SMS parts: %s", d.Name)
	}
	require.ElementsMatch(t, []string{"en", "sw"}, langs[notify.DefaultTemplatePostIntakeLink])
	require.ElementsMatch(t, []string{"en", "sw"}, langs[notify.DefaultTemplatePostIntakeHelp])
}

// The help reply drops the "or post at" line when the payload has no
// post_url (a reply queued before the payload carried it).
func TestIntakeCatalog_HelpWithoutPostURL(t *testing.T) {
	t.Parallel()
	for _, d := range notify.IntakeCatalog("", "") {
		if d.Name != notify.DefaultTemplatePostIntakeHelp {
			continue
		}
		var out bytes.Buffer
		require.NoError(t, template.Must(template.New(d.Name).Parse(d.Data["sms"])).Execute(&out, map[string]any{"missing": []any{"town"}}))
		require.NotContains(t, out.String(), "<no value>", d.LanguageCode)
		require.NotContains(t, out.String(), "Or post at", d.LanguageCode)
		require.NotContains(t, out.String(), "Au tangaza kwenye", d.LanguageCode)
	}
}

// The setup Job's sync saves the ATS app's job posting messages: both post
// intake replies in English and Swahili, the paid posting messages, each
// under its configured name. The ATS only sends them, so without this the
// replies wait in its outbox.
func TestSyncAll_SavesJobPostingTemplates(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		cfg  notify.Templates
		link string
		help string
		pay  string
		exp  string
	}{
		{
			name: "default names", cfg: notify.Templates{},
			link: notify.DefaultTemplatePostIntakeLink, help: notify.DefaultTemplatePostIntakeHelp,
			pay: notify.DefaultTemplatePostIntakePay, exp: notify.DefaultTemplatePostExpiring,
		},
		{
			name: "configured names",
			cfg:  notify.Templates{PostIntakeLink: "x.link", PostIntakeHelp: "x.help", PostIntakePay: "x.pay", PostExpiring: "x.exp"},
			link: "x.link", help: "x.help", pay: "x.pay", exp: "x.exp",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			admin := &recordingAdmin{}
			require.NoError(t, notify.SyncAll(context.Background(), admin, tc.cfg))
			for _, want := range []string{tc.link + "/en", tc.link + "/sw", tc.help + "/en", tc.help + "/sw", tc.pay + "/en", tc.pay + "/sw", tc.exp + "/en"} {
				req, ok := admin.saved[want]
				require.True(t, ok, "setup sync must save %s", want)
				data := req.GetData().AsMap()
				require.NotEmpty(t, data["sms"], want)
				require.NotEmpty(t, data["whatsapp"], want)
				require.Equal(t, "opportunities", req.GetExtra().AsMap()["product"], want)
			}
			require.NotContains(t, admin.saved, tc.exp+"/sw", "the expiry reminder is a Meta template on WhatsApp: English only")
			for key, req := range admin.saved {
				if strings.HasSuffix(key, "/en") {
					continue
				}
				_, meta := req.GetExtra().AsMap()["whatsapp"]
				require.False(t, meta, "%s: no non-English variant names a Meta template", key)
			}
			// The email templates are still synced.
			_, ok := admin.saved[notify.DefaultTemplateATSApplicantNew+"/en"]
			require.True(t, ok)
		})
	}
}

// Setup fails loudly when a job posting template cannot be saved, naming it
// with its language.
func TestSyncAll_ReportsFailedJobPostingTemplate(t *testing.T) {
	t.Parallel()
	admin := &recordingAdmin{fail: notify.DefaultTemplatePostIntakeHelp + "/sw"}
	err := notify.SyncAll(context.Background(), admin, notify.Templates{})
	require.ErrorContains(t, err, notify.DefaultTemplatePostIntakeHelp+"/sw")
	_, ok := admin.saved[notify.DefaultTemplatePostIntakeHelp+"/en"]
	require.True(t, ok, "the other templates are still saved")
	require.Error(t, notify.SyncAll(context.Background(), nil, notify.Templates{}))
}

// Every variable an html body outputs is escaped in the synced copy too
// (the expiry reminder shows the poster's job title).
func TestSyncCatalog_EscapesJobPostingHTML(t *testing.T) {
	t.Parallel()
	for _, d := range notify.SyncCatalog(notify.Templates{}) {
		if d.Name != notify.DefaultTemplatePostExpiring {
			continue
		}
		var out bytes.Buffer
		require.NoError(t, template.Must(template.New(d.Name).Parse(d.Data["html"])).Execute(&out, map[string]any{
			"job_title": "<script>x</script>", "expires_at": "5 December", "extend_url": "https://s.test/post-job/?extend=j",
		}))
		require.NotContains(t, out.String(), "<script>")
		require.Contains(t, out.String(), "&lt;script&gt;")
		return
	}
	t.Fatal("post.expiring is not synced")
}

// A Swahili poster is answered in Swahili: the catalog seeds the languages
// of the job posting templates.
func TestResolveLanguage_JobPostingTemplates(t *testing.T) {
	t.Parallel()
	require.Equal(t, "sw", notify.ResolveLanguage(notify.DefaultTemplatePostIntakeLink, "sw"))
	require.Equal(t, "sw", notify.ResolveLanguage(notify.DefaultTemplatePostIntakePay, "sw-KE"))
	require.Equal(t, "en", notify.ResolveLanguage(notify.DefaultTemplatePostExpiring, "sw"))
}

// recordingAdmin records every TemplateSave by name/language; fail makes one fail.
type recordingAdmin struct {
	ensureAdmin
	fail  string
	saved map[string]*notificationv1.TemplateSaveRequest
}

func (a *recordingAdmin) TemplateSave(ctx context.Context, req *notificationv1.TemplateSaveRequest) (*notificationv1.TemplateSaveResponse, error) {
	key := req.GetName() + "/" + req.GetLanguageCode()
	if key == a.fail {
		return nil, errors.New("permission denied")
	}
	if a.saved == nil {
		a.saved = map[string]*notificationv1.TemplateSaveRequest{}
	}
	a.saved[key] = req
	return a.ensureAdmin.TemplateSave(ctx, req)
}
