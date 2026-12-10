package postreview_test

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/postreview"
)

func TestContactIDs_TrimsDropsBlanksAndDuplicates(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want []string
	}{
		{"unset", nil, nil},
		{"blank entries", []string{"", "  "}, nil},
		{"trimmed", []string{" c1 ", "c2"}, []string{"c1", "c2"}},
		{"duplicates keep first order", []string{"c2", "c1", "c2", " c1"}, []string{"c2", "c1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, postreview.ContactIDs(tc.in))
		})
	}
}

func TestHeldDedupeKey_OnePerHold(t *testing.T) {
	at := time.Date(2026, 12, 10, 9, 30, 0, 123456000, time.UTC)
	later := at.Add(time.Microsecond)
	key := postreview.HeldDedupeKey("job1", &at, 3)
	require.Equal(t, "held|job1|"+strconv.FormatInt(at.UnixMicro(), 10), key)
	require.Equal(t, key, postreview.HeldDedupeKey("job1", &at, 7), "a redelivery at another revision is the same hold")
	require.Equal(t, key, postreview.HeldDedupeKey("job1", &at, 0))
	require.NotEqual(t, key, postreview.HeldDedupeKey("job1", &later, 3), "held again later (same revision) is a new hold")
	require.NotEqual(t, key, postreview.HeldDedupeKey("job2", &at, 3))

	// Without held_at the revision keys it, never colliding with a time.
	require.Equal(t, "held|job1|r3", postreview.HeldDedupeKey("job1", nil, 3))
	require.Equal(t, "held|job1|r3", postreview.HeldDedupeKey("job1", &time.Time{}, 3))
}

func TestModeratorDedupeKey_OnePerHoldAndModerator(t *testing.T) {
	parent := postreview.HeldDedupeKey("job1", nil, 1)
	require.Equal(t, parent+"|c1", postreview.ModeratorDedupeKey(parent, "c1"))
	require.NotEqual(t, postreview.ModeratorDedupeKey(parent, "c1"), postreview.ModeratorDedupeKey(parent, "c2"))
}

func TestMessage_HeldNoticeAddressesTheModeratorContact(t *testing.T) {
	row := postreview.NoticeRecord{
		ID: "d0abc", Kind: postreview.KindHeld, JobID: "job1", ContactID: "contact-9",
		Title: "House help needed", Reason: "held: new poster review",
	}
	msg, ok := postreview.Message(row, "https://stawicv.test/")
	require.True(t, ok)
	require.Equal(t, "d0abc", msg.ID, "the outbox row id makes a repeated send a duplicate service-notification drops")
	require.Equal(t, notify.DefaultTemplatePostReviewHeld, msg.Template)
	require.Equal(t, "contact-9", msg.ContactID)
	require.Empty(t, msg.ProfileID, "a moderator is addressed by contact id only")
	require.Empty(t, msg.Email)
	require.Equal(t, notify.ChannelSMS, msg.Channel,
		"never free-form WhatsApp: an email contact still gets email, a phone contact an SMS")
	require.Equal(t, "House help needed", msg.Variables["job_title"])
	require.Equal(t, "new poster review", msg.Variables["reason"])
	require.Equal(t, "https://stawicv.test/admin/jobs?review=posts", msg.Variables["review_url"])
}

func TestMessage_HeldNoticeWithoutContactIsNotSendable(t *testing.T) {
	_, ok := postreview.Message(postreview.NoticeRecord{ID: "x", Kind: postreview.KindHeld}, "https://s.test")
	require.False(t, ok)
	_, ok = postreview.Message(postreview.NoticeRecord{ID: "x", Kind: "unknown", ContactID: "c"}, "https://s.test")
	require.False(t, ok)
}

func TestMessage_ReleasedNoticeTellsThePosterItIsLive(t *testing.T) {
	row := postreview.NoticeRecord{ID: "r1", Kind: postreview.KindReleased, JobID: "job1", ProfileID: "poster-1",
		Title: "Cook needed", Slug: "cook-needed-ab12"}
	msg, ok := postreview.Message(row, "https://stawicv.test")
	require.True(t, ok)
	require.Equal(t, "r1", msg.ID)
	require.Equal(t, notify.DefaultTemplatePostReviewReleased, msg.Template)
	require.Equal(t, "poster-1", msg.ProfileID, "the poster is reached through their profile's contacts")
	require.Empty(t, msg.ContactID)
	require.Equal(t, "Cook needed", msg.Variables["job_title"])
	require.Equal(t, "https://stawicv.test/jobs/cook-needed-ab12/", msg.Variables["job_url"])
	require.Empty(t, msg.Channel, "a poster is a user: their own channel choice applies, as for other user notices")
	require.Equal(t, "Cook needed", msg.Variables[notify.WAKeyJobTitle], "the WhatsApp template's {{1}}")
}

// The poster's WhatsApp parameters are never empty (Meta rejects an empty
// one): no reason reads as the posting rules; a post without a title has no
// title parameter, so the notice goes by email instead of reading wrong.
func TestMessage_PosterNoticeWhatsAppParams(t *testing.T) {
	tests := []struct {
		name       string
		row        postreview.NoticeRecord
		wantTitle  any
		wantReason any
	}{
		{name: "rejected with a reason",
			row:       postreview.NoticeRecord{ID: "a", Kind: postreview.KindRejected, ProfileID: "p", Title: "Cook\n(night)", Reason: "rejected: asks for a fee."},
			wantTitle: "Cook (night)", wantReason: "asks for a fee"},
		{name: "rejected without a public reason",
			row:       postreview.NoticeRecord{ID: "b", Kind: postreview.KindRejected, ProfileID: "p", Title: "Cook", Reason: "operator_removed"},
			wantTitle: "Cook", wantReason: notify.WAFallbackReason},
		{name: "released without a title",
			row: postreview.NoticeRecord{ID: "c", Kind: postreview.KindReleased, ProfileID: "p", Slug: "x"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			msg, ok := postreview.Message(tt.row, "https://stawicv.test")
			require.True(t, ok)
			require.Equal(t, tt.wantTitle, msg.Variables[notify.WAKeyJobTitle])
			require.Equal(t, tt.wantReason, msg.Variables[notify.WAKeyReason])
		})
	}
}

func TestMessage_RejectedNoticeGivesThePosterTheReason(t *testing.T) {
	long := strings.Repeat("é", postreview.MaxReasonRunes+50)
	cases := []struct{ name, stored, want string }{
		{"moderator reason", "rejected: asks applicants for a fee", "asks applicants for a fee"},
		{"empty moderator reason", "rejected:", ""},
		{"internal code", "operator_removed", ""},
		{"free text without the rejected prefix", "duplicate post", ""},
		{"a hold reason", "held: new poster review", ""},
		{"long reason is cut to the cap", "rejected: " + long, strings.Repeat("é", postreview.MaxReasonRunes)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			row := postreview.NoticeRecord{ID: "r2", Kind: postreview.KindRejected, ProfileID: "poster-2", Title: "Cook", Reason: tc.stored}
			msg, ok := postreview.Message(row, "https://stawicv.test")
			require.True(t, ok)
			require.Equal(t, notify.DefaultTemplatePostReviewRejected, msg.Template)
			require.Equal(t, "poster-2", msg.ProfileID)
			require.Equal(t, tc.want, msg.Variables["reason"])
			require.Empty(t, msg.Channel)
		})
	}
}

func TestClampReason_TrimsAndCutsOnCharacters(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"short", "  fee  ", "fee"},
		{"at the cap", strings.Repeat("a", postreview.MaxReasonRunes), strings.Repeat("a", postreview.MaxReasonRunes)},
		{"over the cap", strings.Repeat("a", postreview.MaxReasonRunes+1), strings.Repeat("a", postreview.MaxReasonRunes)},
		{"multibyte not split", strings.Repeat("ü", postreview.MaxReasonRunes+3), strings.Repeat("ü", postreview.MaxReasonRunes)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, postreview.ClampReason(tc.in))
		})
	}
}

func TestMessage_PosterNoticeWithoutProfileIsNotSendable(t *testing.T) {
	for _, kind := range []string{postreview.KindReleased, postreview.KindRejected} {
		_, ok := postreview.Message(postreview.NoticeRecord{ID: "x", Kind: kind}, "https://s.test")
		require.False(t, ok, kind)
	}
}
