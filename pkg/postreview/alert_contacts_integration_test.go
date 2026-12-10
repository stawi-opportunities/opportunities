//go:build integration

package postreview_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

// The partition's alert contacts (set in the admin) address a hold; the env
// list (POST_REVIEW_MODERATOR_CONTACT_IDS) is used only when there are none
// or they cannot be read.
func TestSender_AddressesHoldsToTheAlertContacts(t *testing.T) {
	cases := []struct {
		name     string
		contacts []string
		err      error
		env      []string
		want     []string
	}{
		{"alert contacts win over the env list", []string{"alert-1", "alert-2"}, nil, []string{"env-1"}, []string{"alert-1", "alert-2"}},
		{"no alert contacts: the env list", nil, nil, []string{"env-1"}, []string{"env-1"}},
		{"alert contacts unreadable: the env list", nil, errors.New("db down"), []string{"env-1"}, []string{"env-1"}},
		{"alert contacts and no env list", []string{"alert-1"}, nil, nil, []string{"alert-1"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, s, db := newSender(t)
			s.Moderators = tc.env
			calls := 0
			s.AlertContacts = func(context.Context) ([]string, error) {
				calls++
				return tc.contacts, tc.err
			}
			ctx := context.Background()
			hold(t, db, "job-a", "Gardener")
			hold(t, db, "job-b", "Watchman")

			res := drain(t, ctx, s)
			require.Equal(t, 2*len(tc.want), res.FannedOut)
			require.Equal(t, 1, calls, "read once per drain")
			for _, job := range []string{"job-a", "job-b"} {
				var got []string
				for _, r := range notices(t, db, job) {
					if r.ContactID != "" {
						got = append(got, r.ContactID)
					}
				}
				require.ElementsMatch(t, tc.want, got, job)
			}
		})
	}
}

// With neither list the hold waits, as before.
func TestSender_NoAlertContactsNoEnvWaits(t *testing.T) {
	_, s, db := newSender(t)
	s.AlertContacts = func(context.Context) ([]string, error) { return nil, nil }
	hold(t, db, "job-w", "Cook")
	res := drain(t, context.Background(), s)
	require.Zero(t, res.FannedOut)
	require.Equal(t, "pending", notices(t, db, "job-w")[0].Status)
}
