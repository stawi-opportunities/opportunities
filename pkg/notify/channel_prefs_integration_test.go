//go:build integration

package notify_test

import (
	"context"
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"

	"github.com/stawi-opportunities/opportunities/pkg/notify"
)

// The notification decorator reads a seeker's phone channel choice by
// platform profile id (or a legacy candidate id).
func TestMessageChannels_ReadsTheSeekersChoice(t *testing.T) {
	db, ctx := setupDB(t)
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, comm_whatsapp, comm_sms, message_channels_chosen_at) VALUES
		('cand_never', 'prof_never', false, false, NULL),
		('cand_onboard', 'prof_onboard', true, false, NULL),
		('cand_sms', 'prof_sms', false, true, now()),
		('cand_off', 'prof_off', false, false, now()),
		('cand_legacy', '', true, true, now())`)
	require.NoError(t, err)

	cases := []struct {
		key  string
		want notify.ChannelPrefs
	}{
		{key: "prof_never", want: notify.ChannelPrefs{Found: true}},
		{key: "prof_onboard", want: notify.ChannelPrefs{Found: true, WhatsApp: true}},
		{key: "prof_sms", want: notify.ChannelPrefs{Found: true, Chosen: true, SMS: true}},
		{key: "prof_off", want: notify.ChannelPrefs{Found: true, Chosen: true}},
		{key: "cand_legacy", want: notify.ChannelPrefs{Found: true, Chosen: true, WhatsApp: true, SMS: true}},
		{key: "prof_employer", want: notify.ChannelPrefs{}},
		{key: "", want: notify.ChannelPrefs{}},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			got, err := notify.MessageChannels(ctx, db, tc.key)
			require.NoError(t, err)
			require.Equal(t, tc.want, got)
		})
	}
}

// A deleted candidate row is not a seeker any more.
func TestMessageChannels_IgnoresDeletedRows(t *testing.T) {
	db, ctx := setupDB(t)
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, comm_sms, message_channels_chosen_at, deleted_at)
		VALUES ('cand_gone', 'prof_gone', true, now(), now())`)
	require.NoError(t, err)

	got, err := notify.MessageChannels(ctx, db, "prof_gone")
	require.NoError(t, err)
	require.False(t, got.Found)
}

func TestMessageChannels_ErrorsWhenTheStoreIsDown(t *testing.T) {
	db, ctx := setupDB(t)
	require.NoError(t, db.Close())

	_, err := notify.MessageChannels(ctx, db, "prof_any")
	require.Error(t, err)
}

func setupDB(t *testing.T) (*sql.DB, context.Context) {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	return db, ctx
}
