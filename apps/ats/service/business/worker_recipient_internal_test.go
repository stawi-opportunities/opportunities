package business

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

type stubContacts struct {
	ids   map[string]string
	err   error
	asked []string
}

func (s *stubContacts) ContactID(_ context.Context, detail string) (string, error) {
	s.asked = append(s.asked, detail)
	if s.err != nil {
		return "", s.err
	}
	return s.ids[detail], nil
}

// A message is sent to a profile or a contact id only: an email address or
// phone number is replaced by its contact, and a message the worker cannot
// address is an error (retried) or, naming no one, dropped.
func TestOutboxWorker_Recipient(t *testing.T) {
	ctx := context.Background()
	contacts := &stubContacts{ids: map[string]string{"new@example.com": "c-email", "+254712345678": "c-phone"}}
	w := &OutboxWorker{Contacts: contacts}

	cases := []struct {
		name      string
		in        notify.Message
		wantID    string
		wantErr   error
		wantAsked bool
	}{
		{"invite by email", notify.Message{Email: " new@example.com "}, "c-email", nil, true},
		{"intake reply by phone", notify.Message{Phone: "+254712345678", Channel: "whatsapp"}, "c-phone", nil, true},
		{"intake reply from a known contact", notify.Message{Phone: "+254712345678", ContactID: "c-known"}, "c-known", nil, false},
		{"profile recipient", notify.Message{ProfileID: "p1"}, "", nil, false},
		{"no one", notify.Message{}, "", errNoAddress, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			contacts.asked = nil
			out, err := w.recipient(ctx, tc.in)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tc.wantID, out.ContactID)
			require.Equal(t, tc.wantAsked, len(contacts.asked) == 1)
			if tc.wantAsked {
				require.Empty(t, out.Email, "the address is not sent")
				require.Empty(t, out.Phone)
				require.Equal(t, tc.in.Channel, out.Channel, "the channel is kept")
			}
		})
	}

	_, err := (&OutboxWorker{}).recipient(ctx, notify.Message{Email: "new@example.com"})
	require.ErrorIs(t, err, errContactsUnavailable, "no resolver: an error, never a silent no-op")

	down := errors.New("service-profile down")
	_, err = (&OutboxWorker{Contacts: &stubContacts{err: down}}).recipient(ctx, notify.Message{Email: "new@example.com"})
	require.ErrorIs(t, err, down)
}
