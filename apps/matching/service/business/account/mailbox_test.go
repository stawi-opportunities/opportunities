package account

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/emailinsight"
)

type fakeMailboxData struct {
	export     *emailinsight.AccountExport
	deleteN    int64
	exportErr  error
	deleteErr  error
	deletedFor []string
}

func (f *fakeMailboxData) ExportForAccount(context.Context, string) (*emailinsight.AccountExport, error) {
	return f.export, f.exportErr
}

func (f *fakeMailboxData) DeleteProfileData(_ context.Context, profileID string) (int64, error) {
	if f.deleteErr != nil {
		return 0, f.deleteErr
	}
	f.deletedFor = append(f.deletedFor, profileID)
	return f.deleteN, nil
}

func TestDelete_CallsMailboxEraseAndFailsClosed(t *testing.T) {
	seeker := []domain.CandidateProfile{{BaseModel: domain.BaseModel{ID: "c1"}, ProfileID: "p1"}}
	t.Run("success records count", func(t *testing.T) {
		store := &fakeStore{rows: seeker}
		mb := &fakeMailboxData{deleteN: 2}
		out, err := (&Service{Store: store, OnSite: &fakeOnSite{}, Mailbox: mb}).Delete(context.Background(), "p1")
		require.NoError(t, err)
		require.Equal(t, []string{"p1"}, mb.deletedFor)
		require.Equal(t, int64(2), out.Removed["mailbox_connections"])
		require.True(t, store.erased)
	})
	t.Run("mailbox failure leaves local rows for retry", func(t *testing.T) {
		store := &fakeStore{rows: seeker}
		mb := &fakeMailboxData{deleteErr: errors.New("mailbox down")}
		_, err := (&Service{Store: store, OnSite: &fakeOnSite{}, Mailbox: mb}).Delete(context.Background(), "p1")
		require.ErrorIs(t, err, ErrMailboxUnavailable)
		require.False(t, store.erased)
	})
}

func TestExport_IncludesMailboxMetadataAndEmailSignals(t *testing.T) {
	store := &fakeStore{rows: []domain.CandidateProfile{{BaseModel: domain.BaseModel{ID: "c1"}, ProfileID: "p1"}}}
	mb := &fakeMailboxData{export: &emailinsight.AccountExport{
		Connections: []emailinsight.ConnectionView{{ID: "conn-1", Address: "a@example.com", Provider: "imap"}},
		Grants: []emailinsight.GrantView{{
			ID: "grant-1", ConnectionID: "conn-1", Consumer: "stawi-cv",
			Scopes: []string{"mailbox.messages.read"}, Status: "active",
		}},
	}}
	b, err := (&Service{Store: store, OnSite: &fakeOnSite{}, Mailbox: mb}).Export(context.Background(), "p1")
	require.NoError(t, err)
	require.NotNil(t, b.Mailbox)
	require.Len(t, b.Mailbox.Connections, 1)
	require.Len(t, b.Mailbox.Grants, 1)
	require.NotNil(t, b.EmailSignals)
}

func TestExport_FailsRatherThanOmitConnectedMailboxData(t *testing.T) {
	store := &fakeStore{rows: []domain.CandidateProfile{{BaseModel: domain.BaseModel{ID: "c1"}, ProfileID: "p1"}}}
	mb := &fakeMailboxData{exportErr: errors.New("mailbox down")}
	_, err := (&Service{Store: store, OnSite: &fakeOnSite{}, Mailbox: mb}).Export(context.Background(), "p1")
	require.ErrorContains(t, err, "account export: mailbox")
	require.ErrorContains(t, err, "mailbox down")
}
