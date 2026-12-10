//go:build integration

package v1

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/alerts"
	"github.com/stawi-opportunities/opportunities/pkg/candidatestore"
	eventsv1 "github.com/stawi-opportunities/opportunities/pkg/events/v1"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func axis(i int) []float32 {
	v := make([]float32, 1024)
	v[i] = 1
	return v
}

func vecLit(v []float32) string {
	b := []byte{'['}
	for i, f := range v {
		if i > 0 {
			b = append(b, ',')
		}
		b = append(b, fmt.Sprintf("%g", f)...)
	}
	return string(append(b, ']'))
}

type firstMatchEnv struct {
	ctx      context.Context
	db       *sql.DB
	index    *matching.IndexStore
	consumer *OpportunityFanOutConsumer
	notify   *captureNotify
	listing  int
}

type captureNotify struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	mu   sync.Mutex
	fail bool
	got  []*notificationv1.Notification
}

func (c *captureNotify) Send(_ context.Context, req *notificationv1.SendRequest, _ notificationv1connect.NotificationServiceSendServerStream) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail {
		return errors.New("notification service down")
	}
	c.got = append(c.got, req.GetData()...)
	return nil
}

func newFirstMatchEnv(t *testing.T) *firstMatchEnv {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	capture := &captureNotify{}
	srv := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(srv, capture)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, srv)
	hs := httptest.NewServer(mux)
	t.Cleanup(hs.Close)
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, hs.URL)))
	store := matching.NewStore(db)
	gate := &freetier.Gate{Limits: freetier.Default(), Tier: freetier.SQLTier{DB: db}, Shortlist: store, MinScore: 0.70}
	return &firstMatchEnv{ctx: ctx, db: db, index: matching.NewIndexStore(db), notify: capture,
		consumer: NewOpportunityFanOutConsumer(OpportunityFanOutConsumerDeps{
			KNN: matching.NewKNN(db), Store: store, EventLog: matching.NewEventLog(db), DB: db, DefaultMinScore: 0.70,
			Alerts: &alerts.Dispatcher{Notify: cli, FreeTier: gate, Claims: store, DB: func(context.Context, bool) *gorm.DB { return g },
				WantsAlerts: func(ctx context.Context, cand string) bool {
					on, err := candidatestore.WantsMatchAlerts(ctx, db, cand)
					return err == nil && on
				},
				WantsTeaser: func(ctx context.Context, cand string) bool {
					ok, err := candidatestore.AcceptsEmail(ctx, db, cand)
					return err == nil && ok
				}},
		})}
}

func (e *firstMatchEnv) seed(t *testing.T, cand, subscription, digest string, emb []float32) {
	t.Helper()
	_, err := e.db.ExecContext(e.ctx, `INSERT INTO candidate_profiles (id, profile_id, subscription, plan_id, email_digest)
		VALUES ($1, $1, $2::text, CASE WHEN $2::text = 'paid' THEN 'pro' ELSE '' END, $3)`, cand, subscription, digest)
	require.NoError(t, err)
	require.NoError(t, e.index.Upsert(e.ctx, matching.CandidateIndex{CandidateID: cand, Embedding: emb, MinScore: 0.45,
		DailyCap: 25, WeeklyCap: 100, Kinds: []string{"job"}, Enabled: true}))
}

// alertsOff records that the candidate turned match alerts off in Settings.
func (e *firstMatchEnv) alertsOff(t *testing.T, cand string) {
	t.Helper()
	_, err := e.db.ExecContext(e.ctx, `UPDATE candidate_profiles SET match_alerts = false, match_alerts_chosen_at = now() WHERE id = $1`, cand)
	require.NoError(t, err)
}

// fanOut publishes one new listing near axis 0 and returns its id.
func (e *firstMatchEnv) fanOut(t *testing.T) string {
	t.Helper()
	e.listing++
	id := fmt.Sprintf("new%d", e.listing)
	require.NoError(t, e.consumer.Handle(e.ctx, nil, e.publish(t, id)))
	return id
}

func (e *firstMatchEnv) queued(t *testing.T) map[string]string {
	t.Helper()
	rows, err := e.db.QueryContext(e.ctx, `SELECT candidate_id, COALESCE(payload->>'first_match', 'false') FROM match_alert_outbox`)
	require.NoError(t, err)
	got := map[string]string{}
	for rows.Next() {
		var c, f string
		require.NoError(t, rows.Scan(&c, &f))
		got[c] = f
	}
	require.NoError(t, rows.Close())
	return got
}

// owe marks the candidate as having seen the empty shortlist's promise.
func (e *firstMatchEnv) owe(t *testing.T, cand string) {
	t.Helper()
	require.NoError(t, candidatestore.MarkFirstMatchOwed(e.ctx, e.db, cand, 0))
}

// owed reports whether the first-match promise is still outstanding.
func (e *firstMatchEnv) owed(t *testing.T, cand string) bool {
	t.Helper()
	var at sql.NullTime
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT first_match_owed_at FROM candidate_profiles WHERE id = $1`, cand).Scan(&at))
	return at.Valid
}

// publish inserts one new listing near axis 0 and returns its fan-out body.
func (e *firstMatchEnv) publish(t *testing.T, id string) []byte {
	t.Helper()
	_, err := e.db.ExecContext(e.ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, embedding)
		VALUES ($1::varchar(20), $1::text, 'job', 'Registered Nurse', 'https://x.test/' || $1::text, 'active', $2::vector)`, id, vecLit(axis(0)))
	require.NoError(t, err)
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectOpportunityFanOut, eventsv1.OpportunityFanOutV1{
		OpportunityID: id, Title: "Registered Nurse", Kind: "job", Embedding: axis(0),
	}))
	require.NoError(t, err)
	return body
}

func (e *firstMatchEnv) outboxCount(t *testing.T, cand string) int {
	t.Helper()
	var n int
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT count(*) FROM match_alert_outbox WHERE candidate_id = $1`, cand).Scan(&n))
	return n
}

// The empty shortlist promises "we'll email you when one fits": a new
// listing on the shortlist of a candidate who saw that promise (and has no
// every-match alerts) is queued as a first-match alert (unpaid: the
// free-tier delay), once. Nobody who never saw the promise gets one.
func TestFanOut_FirstMatchIsEmailedOnceAndOnlyWhenPromised(t *testing.T) {
	e := newFirstMatchEnv(t)
	e.seed(t, "empty", "free", "weekly", axis(0))
	e.owe(t, "empty")
	e.seed(t, "noemail", "free", "off", axis(0))
	e.owe(t, "noemail")
	// Matched below the shortlist floor (written at 0.59, shown at >= 0.70).
	e.seed(t, "belowfloor", "free", "weekly", axis(1))
	e.owe(t, "belowfloor")
	// A match from a concurrent run is already on the shortlist: the alert
	// is still owed (none sent yet).
	e.seed(t, "racer", "free", "weekly", axis(0))
	e.owe(t, "racer")
	_, err := e.db.ExecContext(e.ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status)
		VALUES ('other', 'other', 'job', 'Nurse', 'https://x.test/other', 'active')`)
	require.NoError(t, err)
	_, err = e.db.ExecContext(e.ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
		VALUES ('m-racer', 'racer', 'other', 'new', 0.95)`)
	require.NoError(t, err)
	// Existing users at rollout: never saw the empty state (rows default to
	// not owed), with or without matches, with match alerts off.
	e.seed(t, "existing", "free", "weekly", axis(0))
	e.seed(t, "existingfull", "paid", "weekly", axis(0))
	e.alertsOff(t, "existingfull")
	for i := 0; i < 3; i++ {
		_, err = e.db.ExecContext(e.ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
			VALUES ($1, 'existingfull', 'other', 'new', 0.95) ON CONFLICT DO NOTHING`, fmt.Sprintf("m-full-%d", i))
		require.NoError(t, err)
	}

	e.fanOut(t)
	// "existing" is free and accepts email: the match earns them the
	// delayed teaser (not a first-match alert).
	require.Equal(t, map[string]string{"empty": "true", "racer": "true", "existing": "false"}, e.queued(t))
	require.Empty(t, e.notify.got, "the paid existing user is not emailed either")
	require.False(t, e.owed(t, "empty"), "the promise is kept")
	require.True(t, e.owed(t, "belowfloor"), "a below-floor match does not keep it")
	require.False(t, e.owed(t, "existing"))

	// The next listing (or a redelivery) does not email them again.
	e.fanOut(t)
	require.Equal(t, 1, e.outboxCount(t, "empty"))
	require.Equal(t, 1, e.outboxCount(t, "existing"), "one teaser per delay window")
}

// A paid candidate's first-match alert (match alerts turned off) goes out at
// once; when the send fails the promise is restored, so the next match keeps
// it.
func TestFanOut_FirstMatchPaidImmediateAndFailedSendRestoresThePromise(t *testing.T) {
	e := newFirstMatchEnv(t)
	e.seed(t, "paid1", "paid", "weekly", axis(0))
	e.alertsOff(t, "paid1")
	e.owe(t, "paid1")

	e.notify.fail = true
	e.fanOut(t)
	require.Empty(t, e.notify.got)
	require.True(t, e.owed(t, "paid1"), "a failed send restores the promise")
	require.Empty(t, e.queued(t), "paid alerts are not queued")

	e.notify.fail = false
	e.fanOut(t)
	require.Len(t, e.notify.got, 1, "the next match sends it at once")
	require.False(t, e.owed(t, "paid1"))

	e.fanOut(t)
	require.Len(t, e.notify.got, 1, "and only once")
}

// Concurrent fan-outs of several new listings all landing on one owed
// candidate's shortlist send the first-match email once.
func TestFanOut_ConcurrentFirstMatchesSendOnce(t *testing.T) {
	e := newFirstMatchEnv(t)
	e.seed(t, "paid2", "paid", "weekly", axis(0))
	e.alertsOff(t, "paid2")
	e.owe(t, "paid2")
	e.seed(t, "free2", "free", "weekly", axis(0))
	e.owe(t, "free2")

	bodies := make([][]byte, 6)
	for i := range bodies {
		bodies[i] = e.publish(t, fmt.Sprintf("conc%d", i))
	}
	var wg sync.WaitGroup
	for _, b := range bodies {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NoError(t, e.consumer.Handle(e.ctx, nil, b))
		}()
	}
	wg.Wait()
	e.notify.mu.Lock()
	sent := len(e.notify.got)
	e.notify.mu.Unlock()
	require.Equal(t, 1, sent, "the paid candidate gets one first-match email")
	require.Equal(t, 1, e.outboxCount(t, "free2"), "the free candidate gets one queued")
}

type countingFeedback struct {
	inner FeedbackLookup
	mu    sync.Mutex
	asked []string
}

func (c *countingFeedback) Get(ctx context.Context, cand string, ids []string) (map[string]matching.Feedback, error) {
	c.mu.Lock()
	c.asked = append(c.asked, cand)
	c.mu.Unlock()
	return c.inner.Get(ctx, cand, ids)
}

// The vote is read only for a candidate who would get an alert, and before
// the first-match claim: a listing they rejected (on its page, before
// fan-out matched it) is never alerted and does not use up the promise.
func TestFanOut_NotForMeIsCheckedOnlyForAlertsAndBeforeTheFirstMatchClaim(t *testing.T) {
	e := newFirstMatchEnv(t)
	fb := &countingFeedback{inner: matching.NewFeedbackStore(e.db)}
	e.consumer.deps.Feedback = fb
	e.seed(t, "owed", "paid", "weekly", axis(0))
	e.alertsOff(t, "owed")
	e.owe(t, "owed")
	e.seed(t, "alerts", "paid", "weekly", axis(0))
	_, err := e.db.ExecContext(e.ctx, `UPDATE candidate_profiles SET match_alerts = true WHERE id = 'alerts'`)
	require.NoError(t, err)
	e.seed(t, "quiet", "paid", "weekly", axis(0)) // alerts off, nothing owed
	e.alertsOff(t, "quiet")

	id := "nfm1"
	body := e.publish(t, id)
	fs := matching.NewFeedbackStore(e.db)
	for _, c := range []string{"owed", "alerts"} {
		_, err := fs.Put(e.ctx, matching.FeedbackInput{CandidateID: c, OpportunityID: id, Vote: matching.VoteNotForMe})
		require.NoError(t, err)
	}
	require.NoError(t, e.consumer.Handle(e.ctx, nil, body))

	require.Empty(t, e.notify.got, "a rejected listing is never alerted")
	require.True(t, e.owed(t, "owed"), "the first-match promise is not used up")
	// "owed": the rejected listing keeps its free-shortlist slot, so it is a
	// first match and the vote is read before the claim; "alerts" wants
	// every match; "quiet" gets no alert at all and is never asked.
	require.ElementsMatch(t, []string{"owed", "alerts"}, fb.asked, "no vote lookup for a candidate who gets no alert")

	e.fanOut(t)
	require.Len(t, e.notify.got, 2, "the next listing alerts both, keeping the promise")
	require.False(t, e.owed(t, "owed"))
}

// A paid seeker sees their whole shortlist: rejecting more higher-ranked
// matches than the free tier's visible count must not push a new match out
// of the window that decides whether it keeps the first-match promise.
func TestFanOut_PaidFirstMatchIsSentPastRejectedHigherMatches(t *testing.T) {
	e := newFirstMatchEnv(t)
	e.seed(t, "paidrej", "paid", "weekly", axis(0))
	e.alertsOff(t, "paidrej")
	e.owe(t, "paidrej")
	visible := max(freetier.Default().VisibleMatches, 1)
	fs := matching.NewFeedbackStore(e.db)
	for i := 0; i < visible+1; i++ {
		id := fmt.Sprintf("top%d", i)
		_, err := e.db.ExecContext(e.ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status)
			VALUES ($1::varchar(20), $1::text, 'job', 'Nurse', 'https://x.test/' || $1::text, 'active')`, id)
		require.NoError(t, err)
		// Ranked above the new listing (which scores 1.0): effective score
		// COALESCE(rerank_score, score) = 1.5, and current (found now).
		_, err = e.db.ExecContext(e.ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score, rerank_score, last_matched_at)
			VALUES ('m-'||$1::text, 'paidrej', $1::text, 'new', 0.999, 1.5, now())`, id)
		require.NoError(t, err)
		_, err = fs.Put(e.ctx, matching.FeedbackInput{CandidateID: "paidrej", OpportunityID: id, Vote: matching.VoteNotForMe})
		require.NoError(t, err)
	}
	e.fanOut(t)
	require.Len(t, e.notify.got, 1, "the promised first-match email goes out")
	require.False(t, e.owed(t, "paidrej"))
}

// Match alerts are on by default for subscribers: a new strong match is sent
// at once to a subscriber who never chose, never to one who turned alerts
// off, and a free seeker still gets only the delayed teaser.
func TestFanOut_MatchAlertsDefaultOnForSubscribers(t *testing.T) {
	e := newFirstMatchEnv(t)
	e.seed(t, "subdefault", "paid", "weekly", axis(0))
	e.seed(t, "suboff", "paid", "weekly", axis(0))
	e.alertsOff(t, "suboff")
	e.seed(t, "freedefault", "free", "weekly", axis(0))

	e.fanOut(t)

	e.notify.mu.Lock()
	got := e.notify.got
	e.notify.mu.Unlock()
	require.Len(t, got, 1, "only the subscriber who never chose is alerted now")
	var to []string
	for _, n := range got {
		to = append(to, n.GetPayload().GetFields()["candidate_id"].GetStringValue())
	}
	require.Equal(t, []string{"subdefault"}, to)
	require.Equal(t, map[string]string{"freedefault": "false"}, e.queued(t), "the free seeker gets the delayed teaser, as before")
	require.Zero(t, e.outboxCount(t, "suboff"))
}
