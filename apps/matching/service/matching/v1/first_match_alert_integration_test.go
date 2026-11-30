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
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/apps/matching/service/alerts"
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
			Alerts: &alerts.Dispatcher{Notify: cli, FreeTier: gate, DB: func(context.Context, bool) *gorm.DB { return g }},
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

// fanOut publishes one new listing near axis 0 and returns its id.
func (e *firstMatchEnv) fanOut(t *testing.T) string {
	t.Helper()
	e.listing++
	id := fmt.Sprintf("new%d", e.listing)
	_, err := e.db.ExecContext(e.ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, embedding)
		VALUES ($1::varchar(20), $1::text, 'job', 'Registered Nurse', 'https://x.test/' || $1::text, 'active', $2::vector)`, id, vecLit(axis(0)))
	require.NoError(t, err)
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectOpportunityFanOut, eventsv1.OpportunityFanOutV1{
		OpportunityID: id, Title: "Registered Nurse", Kind: "job", Embedding: axis(0),
	}))
	require.NoError(t, err)
	require.NoError(t, e.consumer.Handle(e.ctx, nil, body))
	return id
}

func (e *firstMatchEnv) queued(t *testing.T) map[string]string {
	t.Helper()
	rows, err := e.db.QueryContext(e.ctx, `SELECT candidate_id, payload->>'first_match' FROM match_alert_outbox`)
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

func (e *firstMatchEnv) claimed(t *testing.T, cand string) bool {
	t.Helper()
	var at sql.NullTime
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT first_match_alerted_at FROM candidate_profiles WHERE id = $1`, cand).Scan(&at))
	return at.Valid
}

// The empty shortlist promises "we'll email you when one fits": a new
// listing on the shortlist of a candidate without every-match alerts is
// queued as a first-match alert (unpaid: the free-tier delay), once.
func TestFanOut_FirstMatchIsEmailedOnceAndOnlyWhenShown(t *testing.T) {
	e := newFirstMatchEnv(t)
	e.seed(t, "empty", "free", "weekly", axis(0))
	e.seed(t, "noemail", "free", "off", axis(0))
	// Matched below the shortlist floor (written at 0.59, shown at >= 0.70).
	e.seed(t, "belowfloor", "free", "weekly", axis(1))
	// A match from a concurrent run is already on the shortlist: the alert
	// is still owed (none sent yet).
	e.seed(t, "racer", "free", "weekly", axis(0))
	_, err := e.db.ExecContext(e.ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status)
		VALUES ('other', 'other', 'job', 'Nurse', 'https://x.test/other', 'active')`)
	require.NoError(t, err)
	_, err = e.db.ExecContext(e.ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
		VALUES ('m-racer', 'racer', 'other', 'new', 0.95)`)
	require.NoError(t, err)
	e.seed(t, "alerted", "free", "weekly", axis(0))
	_, err = e.db.ExecContext(e.ctx, `UPDATE candidate_profiles SET first_match_alerted_at = now() WHERE id = 'alerted'`)
	require.NoError(t, err)

	e.fanOut(t)
	require.Equal(t, map[string]string{"empty": "true", "racer": "true"}, e.queued(t))
	require.True(t, e.claimed(t, "empty"))
	require.False(t, e.claimed(t, "belowfloor"))

	// The next listing (or a redelivery) does not email them again.
	e.fanOut(t)
	var n int
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT count(*) FROM match_alert_outbox WHERE candidate_id = 'empty'`).Scan(&n))
	require.Equal(t, 1, n)
}

// A paid candidate's first-match alert goes out at once; when the send
// fails the claim is released, so the next match keeps the promise.
func TestFanOut_FirstMatchPaidImmediateAndFailedSendReleasesTheClaim(t *testing.T) {
	e := newFirstMatchEnv(t)
	e.seed(t, "paid1", "paid", "weekly", axis(0))

	e.notify.fail = true
	e.fanOut(t)
	require.Empty(t, e.notify.got)
	require.False(t, e.claimed(t, "paid1"), "a failed send releases the claim")
	require.Empty(t, e.queued(t), "paid alerts are not queued")

	e.notify.fail = false
	e.fanOut(t)
	require.Len(t, e.notify.got, 1, "the next match sends it at once")
	require.True(t, e.claimed(t, "paid1"))
}
