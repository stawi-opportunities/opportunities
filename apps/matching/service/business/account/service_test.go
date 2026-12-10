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
	rows        []domain.CandidateProfile
	attachments []string
	erased      bool
}

func (f *fakeStore) AttachmentKeys(context.Context, seekerdata.Keys) ([]string, error) {
	return f.attachments, nil
}

// fakeOnSite stands in for the ATS.
type fakeOnSite struct {
	apps    []OnSiteApplication
	err     error
	deleted []string
}

func (f *fakeOnSite) List(context.Context, string) ([]OnSiteApplication, bool, error) {
	return f.apps, false, f.err
}

func (f *fakeOnSite) Delete(_ context.Context, profileID string) (int64, error) {
	if f.err != nil {
		return 0, f.err
	}
	f.deleted = append(f.deleted, profileID)
	return int64(len(f.apps)), nil
}

type recordingBlobs struct {
	keys []string
	err  error
}

func (b *recordingBlobs) Delete(_ context.Context, key string) error {
	if b.err != nil {
		return b.err
	}
	b.keys = append(b.keys, key)
	return nil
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
	svc := &Service{Store: store, CVFiles: files, OnSite: &fakeOnSite{}}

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
			_, err := (&Service{Store: store, OnSite: &fakeOnSite{}}).Delete(context.Background(), "p1")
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

func TestDelete_EmployerApplications(t *testing.T) {
	seeker := []domain.CandidateProfile{{BaseModel: domain.BaseModel{ID: "c1"}, ProfileID: "p1"}}
	t.Run("ATS not configured: refused, nothing removed", func(t *testing.T) {
		store := &fakeStore{rows: seeker}
		_, err := (&Service{Store: store}).Delete(context.Background(), "p1")
		require.ErrorIs(t, err, ErrOnSiteUnavailable)
		require.False(t, store.erased)
	})
	t.Run("ATS fails: refused, nothing removed, the CV file kept", func(t *testing.T) {
		store := &fakeStore{rows: []domain.CandidateProfile{{BaseModel: domain.BaseModel{ID: "c1"}, ProfileID: "p1", CVStorageURI: "media1"}}}
		files := &failingFiles{}
		_, err := (&Service{Store: store, CVFiles: files, OnSite: &fakeOnSite{err: errors.New("unavailable")}}).Delete(context.Background(), "p1")
		require.ErrorIs(t, err, ErrOnSiteUnavailable)
		require.Empty(t, files.refs, "the CV is not touched before the employers' copies are gone")
		require.False(t, store.erased)
	})
	t.Run("anonymised at the employers before the rows go", func(t *testing.T) {
		store := &fakeStore{rows: seeker}
		ats := &fakeOnSite{apps: []OnSiteApplication{{ID: "a1"}, {ID: "a2"}}}
		out, err := (&Service{Store: store, OnSite: ats}).Delete(context.Background(), "p1")
		require.NoError(t, err)
		require.Equal(t, []string{"p1"}, ats.deleted)
		require.Equal(t, int64(2), out.Removed["employer_applications_anonymised"])
		require.True(t, store.erased)
		require.Contains(t, out.Kept[1], "Applicant deleted their account")
	})
}

func TestDelete_ApplicationAttachmentFiles(t *testing.T) {
	seeker := []domain.CandidateProfile{{BaseModel: domain.BaseModel{ID: "c1"}, ProfileID: "p1"}}
	t.Run("deleted before the rows", func(t *testing.T) {
		store := &fakeStore{rows: seeker, attachments: []string{"att/1", "att/2"}}
		blobs := &recordingBlobs{}
		out, err := (&Service{Store: store, OnSite: &fakeOnSite{}, Attachments: blobs}).Delete(context.Background(), "p1")
		require.NoError(t, err)
		require.Equal(t, []string{"att/1", "att/2"}, blobs.keys)
		require.Equal(t, int64(2), out.Removed["application_attachment_files"])
		require.True(t, store.erased)
	})
	t.Run("a failed file delete keeps the rows for a retry", func(t *testing.T) {
		store := &fakeStore{rows: seeker, attachments: []string{"att/1"}}
		_, err := (&Service{Store: store, OnSite: &fakeOnSite{}, Attachments: &recordingBlobs{err: errors.New("r2 down")}}).
			Delete(context.Background(), "p1")
		require.Error(t, err)
		require.False(t, store.erased)
	})
	t.Run("no attachments store: refused before anything is removed", func(t *testing.T) {
		store := &fakeStore{rows: []domain.CandidateProfile{{BaseModel: domain.BaseModel{ID: "c1"}, ProfileID: "p1", CVStorageURI: "media1"}},
			attachments: []string{"att/1"}}
		ats, files := &fakeOnSite{}, &failingFiles{}
		_, err := (&Service{Store: store, OnSite: ats, CVFiles: files}).Delete(context.Background(), "p1")
		require.ErrorIs(t, err, ErrAttachmentsUnavailable)
		require.Empty(t, ats.deleted)
		require.Empty(t, files.refs)
		require.False(t, store.erased)
	})
	t.Run("no attachments and no store: fine", func(t *testing.T) {
		store := &fakeStore{rows: seeker}
		_, err := (&Service{Store: store, OnSite: &fakeOnSite{}}).Delete(context.Background(), "p1")
		require.NoError(t, err)
		require.True(t, store.erased)
	})
}

func TestExport_IncludesEmployerApplications(t *testing.T) {
	store := &fakeStore{}
	ats := &fakeOnSite{apps: []OnSiteApplication{{ID: "a1", JobTitle: "Cook", Employer: "Hotel", CoverNote: "Hello"}}}
	b, err := (&Service{Store: store, OnSite: ats}).Export(context.Background(), "p1")
	require.NoError(t, err)
	require.Equal(t, ats.apps, b.OnSiteApplications)

	b, err = (&Service{Store: store}).Export(context.Background(), "p1")
	require.NoError(t, err)
	require.NotNil(t, b.OnSiteApplications, "always a list in the file")
	require.Empty(t, b.OnSiteApplications)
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
