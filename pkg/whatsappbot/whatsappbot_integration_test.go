//go:build integration

package whatsappbot_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"buf.build/gen/go/antinvestor/notification/connectrpc/go/v2/notification/v1/notificationv1connect"
	notificationv1 "buf.build/gen/go/antinvestor/notification/protocolbuffers/go/notification/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/rs/xid"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/postintake"
	"github.com/stawi-opportunities/opportunities/pkg/whatsappbot"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

func TestMain(m *testing.M) { os.Exit(testhelpers.RunMain(m)) }

// notifyCapture is a fake service-notification: it records what is sent
// and can be told to fail.
type notifyCapture struct {
	notificationv1connect.UnimplementedNotificationServiceHandler
	mu   sync.Mutex
	got  []*notificationv1.Notification
	fail bool
}

func (c *notifyCapture) Send(_ context.Context, req *notificationv1.SendRequest, stream notificationv1connect.NotificationServiceSendServerStream) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fail {
		return connect.NewError(connect.CodeUnavailable, "notification down")
	}
	c.got = append(c.got, req.GetData()...)
	out := make([]*commonv1.StatusResponse, 0, len(req.GetData()))
	for _, n := range req.GetData() {
		out = append(out, &commonv1.StatusResponse{Id: n.GetId(), State: commonv1.STATE_CREATED, Status: commonv1.STATUS_QUEUED})
	}
	return stream.Send(&notificationv1.SendResponse{Data: out})
}

func (c *notifyCapture) take() []*notificationv1.Notification {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := c.got
	c.got = nil
	return out
}

func (c *notifyCapture) setFail(v bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fail = v
}

func notifyServer(t *testing.T) (*notifyCapture, notificationv1connect.NotificationServiceClient) {
	t.Helper()
	capture := &notifyCapture{}
	srv := connect.NewServer()
	notificationv1connect.RegisterNotificationServiceHandler(srv, capture)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, srv)
	hs := httptest.NewServer(mux)
	t.Cleanup(hs.Close)
	return capture, notificationv1connect.NewNotificationServiceClient(connect.NewClient(connecthttp.NewTransport(http.DefaultClient, hs.URL)))
}

// fakeSearchAPI is apps/api's GET /api/search for the given results.
func fakeSearchAPI(t *testing.T) (*httptest.Server, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var queries []string
	hs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/api/search", r.URL.Path)
		mu.Lock()
		queries = append(queries, r.URL.RawQuery)
		mu.Unlock()
		q := r.URL.Query()
		body := map[string]any{"results": []any{}, "has_more": false}
		if q.Get("q") == "house help" {
			if q.Get("cursor") == "" {
				body = map[string]any{
					"results":  []any{map[string]any{"slug": "house-help-kisumu", "title": "House help", "company": "A family", "location_text": "Kisumu"}},
					"has_more": true, "cursor_next": "next-1",
				}
			} else {
				body = map[string]any{
					"results":  []any{map[string]any{"slug": "nanny-kisumu", "title": "Nanny", "location_text": "Kisumu"}},
					"has_more": false,
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(hs.Close)
	return hs, &queries
}

type env struct {
	db      *sql.DB
	g       *gorm.DB
	capture *notifyCapture
	proc    *whatsappbot.Processor
	handler whatsappbot.Handler
	intake  [][]byte
	now     time.Time
	queries *[]string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	capture, cli := notifyServer(t)
	api, queries := fakeSearchAPI(t)
	e := &env{db: db, g: g, capture: capture, now: time.Now().UTC(), queries: queries}
	gate := &freetier.Gate{Limits: freetier.Default(), Tier: freetier.SQLTier{DB: db}, Shortlist: matching.NewStore(db)}
	engine := &whatsappbot.Engine{
		Search:   whatsappbot.SearchAPI{BaseURL: api.URL, HTTP: &http.Client{Timeout: 5 * time.Second}},
		Matches:  httpv1.WhatsAppMatches{Deps: httpv1.OpportunitiesDeps{Store: matching.NewStore(db), FreeTier: gate}},
		Accounts: whatsappbot.CandidateAccounts{DB: db},
		SiteURL:  "https://site.test",
		Intake: whatsappbot.QueueIntake{Partition: "stawi-partition", Publish: func(_ context.Context, payload []byte, headers map[string]string) error {
			require.Equal(t, "stawi-partition", headers[whatsappbot.PartitionHeader])
			e.intake = append(e.intake, payload)
			return nil
		}},
		PostsEnabled: true,
	}
	e.proc = &whatsappbot.Processor{
		DB:      func(context.Context, bool) *gorm.DB { return g },
		Engine:  engine,
		Replies: whatsappbot.NotificationReplies{Client: cli},
		Now:     func() time.Time { return e.now },
	}
	e.handler = whatsappbot.Handler{Processor: e.proc, Partition: "stawi-partition"}
	return e
}

// inbound is a message as service-notification publishes it on the rx
// queue: the sender as a contact (and profile when linked), no number.
func inbound(contact, profile, text, reply string) []byte {
	payload := map[string]any{"message_type": "text", "wamid": "wamid." + xid.New().String()}
	if reply != "" {
		payload["reply_payload"] = reply
		payload["message_type"] = "interactive"
	}
	p, _ := structpb.NewStruct(payload)
	raw, err := proto.Marshal(&notificationv1.Notification{
		Id: xid.New().String(), Type: "whatsapp", Data: text, Payload: p,
		Source: &commonv1.ContactLink{ContactId: contact, ProfileId: profile},
	})
	if err != nil {
		panic(err)
	}
	return raw
}

func (e *env) send(t *testing.T, contact, profile, text, reply string) []*notificationv1.Notification {
	t.Helper()
	require.NoError(t, e.handler.Handle(context.Background(), map[string]string{"x-partition_id": "stawi-partition"},
		inbound(contact, profile, text, reply)))
	return e.capture.take()
}

func texts(ns []*notificationv1.Notification) string {
	var parts []string
	for _, n := range ns {
		parts = append(parts, n.GetData())
	}
	return strings.Join(parts, "\n---\n")
}

// The whole search conversation through the real queue handler, session
// table and search API contract: replies go to the sender's contact as
// replies to the message, with an interactive form and a text fallback.
func TestAssistant_SearchConversationEndToEnd(t *testing.T) {
	e := newEnv(t)
	contact := "contact-" + xid.New().String()

	got := e.send(t, contact, "", "Hi", "")
	require.Len(t, got, 1)
	menu := got[0]
	require.Equal(t, contact, menu.GetRecipient().GetContactId())
	require.Empty(t, menu.GetRecipient().GetDetail(), "no number is ever sent from here")
	require.Equal(t, "whatsapp", menu.GetType())
	require.True(t, menu.GetOutBound())
	require.NotEmpty(t, menu.GetParentId(), "a reply carries the message it answers")
	interactive := menu.GetPayload().AsMap()[whatsappbot.PayloadInteractive].(map[string]any)
	require.Equal(t, "list", interactive["type"])
	require.Contains(t, menu.GetData(), "1. Search jobs")

	require.Contains(t, texts(e.send(t, contact, "", "Search jobs", "menu.search")), "What job")
	require.Contains(t, texts(e.send(t, contact, "", "house help", "")), "Which town")
	got = e.send(t, contact, "", "Kisumu", "")
	require.Contains(t, texts(got), "https://site.test/jobs/house-help-kisumu/")
	require.Contains(t, texts(got), "Reply MORE")
	got = e.send(t, contact, "", "More", "act.more")
	require.Contains(t, texts(got), "https://site.test/jobs/nanny-kisumu/")
	require.Len(t, *e.queries, 2)
	require.Contains(t, (*e.queries)[0], "kind=job")
	require.Contains(t, (*e.queries)[0], "l=Kisumu")
	require.Contains(t, (*e.queries)[1], "cursor=next-1")

	// Nothing but the contact id and conversation state is stored.
	var state string
	require.NoError(t, e.db.QueryRow(`SELECT state::text FROM whatsapp_sessions WHERE contact_id = $1`, contact).Scan(&state))
	require.Contains(t, state, `"flow": "search"`)
	require.NotContains(t, state, "+254")
}

// Meta and the queue redeliver: a message is answered once, with stable
// reply ids.
func TestAssistant_RedeliveryAnsweredOnce(t *testing.T) {
	e := newEnv(t)
	contact := "contact-" + xid.New().String()
	msg := inbound(contact, "", "hi", "")
	ctx := context.Background()
	require.NoError(t, e.handler.Handle(ctx, nil, msg))
	first := e.capture.take()
	require.Len(t, first, 1)
	require.NoError(t, e.handler.Handle(ctx, nil, msg))
	require.Empty(t, e.capture.take(), "a redelivered message is not answered again")

	// A failed reply rolls the step back; the redelivery answers it with
	// the same reply id (service-notification stores it once).
	other := inbound(contact, "", "help", "")
	e.capture.setFail(true)
	require.Error(t, e.handler.Handle(ctx, nil, other), "the queue redelivers")
	e.capture.setFail(false)
	require.NoError(t, e.handler.Handle(ctx, nil, other))
	again := e.capture.take()
	require.Len(t, again, 1)
	var n notificationv1.Notification
	require.NoError(t, proto.Unmarshal(other, &n))
	require.Equal(t, whatsappbot.DerivedID(n.GetId(), "reply", 0), again[0].GetId())
}

// Messages from one sender are processed one at a time, across workers.
func TestAssistant_ConcurrentMessagesFromOneSender(t *testing.T) {
	e := newEnv(t)
	contact := "contact-" + xid.New().String()
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- e.handler.Handle(context.Background(), nil, inbound(contact, "", "hi", ""))
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.Len(t, e.capture.take(), 12)
	var count int
	require.NoError(t, e.db.QueryRow(`SELECT window_count FROM whatsapp_sessions WHERE contact_id = $1`, contact).Scan(&count))
	require.Equal(t, 12, count, "no lost update")
}

// A sender over the limit gets one "slow down" and then nothing.
func TestAssistant_RateLimitPerSender(t *testing.T) {
	e := newEnv(t)
	e.proc.WindowLimit = 3
	contact := "contact-" + xid.New().String()
	var all []*notificationv1.Notification
	for i := 0; i < 6; i++ {
		all = append(all, e.send(t, contact, "", "hi", "")...)
	}
	require.Len(t, all, 4)
	require.Contains(t, all[3].GetData(), "very fast")
	// The window passes.
	e.now = e.now.Add(11 * time.Minute)
	require.Len(t, e.send(t, contact, "", "hi", ""), 1)
	// Another sender is not affected.
	require.Len(t, e.send(t, "contact-"+xid.New().String(), "", "hi", ""), 1)
}

// An idle conversation starts again at the menu, in the same language.
func TestAssistant_SessionExpires(t *testing.T) {
	e := newEnv(t)
	contact := "contact-" + xid.New().String()
	e.send(t, contact, "", "habari", "")
	e.send(t, contact, "", "1", "")
	e.now = e.now.Add(31 * time.Minute)
	got := e.send(t, contact, "", "dereva", "")
	require.Contains(t, texts(got), "Mji gani", "a bare job word at the menu, in Swahili")
}

// shortID fits the catalog's varchar(20) ids once suffixed.
func shortID() string { return "p" + xid.New().String()[10:] }

func seedCandidate(t *testing.T, db *sql.DB, profile, status, subscription string) {
	t.Helper()
	_, err := db.Exec(`INSERT INTO candidate_profiles (id, profile_id, status, subscription) VALUES ($1, $2, $3, $4)`,
		xid.New().String(), profile, status, subscription)
	require.NoError(t, err)
}

func seedMatches(t *testing.T, db *sql.DB, profile string, n int) {
	t.Helper()
	for i := 1; i <= n; i++ {
		opp := fmt.Sprintf("%s-o%02d", profile, i)
		_, err := db.Exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, apply_url, status, city)
			VALUES ($1::text, $1::text, 'job', 'Title '||$1::text, 'https://x.test/'||$1::text, 'active', 'Nairobi')`, opp)
		require.NoError(t, err)
		_, err = db.Exec(`INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
			VALUES ('m-'||$2::text, $1, $2, 'new', $3)`, profile, opp, 0.99-float64(i)*0.01)
		require.NoError(t, err)
	}
}

// My matches is the dashboard's feed with the free tier applied: an
// unpaid seeker sees the unlocked shortlist and a count of the rest.
func TestAssistant_MatchesRespectTheFreeTier(t *testing.T) {
	e := newEnv(t)
	profile := shortID()
	seedCandidate(t, e.db, profile, "active", "free")
	seedMatches(t, e.db, profile, 6)
	contact := "contact-" + xid.New().String()

	got := texts(e.send(t, contact, profile, "My matches", "menu.matches"))
	limits := freetier.Default()
	for i := 1; i <= 6; i++ {
		link := fmt.Sprintf("https://site.test/jobs/%s-o%02d/", profile, i)
		if i <= limits.VisibleMatches && i <= 5 {
			require.Contains(t, got, link)
		} else {
			require.NotContains(t, got, link, "a locked match is never shown")
		}
	}
	require.Contains(t, got, "more matches are waiting")
	require.Contains(t, got, "https://site.test/pricing/")
	require.NotContains(t, got, "x.test", "no direct apply link on the free tier")

	// An unknown contact gets the sign-up path and nothing is read.
	got = texts(e.send(t, "contact-"+xid.New().String(), "", "My matches", "menu.matches"))
	require.Contains(t, got, "https://site.test/auth/")
	require.NotContains(t, got, profile)
}

// Alerts on/off writes the seeker's WhatsApp alert preference, for a
// linked, onboarded profile only.
func TestAssistant_AlertsToggle(t *testing.T) {
	e := newEnv(t)
	profile := "profile-" + xid.New().String()
	seedCandidate(t, e.db, profile, "active", "free")
	contact := "contact-" + xid.New().String()
	e.send(t, contact, profile, "habari", "")
	require.Contains(t, texts(e.send(t, contact, profile, "Taarifa za kazi", "menu.alerts")), "ZIMEZIMWA")
	require.Contains(t, texts(e.send(t, contact, profile, "Washa", "alerts.on")), "Tayari")
	var on, matchAlerts bool
	var lang string
	require.NoError(t, e.db.QueryRow(`SELECT comm_whatsapp, comm_whatsapp_lang, match_alerts FROM candidate_profiles WHERE profile_id = $1`,
		profile).Scan(&on, &lang, &matchAlerts))
	require.True(t, on)
	require.True(t, matchAlerts)
	require.Equal(t, "sw", lang)

	// STOP turns them off again.
	require.Contains(t, texts(e.send(t, contact, profile, "ACHA", "")), "ENDELEA")
	require.NoError(t, e.db.QueryRow(`SELECT comm_whatsapp FROM candidate_profiles WHERE profile_id = $1`, profile).Scan(&on))
	require.False(t, on)
}

// Post a job ends in the ATS post intake with a message the intake parses
// into a complete draft, from the sender's contact.
func TestAssistant_PostAJobReachesTheIntake(t *testing.T) {
	e := newEnv(t)
	contact := "contact-" + xid.New().String()
	e.send(t, contact, "", "hi", "")
	e.send(t, contact, "", "Post a job", "menu.post")
	for _, answer := range []string{"House help", "Kisumu", "12,000 a month", "now", "Cooking and cleaning for a family of four, Monday to Saturday."} {
		e.send(t, contact, "", answer, "")
	}
	got := texts(e.send(t, contact, "", "Send", "post.send"))
	require.Contains(t, got, "Thank you")
	require.Len(t, e.intake, 1)
	var n notificationv1.Notification
	require.NoError(t, proto.Unmarshal(e.intake[0], &n))
	require.Equal(t, contact, n.GetSource().GetContactId())
	require.Empty(t, n.GetSource().GetDetail())
	require.False(t, n.GetOutBound())
	parsed := postintake.Parse(n.GetData(), time.Now())
	require.True(t, parsed.Complete(), "the intake reads every field: %v", parsed.Missing)
	require.Equal(t, "Kisumu", parsed.Draft.Town)
	require.EqualValues(t, 12000, parsed.Draft.PayMax)
	require.Equal(t, "month", parsed.Draft.PayPeriod)
}

// Messages the assistant must not act on are acknowledged and dropped.
func TestAssistant_DropsForeignAndMalformedMessages(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	contact := "contact-" + xid.New().String()
	require.NoError(t, e.handler.Handle(ctx, map[string]string{"X-Partition_Id": "other"}, inbound(contact, "", "hi", "")))
	require.NoError(t, e.handler.Handle(ctx, nil, []byte("not a proto")))
	out, _ := proto.Marshal(&notificationv1.Notification{Id: xid.New().String(), Type: "whatsapp", OutBound: true,
		Source: &commonv1.ContactLink{ContactId: contact}, Data: "hi"})
	require.NoError(t, e.handler.Handle(ctx, nil, out))
	noSender, _ := proto.Marshal(&notificationv1.Notification{Id: xid.New().String(), Type: "whatsapp",
		Source: &commonv1.ContactLink{Detail: "+254700000000"}, Data: "hi"})
	require.NoError(t, e.handler.Handle(ctx, nil, noSender))
	sms, _ := proto.Marshal(&notificationv1.Notification{Id: xid.New().String(), Type: "sms",
		Source: &commonv1.ContactLink{ContactId: contact}, Data: "hi"})
	require.NoError(t, e.handler.Handle(ctx, nil, sms))
	require.Empty(t, e.capture.take())
}

// The daily WhatsApp alert: counts of the day's alerts summed, nothing at
// night, sent as the approved template to the profile over WhatsApp, and
// dropped when the seeker turned WhatsApp alerts off.
func TestAlerts_DailyQuietHoursTemplate(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	capture, cli := notifyServer(t)
	nairobi, err := time.LoadLocation("Africa/Nairobi")
	require.NoError(t, err)
	wants := map[string]bool{"cand-a": true, "cand-b": false}
	now := time.Date(2026, 12, 3, 22, 30, 0, 0, nairobi) // quiet hours
	a := &whatsappbot.Alerts{
		DB: func(context.Context, bool) *gorm.DB { return g }, Notify: cli,
		Template: "template.opportunities.matches.whatsapp", SiteURL: "https://site.test/", Location: nairobi,
		Wants: func(_ context.Context, cand string) (bool, string, error) {
			if cand == "cand-err" {
				return false, "", errors.New("db blip")
			}
			return wants[cand], "sw", nil
		},
		Now: func() time.Time { return now },
	}
	require.NoError(t, a.Add(ctx, "cand-a", "profile-a", 2))
	require.NoError(t, a.Add(ctx, "cand-a", "profile-a", 3))
	require.NoError(t, a.Add(ctx, "cand-b", "profile-b", 4), "alerts off: nothing queued")
	require.Error(t, a.Add(ctx, "cand-err", "profile-e", 1), "a failed lookup is not \"off\"")
	var count int
	var due time.Time
	require.NoError(t, db.QueryRow(`SELECT count, next_attempt_at FROM whatsapp_alert_outbox WHERE candidate_id = 'cand-a'`).Scan(&count, &due))
	require.Equal(t, 5, count, "one message a day, counts summed")
	require.True(t, due.Equal(time.Date(2026, 12, 4, 7, 0, 0, 0, nairobi)), "due at the end of quiet hours, got %s", due.In(nairobi))
	var rows int
	require.NoError(t, db.QueryRow(`SELECT count(*) FROM whatsapp_alert_outbox`).Scan(&rows))
	require.Equal(t, 1, rows)

	// Fixture: the row is due by the database clock; the alerts clock is
	// still at night, so nothing goes out.
	_, err = db.Exec(`UPDATE whatsapp_alert_outbox SET next_attempt_at = now() - interval '1 second'`)
	require.NoError(t, err)
	n, err := a.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Empty(t, capture.take())

	now = time.Date(2026, 12, 4, 8, 0, 0, 0, nairobi)
	_, err = db.Exec(`UPDATE whatsapp_alert_outbox SET next_attempt_at = now() - interval '1 second'`)
	require.NoError(t, err)
	n, err = a.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	got := capture.take()
	require.Len(t, got, 1)
	require.Equal(t, "template.opportunities.matches.whatsapp", got[0].GetTemplate())
	require.Equal(t, "whatsapp", got[0].GetType())
	require.Equal(t, "profile-a", got[0].GetRecipient().GetProfileId())
	require.Equal(t, "sw", got[0].GetLanguage())
	vars := got[0].GetPayload().AsMap()
	require.Equal(t, "5", vars["count"])
	require.Equal(t, "https://site.test/dashboard/#matches", vars["dashboard_url"])
	n, err = a.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, n, "sent once")

	// Turned off while it waited: settled without a send.
	now = time.Date(2026, 12, 4, 12, 0, 0, 0, nairobi)
	wants["cand-b"] = true
	require.NoError(t, a.Add(ctx, "cand-b", "profile-b", 1))
	wants["cand-b"] = false
	_, err = db.Exec(`UPDATE whatsapp_alert_outbox SET next_attempt_at = now() - interval '1 second' WHERE candidate_id = 'cand-b'`)
	require.NoError(t, err)
	n, err = a.DeliverDue(ctx, 10)
	require.NoError(t, err)
	require.Zero(t, n)
	require.Empty(t, capture.take())
}
