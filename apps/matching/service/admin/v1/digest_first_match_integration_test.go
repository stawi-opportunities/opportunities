//go:build integration

package v1

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type failingNotificationService struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
}

func (failingNotificationService) Send(context.Context, *notificationv1.SendRequest, notificationv1connect.NotificationServiceSendServerStream) error {
	return errors.New("notification service down")
}

// A digest that went out with a match on the seeker's shortlist keeps the
// empty state's promise: no first-match email is owed after it. A digest
// whose send failed leaves the promise in place.
func TestMatchesDigest_SettlesTheFirstMatchPromiseOnlyAfterASend(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler notificationv1connect.NotificationServiceHandler
		owed    bool
	}{
		{"sent", &captureNotificationService{}, false},
		{"send failed", failingNotificationService{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			db := testhelpers.PostgresContainer(t, ctx)
			_, svc := newAdminSvc(t)
			const cand = "cnd_settle"
			_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id) VALUES ($1, $1)`, cand)
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status)
				VALUES ('o_settle', 'o-settle', 'job', 'Nurse', 'https://x.test/o', 'active')`)
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
				VALUES ('m_settle', $1, 'o_settle', 'new', 0.95)`, cand)
			require.NoError(t, err)
			require.NoError(t, candidatestore.MarkFirstMatchOwed(ctx, db, cand, 0))

			srv := connect.NewServer()
			notificationv1connect.RegisterNotificationServiceHandler(srv, tc.handler)
			mux := http.NewServeMux()
			connecthttp.Mount(mux, srv)
			hs := httptest.NewServer(mux)
			t.Cleanup(hs.Close)
			cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, hs.URL)))

			handler := MatchesWeeklyDigestHandler(MatchesWeeklyDigestDeps{
				Svc:    svc,
				Active: &fakeActiveLister{members: []DigestAudienceMember{entitled(cand)}},
				Index:  &fakeIndexReader{byID: map[string]*matching.CandidateIndex{cand: embedIdx(cand)}},
				Store:  matching.NewStore(db),
				Unseen: &fakeUnseenSource{top: []matching.DigestMatch{
					{MatchID: "m_settle", OpportunityID: "o_settle", Score: 0.95, Title: "Nurse"},
				}},
				SeekerDB:        db,
				DefaultMinScore: 0.70,
				NotificationCli: cli,
				Templates:       notify.Templates{},
				DefaultCadence:  "weekly",
				WeeklyWeekday:   time.Monday,
				Location:        time.UTC,
				PublicSiteURL:   "https://example.com",
			})
			rec := httptest.NewRecorder()
			handler(rec, httptest.NewRequest(http.MethodPost, "/_admin/matches/weekly_digest", nil))
			require.Equal(t, http.StatusOK, rec.Code, "body=%s", rec.Body.String())

			var at sql.NullTime
			require.NoError(t, db.QueryRowContext(ctx, `SELECT first_match_owed_at FROM candidate_profiles WHERE id=$1`, cand).Scan(&at))
			require.Equal(t, tc.owed, at.Valid)
		})
	}
}
