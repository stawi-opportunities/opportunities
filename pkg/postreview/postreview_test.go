package postreview_test

import (
	"testing"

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

func TestHeldDedupeKey_OnePerHoldAndModerator(t *testing.T) {
	a := postreview.HeldDedupeKey("job1", 3, "c1")
	require.Equal(t, a, postreview.HeldDedupeKey("job1", 3, "c1"), "a redelivered hold maps to the same key")
	require.NotEqual(t, a, postreview.HeldDedupeKey("job1", 3, "c2"), "each moderator gets their own notice")
	require.NotEqual(t, a, postreview.HeldDedupeKey("job1", 5, "c1"), "a later hold of the same post is a new notice")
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
