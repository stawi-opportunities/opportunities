package notify

import (
	"testing"

	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
)

// Search returns a template by name even with no content in the language
// asked for: only content in that language means it exists there.
func TestHasLanguage(t *testing.T) {
	english := &notificationv1.Template{Name: "x", Data: []*notificationv1.TemplateData{
		{Type: "sms", Language: &notificationv1.Language{Code: "en"}},
	}}
	both := &notificationv1.Template{Name: "x", Data: []*notificationv1.TemplateData{
		{Type: "sms", Language: &notificationv1.Language{Code: "en"}},
		{Type: "sms", Language: &notificationv1.Language{Code: "sw"}},
	}}
	if hasLanguage(english, "sw") {
		t.Fatal("an English-only template is not stored in Swahili")
	}
	if !hasLanguage(both, "sw") || !hasLanguage(english, "en") || !hasLanguage(&notificationv1.Template{}, "") {
		t.Fatal("content in the language, or English, counts")
	}
}
