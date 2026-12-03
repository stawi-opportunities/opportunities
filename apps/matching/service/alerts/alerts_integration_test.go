//go:build integration

package alerts_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/alerts"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

type captureNotify struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	mu  sync.Mutex
	got []*notificationv1.Notification
}

func (c *captureNotify) Send(_ context.Context, req *notificationv1.SendRequest, _ notificationv1connect.NotificationServiceSendServerStream) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got = append(c.got, req.GetData()...)
	return nil
}

func (c *captureNotify) take() []*notificationv1.Notification {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.got
	c.got = nil
	return out
}

func notifyClient(t *testing.T) (*captureNotify, notificationv1connect.NotificationServiceClient) {
	t.Helper()
	capture := &captureNotify{}
	srv := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(srv, capture)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, srv)
	hs := httptest.NewServer(mux)
	t.Cleanup(hs.Close)
	return capture, notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, hs.URL)))
}

func seed(t *testing.T, ctx context.Context, db *sql.DB, cand, subscription string, alertsOn bool, n int) alerts.Alert {
	t.Helper()
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, subscription, match_alerts) VALUES ($1, $1, $2, $3)`,
		cand, subscription, alertsOn)
	require.NoError(t, err)
	a := alerts.Alert{CandidateID: cand, BatchID: "batch-" + cand}
	for i := 1; i <= n; i++ {
		opp := fmt.Sprintf("%s-o%02d", cand, i)
		score := 0.99 - float64(i)*0.01
		_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status)
			VALUES ($1::text, $1::text, 'job', 'Title '||$1::text, 'https://x.test/'||$1::text, 'active')`, opp)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
			VALUES ('m-'||$2::text, $1, $2, 'new', $3)`, cand, opp, score)
		require.NoError(t, err)
		a.Matches = append(a.Matches, alerts.Match{CanonicalID: opp, Title: "Title " + opp, ApplyURL: "https://x.test/" + opp, Score: score})
	}
	return a
}

func matchesOf(t *testing.T, n *notificationv1.Notification) []map[string]any {
	t.Helper()
	raw, ok := n.GetPayload().AsMap()["matches"].([]any)
	require.True(t, ok, "matches variable")
	out := make([]map[string]any, 0, len(raw))
	for _, m := range raw {
		out = append(out, m.(map[string]any))
	}
	return out
}

// A paid candidate's match alert goes out at once with every match. An
// unpaid candidate's waits the free tier's alert delay in the outbox and
// then carries only the unlocked matches, without fit score or apply URL.
func TestDispatcher_DelaysUnpaidAlerts(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	capture, cli := notifyClient(t)
	limits := freetier.Default()
	require.Positive(t, limits.AlertDelayHours, "the shipped free tier delays alerts")
	d := &alerts.Dispatcher{
		Notify:     cli,
		SiteURL:    "https://site.test",
		UpgradeURL: "https://site.test/pricing/",
		FreeTier:   &freetier.Gate{Limits: limits, Tier: freetier.SQLTier{DB: db}, Shortlist: matching.NewStore(db)},
		DB:         func(context.Context, bool) *gorm.DB { return g },
		WantsAlerts: func(ctx context.Context, cand string) bool {
			var on bool
			return db.QueryRowContext(ctx, `SELECT match_alerts FROM candidate_profiles WHERE id = $1`, cand).Scan(&on) == nil && on
		},
	}

	paid := seed(t, ctx, db, "paid-1", "paid", true, 5)
	require.NoError(t, d.Send(ctx, paid))
	got := capture.take()
	require.Len(t, got, 1, "a paid alert is immediate")
	require.Equal(t, notify.DefaultTemplateMatchesReady, got[0].GetTemplate())
	require.NotContains(t, got[0].GetPayload().AsMap(), "teaser")
	ms := matchesOf(t, got[0])
	require.Len(t, ms, 5)
	require.Contains(t, ms[0], "score")
	require.Contains(t, ms[0], "apply_url")

	free := seed(t, ctx, db, "free-1", "free", true, 5)
	require.NoError(t, d.Send(ctx, free))
	require.NoError(t, d.Send(ctx, free), "a redelivered run enqueues once")
	require.Empty(t, capture.take(), "an unpaid alert is not sent at once")
	var rows int
	var dueIn float64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*), COALESCE(max(EXTRACT(EPOCH FROM next_attempt_at - now())), 0)
		FROM match_alert_outbox WHERE candidate_id = 'free-1' AND status = 'pending'`).Scan(&rows, &dueIn))
	require.Equal(t, 1, rows)
	require.InDelta(t, limits.AlertDelay().Seconds(), dueIn, 60)

	n, err := d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, n, "nothing is due before the delay")
	require.Empty(t, capture.take())

	// Fixture: the delay has passed.
	_, err = db.ExecContext(ctx, `UPDATE match_alert_outbox SET next_attempt_at = now() - interval '1 second'`)
	require.NoError(t, err)
	n, err = d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got = capture.take()
	require.Len(t, got, 1)
	require.Equal(t, notify.DefaultTemplateMatchesFree, got[0].GetTemplate())
	vars := got[0].GetPayload().AsMap()
	require.EqualValues(t, 5, vars["count"])
	require.EqualValues(t, 2, vars["locked_count"])
	require.Equal(t, "2 new jobs match your CV. See them all", vars["teaser"], "the locked part is a teaser")
	require.Equal(t, "https://site.test/pricing/", vars["upgrade_url"])
	ms = matchesOf(t, got[0])
	require.Len(t, ms, limits.VisibleMatches, "only the unlocked matches")
	for i, m := range ms {
		require.Equal(t, fmt.Sprintf("free-1-o%02d", i+1), m["canonical_id"])
		require.NotContains(t, m, "score")
		require.NotContains(t, m, "apply_url")
	}
	require.NotContains(t, fmt.Sprint(vars), "free-1-o04")
	require.NotContains(t, fmt.Sprint(vars), "free-1-o05")
	require.NotEmpty(t, got[0].GetId(), "a delayed alert carries its outbox id, so a retry is stored once")

	n, err = d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, n, "a delivered alert is not sent again")

	// An alert whose matches are all locked becomes a pure teaser after the
	// delay: a count and the upgrade link, nothing of the jobs.
	lockedOnly := alerts.Alert{CandidateID: "free-1", BatchID: "batch-locked", Matches: []alerts.Match{free.Matches[3], free.Matches[4]}}
	require.NoError(t, d.Send(ctx, lockedOnly))
	require.Empty(t, capture.take(), "a teaser waits the delay too")
	_, err = db.ExecContext(ctx, `UPDATE match_alert_outbox SET next_attempt_at = now() - interval '1 second' WHERE dedupe_key = 'free-1|batch-locked'`)
	require.NoError(t, err)
	n, err = d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got = capture.take()
	require.Len(t, got, 1)
	require.Equal(t, notify.DefaultTemplateMatchesFree, got[0].GetTemplate())
	vars = got[0].GetPayload().AsMap()
	require.Equal(t, "2 new jobs match your CV. See them all", vars["teaser"])
	require.Equal(t, "https://site.test/pricing/", vars["upgrade_url"])
	require.EqualValues(t, 2, vars["locked_count"])
	require.Empty(t, matchesOf(t, got[0]))
	for _, leak := range []string{"free-1-o04", "free-1-o05", "Title", "0.9", "x.test"} {
		require.NotContains(t, fmt.Sprint(vars), leak, "the teaser carries nothing of a locked job")
	}

	// One locked match reads in the singular; a large batch is capped at
	// the locked preview.
	one := alerts.Alert{CandidateID: "free-1", BatchID: "batch-one", Matches: []alerts.Match{free.Matches[4]}}
	many := alerts.Alert{CandidateID: "free-1", BatchID: "batch-many"}
	for i := 0; i < 20; i++ {
		many.Matches = append(many.Matches, alerts.Match{CanonicalID: fmt.Sprintf("elsewhere-%d", i), Title: "T", Score: 0.9})
	}
	require.NoError(t, d.Send(ctx, one))
	require.NoError(t, d.Send(ctx, many))
	_, err = db.ExecContext(ctx, `UPDATE match_alert_outbox SET next_attempt_at = now() - interval '1 second' WHERE status = 'pending'`)
	require.NoError(t, err)
	_, err = d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	teasers := map[string]bool{}
	for _, msg := range capture.take() {
		teasers[fmt.Sprint(msg.GetPayload().AsMap()["teaser"])] = true
	}
	require.Equal(t, map[string]bool{
		"1 new job matches your CV. See it":                                          true,
		fmt.Sprintf("%d new jobs match your CV. See them all", limits.LockedPreview): true,
	}, teasers)

	// Alerts turned off while one waited: it is dropped, not sent.
	quiet := seed(t, ctx, db, "free-2", "free", true, 2)
	require.NoError(t, d.Send(ctx, quiet))
	_, err = db.ExecContext(ctx, `UPDATE candidate_profiles SET match_alerts = false WHERE id = 'free-2'`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `UPDATE match_alert_outbox SET next_attempt_at = now() - interval '1 second' WHERE candidate_id = 'free-2'`)
	require.NoError(t, err)
	n, err = d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Empty(t, capture.take())
	var status string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT status FROM match_alert_outbox WHERE candidate_id = 'free-2'`).Scan(&status))
	require.Equal(t, "sent", status, "settled without a send")
}

// A delayed first-match alert (the empty shortlist's promise) is delivered to
// a candidate without every-match alerts, and dropped once they turn email
// off while it waits.
func TestDispatcher_FirstMatchAlertRechecksEmailNotAlerts(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	capture, cli := notifyClient(t)
	emailOn := map[string]bool{"first-1": true, "first-2": true}
	d := &alerts.Dispatcher{
		Notify:          cli,
		SiteURL:         "https://site.test",
		FreeTier:        &freetier.Gate{Limits: freetier.Default(), Tier: freetier.SQLTier{DB: db}, Shortlist: matching.NewStore(db)},
		DB:              func(context.Context, bool) *gorm.DB { return g },
		WantsAlerts:     func(context.Context, string) bool { return false },
		WantsFirstMatch: func(_ context.Context, cand string) bool { return emailOn[cand] },
	}
	for _, cand := range []string{"first-1", "first-2"} {
		a := seed(t, ctx, db, cand, "free", false, 1)
		a.FirstMatch = true
		require.NoError(t, d.Send(ctx, a))
	}
	emailOn["first-2"] = false
	_, err = db.ExecContext(ctx, `UPDATE match_alert_outbox SET next_attempt_at = now() - interval '1 second'`)
	require.NoError(t, err)
	n, err := d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got := capture.take()
	require.Len(t, got, 1)
	require.Equal(t, "first-1", got[0].GetPayload().AsMap()["candidate_id"])
}

// A listing the candidate marked "not for me" never reaches an alert, and an
// alert with nothing else in it is not sent. Votes are read through the RLS
// store, as in production.
func TestDispatcher_LeavesOutNotForMe(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	capture, cli := notifyClient(t)
	limits := freetier.Default()
	limits.AlertDelayHours = 0
	fs := matching.NewFeedbackStore(db)
	d := &alerts.Dispatcher{
		Notify:   cli,
		SiteURL:  "https://site.test",
		FreeTier: &freetier.Gate{Limits: limits, Tier: freetier.SQLTier{DB: db}, Shortlist: matching.NewStore(db)},
		Hidden:   fs.HiddenOpportunityIDs,
	}
	a := seed(t, ctx, db, "paid-nfm", "paid", true, 3)
	_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "paid-nfm", OpportunityID: "paid-nfm-o01", Vote: matching.VoteNotForMe})
	require.NoError(t, err)
	require.NoError(t, d.Send(ctx, a))
	got := capture.take()
	require.Len(t, got, 1)
	ms := matchesOf(t, got[0])
	require.Len(t, ms, 2)
	for _, m := range ms {
		require.NotEqual(t, "paid-nfm-o01", m["canonical_id"])
	}

	only := alerts.Alert{CandidateID: "paid-nfm", BatchID: "b2", Matches: a.Matches[:1]}
	require.NoError(t, d.Send(ctx, only))
	require.Empty(t, capture.take(), "an alert holding only hidden listings is not sent")
}

// A failed vote lookup sends nothing (fail closed; the caller retries or
// the digest covers it), and a first-match alert dropped because every
// listing in it was rejected gives the promise back.
func TestDispatcher_NotForMeFailsClosedAndKeepsTheFirstMatchPromise(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	capture, cli := notifyClient(t)
	limits := freetier.Default()
	limits.AlertDelayHours = 0
	var restored []string
	hiddenErr := error(nil)
	fs := matching.NewFeedbackStore(db)
	d := &alerts.Dispatcher{
		Notify:   cli,
		SiteURL:  "https://site.test",
		FreeTier: &freetier.Gate{Limits: limits, Tier: freetier.SQLTier{DB: db}, Shortlist: matching.NewStore(db)},
		Hidden: func(ctx context.Context, cand string) (map[string]struct{}, error) {
			if hiddenErr != nil {
				return nil, hiddenErr
			}
			return fs.HiddenOpportunityIDs(ctx, cand)
		},
		RestoreFirstMatch: func(_ context.Context, cand string) error {
			restored = append(restored, cand)
			return nil
		},
	}
	a := seed(t, ctx, db, "fm-1", "paid", false, 1)
	a.FirstMatch = true

	hiddenErr = fmt.Errorf("db down")
	require.Error(t, d.Send(ctx, a), "a failed lookup is an error, not a send")
	require.Empty(t, capture.take())
	require.Empty(t, restored)

	hiddenErr = nil
	_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "fm-1", OpportunityID: "fm-1-o01", Vote: matching.VoteNotForMe})
	require.NoError(t, err)
	require.NoError(t, d.Send(ctx, a))
	require.Empty(t, capture.take(), "nothing left to send")
	require.Equal(t, []string{"fm-1"}, restored, "the first-match promise is given back")

	plain := alerts.Alert{CandidateID: "fm-1", BatchID: "b", Matches: a.Matches}
	require.NoError(t, d.Send(ctx, plain))
	require.Equal(t, []string{"fm-1"}, restored, "only a first-match alert restores the promise")
}

type whatsAppCounts struct {
	mu  sync.Mutex
	got map[string]int
}

func (w *whatsAppCounts) Add(_ context.Context, candidateID, profileID string, count int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.got == nil {
		w.got = map[string]int{}
	}
	w.got[candidateID+"|"+profileID] += count
	return nil
}

// A delivered alert also counts into the seeker's daily WhatsApp alert:
// what the alert revealed (the free tier's unlocked matches plus the
// locked preview), only once it was delivered.
func TestDispatcher_CountsDeliveredAlertsIntoWhatsApp(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	_, cli := notifyClient(t)
	wa := &whatsAppCounts{}
	limits := freetier.Default()
	d := &alerts.Dispatcher{
		Notify:   cli,
		SiteURL:  "https://site.test",
		FreeTier: &freetier.Gate{Limits: limits, Tier: freetier.SQLTier{DB: db}, Shortlist: matching.NewStore(db)},
		DB:       func(context.Context, bool) *gorm.DB { return g },
		WhatsApp: wa,
	}
	paid := seed(t, ctx, db, "wa-paid", "paid", true, 4)
	require.NoError(t, d.Send(ctx, paid))
	require.Equal(t, map[string]int{"wa-paid|wa-paid": 4}, wa.got)

	free := seed(t, ctx, db, "wa-free", "free", true, 5)
	require.NoError(t, d.Send(ctx, free))
	require.NotContains(t, wa.got, "wa-free|wa-free", "nothing before the free-tier delay")
	_, err = db.ExecContext(ctx, `UPDATE match_alert_outbox SET next_attempt_at = now() - interval '1 second'`)
	require.NoError(t, err)
	_, err = d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, limits.VisibleMatches+min(5-limits.VisibleMatches, limits.LockedPreview), wa.got["wa-free|wa-free"])
}
