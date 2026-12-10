package postreview_test

import (
	"strconv"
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
