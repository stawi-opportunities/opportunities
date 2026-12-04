package notify

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
)

// A template is asked for in the recipient's language only where the
// catalog defines it in that language; otherwise English. No preference
// stays empty (service-notification's default).
func TestResolveLanguage(t *testing.T) {
	RegisterTemplates([]Definition{
		{Name: "template.test.custom", LanguageCode: "en"},
		{Name: "template.test.custom", LanguageCode: "FR"},
	})
	cases := []struct {
		name, template, preferred, want string
	}{
		{"intake has Swahili", DefaultTemplatePostIntakeLink, "sw", "sw"},
		{"region tag falls to the base language", DefaultTemplatePostIntakeHelp, "sw-KE", "sw"},
		{"underscore tag", DefaultTemplatePostIntakeHelp, "SW_ke", "sw"},
		{"digest is English only", DefaultTemplateWeeklyJobsDigest, "sw", "en"},
		{"English asked, English given", DefaultTemplateMatchesDigest, "en", "en"},
		{"language with no template text", DefaultTemplateMatchesReady, "fr", "en"},
		{"registered catalog", "template.test.custom", "fr", "fr"},
		{"registered catalog, other language", "template.test.custom", "sw", "en"},
		{"template not in any catalog", "template.unknown", "sw", "en"},
		{"no preference", DefaultTemplatePostIntakeLink, "", ""},
		{"blank preference", DefaultTemplatePostIntakeLink, "  ", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ResolveLanguage(tc.template, tc.preferred); got != tc.want {
				t.Fatalf("ResolveLanguage(%q, %q) = %q, want %q", tc.template, tc.preferred, got, tc.want)
			}
		})
	}
}

// A renamed template (MESSAGE_TEMPLATE_* override) is known once its
// catalog is registered.
func TestRegisterCatalog_RenamedTemplate(t *testing.T) {
	const renamed = "template.test.renamed.digest"
	if got := ResolveLanguage(renamed, "en"); got != "en" {
		t.Fatalf("unknown template: %q", got)
	}
	RegisterCatalog(Templates{WeeklyJobsDigest: renamed})
	if got := ResolveLanguage(renamed, "sw"); got != "en" {
		t.Fatalf("renamed English-only template asked in %q", got)
	}
}

// Send asks service-notification for the resolved language: the weekly
// digest of a Swahili-speaking seeker goes out in English (its only
// language), never as a Swahili template that does not exist.
func TestSend_ResolvesTheTemplateLanguage(t *testing.T) {
	cap := &captureNotificationService{}
	server := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(server, cap)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, srv.URL)))

	for _, m := range []Message{
		{Template: DefaultTemplateWeeklyJobsDigest, ProfileID: "p1", Language: "sw"},
		{Template: DefaultTemplatePostIntakeLink, Phone: "+254700000000", Language: "sw"},
		{Template: DefaultTemplateMatchesReady, ProfileID: "p1"},
	} {
		if err := Send(context.Background(), cli, m); err != nil {
			t.Fatalf("Send: %v", err)
		}
	}
	cap.mu.Lock()
	defer cap.mu.Unlock()
	want := []string{"en", "sw", ""}
	if len(cap.got) != len(want) {
		t.Fatalf("got %d notifications", len(cap.got))
	}
	for i, n := range cap.got {
		if n.GetLanguage() != want[i] {
			t.Fatalf("notification %d (%s): language %q, want %q", i, n.GetTemplate(), n.GetLanguage(), want[i])
		}
	}
}
