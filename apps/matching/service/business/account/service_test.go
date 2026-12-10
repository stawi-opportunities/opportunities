package account

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/seekerdata"
)

type fakeStore struct {
	rows   []domain.CandidateProfile
	erased bool
}

func (f *fakeStore) Candidates(_ context.Context, profileID string) ([]domain.CandidateProfile, seekerdata.Keys, error) {
	k := seekerdata.Keys{ProfileID: profileID}
	for _, r := range f.rows {
		k.CandidateIDs = append(k.CandidateIDs, r.ID)
	}
	return f.rows, k, nil
}

func (f *fakeStore) Export(context.Context, seekerdata.Keys, seekerdata.Limits) (*seekerdata.Data, error) {
	return &seekerdata.Data{}, nil
}

func (f *fakeStore) Erase(context.Context, seekerdata.Keys) (seekerdata.Erased, error) {
	f.erased = true
	return seekerdata.Erased{}, nil
}

type failingFiles struct{ refs []string }

func (f *failingFiles) DeleteObject(_ context.Context, ref string) error {
	f.refs = append(f.refs, ref)
	return errors.New("files service unavailable")
}

func TestDelete_FilesFailureStopsBeforeAnyRowIsRemoved(t *testing.T) {
	store := &fakeStore{rows: []domain.CandidateProfile{{BaseModel: domain.BaseModel{ID: "c1"}, ProfileID: "p1", CVStorageURI: "media1"}}}
	files := &failingFiles{}
	svc := &Service{Store: store, CVFiles: files}

	_, err := svc.Delete(context.Background(), "p1")

	require.Error(t, err)
	require.Equal(t, []string{"files:media1"}, files.refs)
	require.False(t, store.erased, "rows must stay so a retry can still find the CV file")
}

func TestFilesRef(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"media1", "files:media1", true},
		{"  media1 ", "files:media1", true},
		{"", "", false},
		{"raw/abc.html.gz", "", false}, // archive key (dev fallback): shared, left alone
		{"files:media1", "", false},
	} {
		got, ok := filesRef(tc.in)
		require.Equal(t, tc.ok, ok, tc.in)
		require.Equal(t, tc.want, got, tc.in)
	}
}

func TestDelete_PlanRenewalRules(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile domain.CandidateProfile
		wantErr error
	}{
		{"free seeker", domain.CandidateProfile{Subscription: domain.SubscriptionFree}, nil},
		{"monthly plan renewing", domain.CandidateProfile{Subscription: domain.SubscriptionPaid, BillingSubscriptionID: "s"}, ErrPlanRenews},
		{"paused monthly plan", domain.CandidateProfile{Subscription: domain.SubscriptionPastDue, BillingSubscriptionID: "s"}, ErrPlanRenews},
		{"monthly plan cancelled", domain.CandidateProfile{Subscription: domain.SubscriptionPaid, BillingSubscriptionID: "s", CancelAtPeriodEnd: true}, nil},
		{"one-month pass", domain.CandidateProfile{Subscription: domain.SubscriptionPaid, SubscriptionID: "pass"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.profile.ID, tc.profile.ProfileID = "c1", "p1"
			store := &fakeStore{rows: []domain.CandidateProfile{tc.profile}}
			_, err := (&Service{Store: store}).Delete(context.Background(), "p1")
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.False(t, store.erased)
				return
			}
			require.NoError(t, err)
			require.True(t, store.erased)
		})
	}
}

// The export reports the match alert setting in effect, as Settings shows it.
func TestExport_NotificationsShowMatchAlertsInEffect(t *testing.T) {
	cases := []struct {
		name string
		row  domain.CandidateProfile
		want bool
	}{
		{name: "subscriber who never chose", row: domain.CandidateProfile{Subscription: domain.SubscriptionPaid}, want: true},
		{name: "free seeker who never chose", row: domain.CandidateProfile{Subscription: domain.SubscriptionFree}, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.row.ID, tc.row.ProfileID = "c1", "p1"
			b, err := (&Service{Store: &fakeStore{rows: []domain.CandidateProfile{tc.row}}}).Export(context.Background(), "p1")
			require.NoError(t, err)
			require.NotNil(t, b.Notifications)
			require.Equal(t, tc.want, b.Notifications.MatchAlerts)
			raw, err := json.Marshal(b.Profile)
			require.NoError(t, err)
			var prof map[string]any
			require.NoError(t, json.Unmarshal(raw, &prof))
			require.Equal(t, tc.want, prof["match_alerts"], "the profile shows the same value")
		})
	}
}
