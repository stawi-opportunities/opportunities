//go:build integration

package v1

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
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

// The empty shortlist promises "we'll email you when one fits": a new
// listing that becomes the first match of a candidate without every-match
// alerts is queued as a first-match alert (unpaid: the free-tier delay).
// Candidates who already have matches, or who turned email off, get none.
func TestFanOut_FirstMatchOfAnEmptyShortlistIsEmailed(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	store := matching.NewStore(db)
	index := matching.NewIndexStore(db)
	gate := &freetier.Gate{Limits: freetier.Default(), Tier: freetier.SQLTier{DB: db}, Shortlist: store, MinScore: 0.70}
	cli := notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, "http://127.0.0.1:1")))
	consumer := NewOpportunityFanOutConsumer(OpportunityFanOutConsumerDeps{
		KNN: matching.NewKNN(db), Store: store, EventLog: matching.NewEventLog(db), DB: db, DefaultMinScore: 0.70,
		Alerts: &alerts.Dispatcher{Notify: cli, FreeTier: gate, DB: func(context.Context, bool) *gorm.DB { return g }},
	})

	seed := func(cand, digest string, existingMatch bool, emb ...[]float32) {
		_, err := db.ExecContext(ctx, `INSERT INTO candidate_profiles (id, profile_id, subscription, email_digest) VALUES ($1, $1, 'free', $2)`, cand, digest)
		require.NoError(t, err)
		vec := axis(0)
		if len(emb) > 0 {
			vec = emb[0]
		}
		require.NoError(t, index.Upsert(ctx, matching.CandidateIndex{CandidateID: cand, Embedding: vec, MinScore: 0.45,
			DailyCap: 25, WeeklyCap: 100, Kinds: []string{"job"}, Enabled: true}))
		if existingMatch {
			_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status)
				VALUES ($1::varchar(20), $1::text, 'job', 'Nurse', 'https://x.test/' || $1::text, 'active')`, "old-"+cand)
			require.NoError(t, err)
			_, err = db.ExecContext(ctx, `INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
				VALUES ($1, $2, $3, 'new', 0.9)`, "m-old-"+cand, cand, "old-"+cand)
			require.NoError(t, err)
		}
	}
	seed("empty", "weekly", false)
	seed("hasone", "weekly", true)
	seed("noemail", "off", false)
	// Matched below the shortlist floor (written at 0.59, shown at >= 0.70).
	seed("belowfloor", "weekly", false, axis(1))

	_, err = db.ExecContext(ctx, `INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, embedding)
		VALUES ('new1', 'new1', 'job', 'Registered Nurse', 'https://x.test/new1', 'active', $1::vector)`, vecLit(axis(0)))
	require.NoError(t, err)
	body, err := json.Marshal(eventsv1.NewEnvelope(eventsv1.SubjectOpportunityFanOut, eventsv1.OpportunityFanOutV1{
		OpportunityID: "new1", Title: "Registered Nurse", Kind: "job", Embedding: axis(0),
	}))
	require.NoError(t, err)
	require.NoError(t, consumer.Handle(ctx, nil, body))

	var matched int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM candidate_matches WHERE opportunity_id='new1'`).Scan(&matched))
	require.Equal(t, 4, matched, "fan-out matched all four candidates")

	rows, err := db.QueryContext(ctx, `SELECT candidate_id, payload->>'first_match' FROM match_alert_outbox ORDER BY candidate_id`)
	require.NoError(t, err)
	got := map[string]string{}
	for rows.Next() {
		var c, f string
		require.NoError(t, rows.Scan(&c, &f))
		got[c] = f
	}
	require.NoError(t, rows.Close())
	require.Equal(t, map[string]string{"empty": "true"}, got,
		"only the empty shortlist that now shows the match is emailed")

	// Redelivered (or re-published) listing: the first-match email is sent once.
	require.NoError(t, consumer.Handle(ctx, nil, body))
	var n int
	require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM match_alert_outbox WHERE candidate_id='empty'`).Scan(&n))
	require.Equal(t, 1, n)
}
