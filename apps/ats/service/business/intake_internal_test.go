package business

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

func TestIntakeReplyMessage(t *testing.T) {
	link := intakeReplyMessage("", "", "", "o1", map[string]any{
		"kind": IntakeReplyLink, "phone": "+254712345678", "channel": "whatsapp", "lang": "sw", "link": "https://x/post-job/?draft=t",
	})
	assert.Equal(t, notify.DefaultTemplatePostIntakeLink, link.Template)
	assert.Equal(t, "+254712345678", link.Phone)
	assert.Equal(t, "whatsapp", link.Channel)
	assert.Equal(t, "sw", link.Language)
	assert.Equal(t, "o1", link.ID)
	assert.Empty(t, link.ProfileID)

	help := intakeReplyMessage("tpl.link", "tpl.help", "", "o2", map[string]any{"kind": IntakeReplyHelp, "phone": "+256772123456", "channel": "sms"})
	assert.Equal(t, "tpl.help", help.Template)
	assert.Equal(t, "sms", help.Channel)
}

func TestCountryOfPhone(t *testing.T) {
	cases := map[string]string{
		"+254712345678": "KE", "+256772123456": "UG", "+255712345678": "TZ", "+250788123456": "RW",
		"+27821234567": "ZA", "+4412345678": "GB",
		"+14155552671": "US", "+919876543210": "IN", "+5511912345678": "BR", "+491712345678": "DE", "+881612345678": "",
	}
	for phone, want := range cases {
		assert.Equal(t, want, CountryOfPhone(phone), phone)
	}
}
