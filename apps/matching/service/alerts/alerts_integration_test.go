//go:build integration

package alerts_test

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"text/template"
	"time"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/alerts"
	"github.com/stawi-opportunities/opportunities/pkg/billing/billingtest"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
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
	// alertsOn is the seeker's choice in Settings (on or off).
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, subscription, match_alerts, match_alerts_chosen_at)
		VALUES ($1, $1, $2, $3, now())`, cand, subscription, alertsOn)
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

func renderStrict(t *testing.T, name, body string, vars map[string]any) string {
	t.Helper()
	tpl, err := template.New(name).Option("missingkey=error").Parse(body)
	require.NoError(t, err, name)
	var b strings.Builder
	require.NoError(t, tpl.Execute(&b, vars), name)
	return b.String()
}

// renderAll renders every part of the catalog template the notification
// names with its payload under missingkey=error (every variable a template
// reads is sent) and returns the parts.
func renderAll(t *testing.T, n *notificationv1.Notification) map[string]string {
	t.Helper()
	for _, def := range notify.Catalog(notify.Templates{}) {
		if def.Name != n.GetTemplate() {
			continue
		}
		out := map[string]string{}
		for part, body := range def.Data {
			out[part] = renderStrict(t, def.Name+"/"+part, body, n.GetPayload().AsMap())
		}
		return out
	}
	t.Fatalf("template %s is not in the catalog", n.GetTemplate())
	return nil
}

func newDispatcher(t *testing.T, db *sql.DB, limits freetier.Limits) (*captureNotify, *alerts.Dispatcher) {
	t.Helper()
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	capture, cli := notifyClient(t)
	store := matching.NewStore(db)
	return capture, &alerts.Dispatcher{
		Notify:   cli,
		SiteURL:  "https://site.test",
		MinScore: 0.85,
		Claims:   store,
		FreeTier: &freetier.Gate{Limits: limits, Tier: freetier.SQLTier{DB: db}, Shortlist: store},
		DB:       func(context.Context, bool) *gorm.DB { return g },
		Country:  func(context.Context, string) string { return "KE" },
		Markets:  billingtest.Markets(),
		WantsAlerts: func(ctx context.Context, cand string) bool {
			on, err := candidatestore.WantsMatchAlerts(ctx, db, cand)
			return err == nil && on
		},
	}
}

func dueNow(t *testing.T, ctx context.Context, db *sql.DB) {
	t.Helper()
	_, err := db.ExecContext(ctx, `UPDATE match_alert_outbox SET next_attempt_at = now() - interval '1 second' WHERE status = 'pending'`)
	require.NoError(t, err)
}

// releasePending simulates the candidate progressing, releasing or finishing
// the offered job: the single pending recommendation slot is cleared.
func releasePending(t *testing.T, ctx context.Context, db *sql.DB, cand string) {
	t.Helper()
	_, err := db.ExecContext(ctx, `UPDATE candidate_recommendations
		SET status = 'released', release_reason = 'test', responded_at = now(), updated_at = now()
		WHERE candidate_id = $1 AND status = 'pending'`, cand)
	require.NoError(t, err)
}

// A paid alert names one job at or above the alert floor, best first, with
// the fit score and the apply link. A match already alerted is never named
// again, and an alert with nothing qualifying is not sent.
func TestDispatcher_PaidAlertNamesOneStrongMatch(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	capture, d := newDispatcher(t, db, freetier.Default())

	paid := seed(t, ctx, db, "paid-1", "paid", true, 3) // 0.98, 0.97, 0.96
	_, err := db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status)
		VALUES ('weak-1', 'weak-1', 'job', 'Weak', 'https://x.test/weak-1', 'active')`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
		VALUES ('m-weak-1', 'paid-1', 'weak-1', 'new', 0.80)`)
	require.NoError(t, err)
	weakMatch := alerts.Match{CanonicalID: "weak-1", Title: "Weak", ApplyURL: "https://x.test/weak-1", Score: 0.80}

	// Out of order, with a weak one: the alert names only the best job.
	shuffled := alerts.Alert{CandidateID: "paid-1", BatchID: "b1",
		Matches: []alerts.Match{weakMatch, paid.Matches[2], paid.Matches[0], paid.Matches[1]}}
	require.NoError(t, d.Send(ctx, shuffled))
	got := capture.take()
	require.Len(t, got, 1, "a paid alert is immediate")
	require.Equal(t, notify.DefaultTemplateMatchesReady, got[0].GetTemplate())
	require.Empty(t, got[0].GetType(), "no channel: service-notification picks it from the profile's contact")
	vars := got[0].GetPayload().AsMap()
	require.EqualValues(t, 1, vars["count"], "one job per notification")
	require.EqualValues(t, false, vars["several"])
	ms := matchesOf(t, got[0])
	require.Len(t, ms, 1)
	require.Equal(t, "paid-1-o01", ms[0]["canonical_id"])
	require.EqualValues(t, 98, ms[0]["fit_pct"])
	require.Equal(t, "https://x.test/paid-1-o01", ms[0]["apply_url"])
	parts := renderAll(t, got[0])
	require.Contains(t, parts["html"], "98% fit")
	require.Contains(t, parts["html"], "https://x.test/paid-1-o01")
	require.NotContains(t, parts["html"], "Weak")

	// The candidate decides (progress/release) before the next offer; the
	// same alert again names the next unalerted strong match, once.
	releasePending(t, ctx, db, "paid-1")
	again := shuffled
	again.BatchID = "b2"
	require.NoError(t, d.Send(ctx, again))
	got = capture.take()
	require.Len(t, got, 1)
	ms = matchesOf(t, got[0])
	require.Len(t, ms, 1)
	require.Equal(t, "paid-1-o02", ms[0]["canonical_id"])

	releasePending(t, ctx, db, "paid-1")
	// Only a weak match left to name: nothing is sent.
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "paid-1", BatchID: "b3", Matches: []alerts.Match{weakMatch}}))
	require.Empty(t, capture.take(), "a weak alert is worse than none")

	// The last strong one goes out alone.
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "paid-1", BatchID: "b4", Matches: paid.Matches}))
	got = capture.take()
	require.Len(t, got, 1)
	require.Len(t, matchesOf(t, got[0]), 1)
	releasePending(t, ctx, db, "paid-1")
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "paid-1", BatchID: "b5", Matches: paid.Matches}))
	require.Empty(t, capture.take(), "every strong match was alerted")

	// No receipts store: nothing is sent (nothing could stop a repeat).
	claims := d.Claims
	d.Claims = nil
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "paid-1", BatchID: "nil-claims", Matches: paid.Matches}))
	require.Empty(t, capture.take())
	d.Claims = claims

	// Every-match alerts off: no alert (a first-match alert still goes out).
	quiet := seed(t, ctx, db, "paid-2", "paid", false, 1)
	require.NoError(t, d.Send(ctx, quiet))
	require.Empty(t, capture.take())
	quiet.FirstMatch = true
	quiet.BatchID = "first"
	require.NoError(t, d.Send(ctx, quiet))
	require.Len(t, capture.take(), 1)
}

// A free (unsubscribed) candidate gets nothing at once. After the free-tier
// delay they get one teaser: their best strong match found by then, without
// the fit score or apply link, how many more strong matches they have, that
// subscribers got it straight away, the local Starter price and a one-tap
// subscribe link into checkout. One teaser per delay window; none when no
// match is strong enough.
func TestDispatcher_FreeTeaser(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	limits := freetier.Default()
	require.Positive(t, limits.AlertDelayHours, "the shipped free tier delays alerts")
	capture, d := newDispatcher(t, db, limits)

	free := seed(t, ctx, db, "free-1", "free", false, 5) // 0.98 .. 0.94, alerts off: the teaser needs no opt-in
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "free-1", BatchID: "b1", Matches: free.Matches[2:3]}))
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "free-1", BatchID: "b2", Matches: free.Matches[3:]}))
	require.Empty(t, capture.take(), "nothing is sent to a free candidate at once")
	var rows int
	var dueIn float64
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*), COALESCE(max(EXTRACT(EPOCH FROM next_attempt_at - now())), 0)
		FROM match_alert_outbox WHERE candidate_id = 'free-1' AND status = 'pending'`).Scan(&rows, &dueIn))
	require.Equal(t, 1, rows, "one teaser per delay window")
	require.InDelta(t, limits.AlertDelay().Seconds(), dueIn, 60)

	n, err := d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, n, "nothing is due before the delay")

	dueNow(t, ctx, db)
	n, err = d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got := capture.take()
	require.Len(t, got, 1)
	require.Equal(t, notify.DefaultTemplateMatchesFree, got[0].GetTemplate())
	require.NotEmpty(t, got[0].GetId(), "a delayed alert carries its outbox id, so a retry is stored once")
	vars := got[0].GetPayload().AsMap()
	ms := matchesOf(t, got[0])
	require.Len(t, ms, 1, "one match")
	require.Equal(t, "free-1-o01", ms[0]["canonical_id"], "the best strong match, whatever the trigger named")
	require.NotContains(t, ms[0], "score")
	require.NotContains(t, ms[0], "apply_url")
	require.NotContains(t, fmt.Sprint(vars), "x.test", "no apply link")
	require.EqualValues(t, 1, vars["count"])
	require.EqualValues(t, 4, vars["more_count"])
	require.Equal(t, "US$11 (KES 1,433 today)", vars["price"])
	require.Equal(t, "2 days", vars["delay_text"])
	require.Equal(t, "https://site.test/dashboard/?renew=starter#billing", vars["subscribe_url"])
	require.Equal(t, "https://site.test/jobs/free-1-o01/", vars["job_url"])
	parts := renderAll(t, got[0])
	for _, part := range []string{"html", "text"} {
		require.Contains(t, parts[part], "Title free-1-o01", part)
		require.Contains(t, parts[part], "2 days ago", part)
		require.Contains(t, parts[part], "4 more strong matches", part)
		require.Contains(t, parts[part], "US$11 (KES 1,433 today)", part)
		require.Contains(t, parts[part], "https://site.test/dashboard/?renew=starter#billing", part)
	}
	require.Contains(t, parts["whatsapp"], "Title free-1-o01")
	require.Contains(t, parts["whatsapp"], "US$11 (KES 1,433 today)")

	// The candidate decides before the next window; the next teaser names the
	// next best and a match is never named twice.
	releasePending(t, ctx, db, "free-1")
	_, err = db.ExecContext(ctx, `UPDATE match_alert_outbox SET created_at = now() - interval '3 days' WHERE candidate_id = 'free-1'`)
	require.NoError(t, err)
	d.Now = func() time.Time { return time.Now().Add(3 * 24 * time.Hour) }
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "free-1", BatchID: "b3", Matches: free.Matches[:1]}))
	dueNow(t, ctx, db)
	_, err = d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	got = capture.take()
	require.Len(t, got, 1)
	require.Equal(t, "free-1-o02", matchesOf(t, got[0])[0]["canonical_id"])
	require.EqualValues(t, 3, got[0].GetPayload().AsMap()["more_count"])

	// A free candidate whose matches are all weak gets no teaser.
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, subscription) VALUES ('free-weak', 'free-weak', 'free')`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status)
		VALUES ('fw-1', 'fw-1', 'job', 'Weak', 'https://x.test/fw-1', 'active')`)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
		VALUES ('m-fw-1', 'free-weak', 'fw-1', 'new', 0.80)`)
	require.NoError(t, err)
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "free-weak", BatchID: "b", Matches: []alerts.Match{{CanonicalID: "fw-1", Score: 0.80}}}))
	dueNow(t, ctx, db)
	_, err = d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Empty(t, capture.take())

	// No email: nothing is queued.
	off := seed(t, ctx, db, "free-3", "free", false, 2)
	d.WantsTeaser = func(_ context.Context, cand string) bool { return cand != "free-3" }
	require.NoError(t, d.Send(ctx, off))
	var queued int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM match_alert_outbox WHERE candidate_id = 'free-3'`).Scan(&queued))
	require.Zero(t, queued)

	// Turned email off while the teaser waited: dropped, not sent.
	quiet := seed(t, ctx, db, "free-2", "free", false, 2)
	require.NoError(t, d.Send(ctx, quiet))
	d.WantsTeaser = func(_ context.Context, cand string) bool { return cand != "free-2" }
	dueNow(t, ctx, db)
	n, err = d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Empty(t, capture.take())
	var status string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT status FROM match_alert_outbox WHERE candidate_id = 'free-2'`).Scan(&status))
	require.Equal(t, "sent", status, "settled without a send")
}

// A free candidate's delayed first-match alert (the empty shortlist's
// promise) is a teaser: delivered without every-match alerts on, and dropped
// once they turn email off while it waits.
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
		Claims:          matching.NewStore(db),
		DB:              func(context.Context, bool) *gorm.DB { return g },
		WantsAlerts:     func(context.Context, string) bool { return false },
		WantsFirstMatch: func(_ context.Context, cand string) bool { return emailOn[cand] },
		WantsTeaser:     func(_ context.Context, cand string) bool { return emailOn[cand] },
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
		Claims:   matching.NewStore(db),
		Hidden:   fs.HiddenOpportunityIDs,
	}
	a := seed(t, ctx, db, "paid-nfm", "paid", true, 3)
	_, err := fs.Put(ctx, matching.FeedbackInput{CandidateID: "paid-nfm", OpportunityID: "paid-nfm-o01", Vote: matching.VoteNotForMe})
	require.NoError(t, err)
	require.NoError(t, d.Send(ctx, a))
	got := capture.take()
	require.Len(t, got, 1)
	ms := matchesOf(t, got[0])
	require.Len(t, ms, 1, "one job per notification, and never the hidden one")
	require.NotEqual(t, "paid-nfm-o01", ms[0]["canonical_id"])

	releasePending(t, ctx, db, "paid-nfm")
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
		Claims:   matching.NewStore(db),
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

// Discovery policy: one pending recommendation at a time; active jobs at the
// candidate's limit block new offers; raising the limit unblocks; lowering it
// never removes active jobs and pauses offers until a slot frees.
func TestDispatcher_PendingAndActiveJobLimitGateDiscovery(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	capture, d := newDispatcher(t, db, freetier.Default())
	limits := freetier.Default()
	limits.AlertDelayHours = 0
	d.FreeTier.Limits = limits

	a := seed(t, ctx, db, "gate-1", "paid", true, 3) // o01 0.98, o02 0.97, o03 0.96

	// First offer goes out and occupies the single pending recommendation slot.
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "gate-1", BatchID: "b1", Matches: a.Matches[:1]}))
	require.Len(t, capture.take(), 1)
	var pendingOpp string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT opportunity_id FROM candidate_recommendations
		WHERE candidate_id='gate-1' AND status='pending'`).Scan(&pendingOpp))
	require.Equal(t, "gate-1-o01", pendingOpp)

	// While pending, a second qualifying match does not alert or queue anything.
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "gate-1", BatchID: "b2", Matches: a.Matches[1:2]}))
	require.Empty(t, capture.take(), "no second alert while a recommendation is pending")
	var outbox int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM match_alert_outbox WHERE candidate_id='gate-1'`).Scan(&outbox))
	require.Zero(t, outbox, "no second alert queued while a recommendation is pending")
	var pendingN int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM candidate_recommendations WHERE candidate_id='gate-1' AND status='pending'`).Scan(&pendingN))
	require.Equal(t, 1, pendingN)

	// Candidate saves the offered job: progress clears pending and fills the
	// default 1 active-job slot.
	_, err := db.ExecContext(ctx, `INSERT INTO candidate_saved_jobs (candidate_id, opportunity_id) VALUES ('gate-1', 'gate-1-o01')`)
	require.NoError(t, err)
	require.NoError(t, d.Claims.(*matching.Store).ReleasePendingForOpportunity(ctx, "gate-1", "gate-1-o01", matching.RecommendationProgressed, "saved"))

	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "gate-1", BatchID: "b3", Matches: a.Matches[1:2]}))
	require.Empty(t, capture.take(), "no offer when active jobs fill the limit")

	// Raising the limit takes effect immediately and unblocks the next offer.
	require.NoError(t, d.Claims.(*matching.Store).SetActiveJobLimit(ctx, "gate-1", 2))
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "gate-1", BatchID: "b4", Matches: a.Matches[1:2]}))
	got := capture.take()
	require.Len(t, got, 1)
	require.Equal(t, "gate-1-o02", matchesOf(t, got[0])[0]["canonical_id"])

	// Save the second job too (2 active), then lower the limit to 1: existing
	// active jobs stay and new offers pause.
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_saved_jobs (candidate_id, opportunity_id) VALUES ('gate-1', 'gate-1-o02')`)
	require.NoError(t, err)
	require.NoError(t, d.Claims.(*matching.Store).ReleasePendingForOpportunity(ctx, "gate-1", "gate-1-o02", matching.RecommendationProgressed, "saved"))
	require.NoError(t, d.Claims.(*matching.Store).SetActiveJobLimit(ctx, "gate-1", 1))
	var savedN int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM candidate_saved_jobs WHERE candidate_id='gate-1'`).Scan(&savedN))
	require.Equal(t, 2, savedN, "lowering the limit never deletes active jobs")
	active, err := d.Claims.(*matching.Store).ActiveJobsCount(ctx, "gate-1")
	require.NoError(t, err)
	require.Equal(t, 2, active)
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "gate-1", BatchID: "b5", Matches: a.Matches[2:3]}))
	require.Empty(t, capture.take(), "lowering the limit pauses offers")

	// Freeing both slots (archiving saved jobs) allows the next offer.
	_, err = db.ExecContext(ctx, `DELETE FROM candidate_saved_jobs WHERE candidate_id='gate-1'`)
	require.NoError(t, err)
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "gate-1", BatchID: "b6", Matches: a.Matches[2:3]}))
	got = capture.take()
	require.Len(t, got, 1)
	require.Equal(t, "gate-1-o03", matchesOf(t, got[0])[0]["canonical_id"])
}

// A free candidate's delayed teaser also reserves the pending slot at queue
// time: no second alert is queued or delivered while one is pending or while
// active jobs fill the limit; raising the limit lets the next teaser queue.
func TestDispatcher_FreeTeaserPendingAndLimitGating(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	limits := freetier.Default()
	require.Positive(t, limits.AlertDelayHours)
	capture, d := newDispatcher(t, db, limits)

	free := seed(t, ctx, db, "gate-free", "free", false, 3)
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "gate-free", BatchID: "b1", Matches: free.Matches[:2]}))
	var outbox int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM match_alert_outbox WHERE candidate_id='gate-free' AND status='pending'`).Scan(&outbox))
	require.Equal(t, 1, outbox)
	// A second alert while the teaser is queued does not add another row.
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "gate-free", BatchID: "b2", Matches: free.Matches[1:2]}))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM match_alert_outbox WHERE candidate_id='gate-free'`).Scan(&outbox))
	require.Equal(t, 1, outbox, "one queued alert while a recommendation is pending")

	dueNow(t, ctx, db)
	n, err := d.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.Len(t, capture.take(), 1)
	var pendingOpp string
	require.NoError(t, db.QueryRowContext(ctx, `SELECT opportunity_id FROM candidate_recommendations
		WHERE candidate_id='gate-free' AND status='pending'`).Scan(&pendingOpp))
	require.Equal(t, "gate-free-o01", pendingOpp)

	// Ignored pending: nothing else queues.
	_, err = db.ExecContext(ctx, `UPDATE match_alert_outbox SET created_at = now() - interval '3 days' WHERE candidate_id='gate-free'`)
	require.NoError(t, err)
	d.Now = func() time.Time { return time.Now().Add(3 * 24 * time.Hour) }
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "gate-free", BatchID: "b3", Matches: free.Matches[1:2]}))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM match_alert_outbox WHERE candidate_id='gate-free'`).Scan(&outbox))
	require.Equal(t, 1, outbox, "ignored pending offer never queues another")

	// Release pending but fill an active slot at the default limit: still blocked.
	releasePending(t, ctx, db, "gate-free")
	_, err = db.ExecContext(ctx, `INSERT INTO candidate_saved_jobs (candidate_id, opportunity_id) VALUES ('gate-free', 'gate-free-o02')`)
	require.NoError(t, err)
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "gate-free", BatchID: "b4", Matches: free.Matches[1:2]}))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM match_alert_outbox WHERE candidate_id='gate-free'`).Scan(&outbox))
	require.Equal(t, 1, outbox, "active limit blocks queuing")

	// Raising the limit lets the next teaser queue.
	require.NoError(t, d.Claims.(*matching.Store).SetActiveJobLimit(ctx, "gate-free", 2))
	require.NoError(t, d.Send(ctx, alerts.Alert{CandidateID: "gate-free", BatchID: "b5", Matches: free.Matches[1:2]}))
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM match_alert_outbox WHERE candidate_id='gate-free'`).Scan(&outbox))
	require.Equal(t, 2, outbox)
}
