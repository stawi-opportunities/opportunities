//go:build integration

package service_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	adminv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/admin/v1"
	meV1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/me/v1"
	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/freetier"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/matching"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// lifecycleGateway stands in for hosted checkout: every checkout gets a
// fresh prompt id and a redirect; the status of each is set by the test.
type lifecycleGateway struct {
	mu       sync.Mutex
	n        int
	statuses map[string]billing.StatusResult
}

func (g *lifecycleGateway) CreateCheckout(_ context.Context, _ billing.CheckoutRequest) (billing.CheckoutResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.n++
	id := fmt.Sprintf("chk_e2e_%d", g.n)
	return billing.CheckoutResult{Status: billing.StatusRedirect, Route: billing.RouteFlutterwave,
		PromptID: id, RedirectURL: "https://pay.test/" + id}, nil
}

func (g *lifecycleGateway) CheckoutStatus(_ context.Context, id string) (billing.StatusResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if st, ok := g.statuses[id]; ok {
		return st, nil
	}
	return billing.StatusResult{Status: billing.StatusPending}, nil
}

func (g *lifecycleGateway) set(id string, st billing.StatusResult) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.statuses[id] = st
}

type lifecycleEnv struct {
	t    *testing.T
	ctx  context.Context
	db   *sql.DB
	repo *repository.CandidateRepository
	gw   *lifecycleGateway
	rec  *billing.Reconciler
	mux  *http.ServeMux
}

// newLifecycleEnv wires the /billing and /me handlers the way cmd/main.go
// does, over a migrated database.
func newLifecycleEnv(t *testing.T) *lifecycleEnv {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	repo := repository.NewCandidateRepository(func(_ context.Context, _ bool) *gorm.DB { return g })
	store := billing.NewStore(db)
	act := billing.NewActivator(store, repo)
	gw := &lifecycleGateway{statuses: map[string]billing.StatusResult{}}
	gate := &freetier.Gate{Limits: freetier.Default(), Tier: freetier.SQLTier{DB: db}, Shortlist: matching.NewStore(db)}
	auth := httpmw.NewCandidateAuth(nil) // X-Candidate-ID carries the JWT sub

	mux := http.NewServeMux()
	mux.Handle("POST /billing/checkout", auth(httpv1.CheckoutHandler(httpv1.CheckoutDeps{Gateway: gw, Store: store, Candidates: repo})))
	mux.Handle("GET /billing/checkout/status", auth(httpv1.CheckoutStatusHandler(httpv1.CheckoutStatusDeps{
		Gateway: gw, Store: store, Activator: act, Candidates: repo,
	})))
	life := httpv1.BillingLifecycleDeps{Candidates: repo, Store: store}
	mux.Handle("POST /billing/cancel", auth(httpv1.CancelHandler(life)))
	mux.Handle("POST /billing/change-plan", auth(httpv1.ChangePlanHandler(life)))
	mux.Handle("GET /billing/invoices", auth(httpv1.InvoicesHandler(life)))
	mux.Handle("GET /me/subscription", auth(httpv1.SubscriptionHandler(httpv1.SubscriptionDeps{
		Candidates: repo, Matches: httpv1.FreeTierSummaries{Inner: matching.NewStore(db), Gate: gate},
	})))
	mux.Handle("GET /me/opportunities/{id}/apply", auth(httpv1.ApplyDetailsHandler(httpv1.ApplyDetailsDeps{
		Candidates: repo, Store: &httpv1.SQLApplyDetails{DB: db},
	})))
	me := &meV1.Deps{
		DB: db, Matches: matching.NewStore(db), MatchEvents: matching.NewEventLog(db),
		Rules: matching.NewRulesStore(db), IndexStore: matching.NewIndexStore(db), KNN: matching.NewKNN(db),
		Reranker: matching.NoopReranker{}, Weights: matching.DefaultWeights(), Debouncer: matching.NewMemoryDebouncer(),
		IdempotencyStore: applications.NewIdempotencyStore(db, time.Hour), FreeTier: gate,
	}
	mux.Handle("GET /me/notifications", auth(meV1.NotificationsHandler(me)))
	mux.Handle("PUT /me/notifications", auth(meV1.NotificationsHandler(me)))
	return &lifecycleEnv{t: t, ctx: ctx, db: db, repo: repo, gw: gw,
		rec: billing.NewReconciler(store, gw, act, 100).WithFinalizer(repo), mux: mux}
}

func (e *lifecycleEnv) exec(q string, args ...any) {
	e.t.Helper()
	_, err := e.db.ExecContext(e.ctx, q, args...)
	require.NoError(e.t, err)
}

func (e *lifecycleEnv) call(method, path, sub string, body any) (int, map[string]any, string) {
	e.t.Helper()
	var buf bytes.Buffer
	if body != nil {
		require.NoError(e.t, json.NewEncoder(&buf).Encode(body))
	}
	r := httptest.NewRequest(method, path, &buf)
	r.Header.Set("X-Candidate-ID", sub)
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out, w.Body.String()
}

func (e *lifecycleEnv) caps(key string) []int {
	e.t.Helper()
	var d, w int
	require.NoError(e.t, e.db.QueryRowContext(e.ctx,
		`SELECT daily_cap, weekly_cap FROM candidate_match_indexes WHERE candidate_id = $1`, key).Scan(&d, &w))
	return []int{d, w}
}

func (e *lifecycleEnv) row(id string) *domain.CandidateProfile {
	e.t.Helper()
	c, err := e.repo.GetByID(e.ctx, id)
	require.NoError(e.t, err)
	require.NotNil(e.t, c)
	return c
}

// The whole paid lifecycle for a candidate whose product id differs from
// the profile id (JWT sub) — every row created since they were separated,
// and the production row. Each step used to key on the wrong id.
func TestPaidLifecycle_ProductIDDiffersFromProfileID(t *testing.T) {
	e := newLifecycleEnv(t)
	const sub = "prof_lifecycle"

	cand, err := e.repo.EnsureByProfileID(e.ctx, sub)
	require.NoError(t, err)
	require.NotEqual(t, sub, cand.ID)
	e.exec(`UPDATE candidate_profiles SET status = 'active' WHERE id = $1`, cand.ID)
	// Upload, fan-out and the feeds key the index and matches by the sub.
	e.exec(`INSERT INTO candidate_match_indexes (candidate_id, embedding, daily_cap, weekly_cap)
	        VALUES ($1, array_fill(0.1::real, ARRAY[1024])::vector, 1, 3)`, sub)
	for i := 1; i <= 3; i++ {
		opp := fmt.Sprintf("opp_%d", i)
		e.exec(`INSERT INTO opportunities (canonical_id, slug, kind, title, issuing_entity, apply_url, status, how_to_apply)
		        VALUES ($1::text, $1::text, 'job', 'Engineer', 'Co', 'https://x.test/'||$1::text, 'active', 'Email hr@co.test')`, opp)
		e.exec(`INSERT INTO candidate_matches (match_id, candidate_id, opportunity_id, status, score)
		        VALUES ('m_'||$2::text, $1, $2, 'new', 0.9)`, sub, opp)
	}

	// Free: apply details locked, cancel refused without a panic.
	code, body, raw := e.call(http.MethodGet, "/me/opportunities/opp_1/apply", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, true, body["locked"])
	code, _, raw = e.call(http.MethodPost, "/billing/cancel", sub, map[string]string{})
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "not_subscribed")
	code, _, raw = e.call(http.MethodPost, "/billing/cancel", "prof_no_row", map[string]string{})
	require.Equal(t, http.StatusConflict, code, "a profile without a job-seeker row: %s", raw)

	// Checkout keys the ledger by the product id; the status poll (JWT sub)
	// still owns it and activates the pass.
	code, body, raw = e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	prompt := body["prompt_id"].(string)
	var ledgerKey string
	require.NoError(t, e.db.QueryRowContext(e.ctx, `SELECT candidate_id FROM candidate_checkouts WHERE prompt_id=$1`, prompt).Scan(&ledgerKey))
	require.Equal(t, cand.ID, ledgerKey)

	code, _, raw = e.call(http.MethodGet, "/billing/checkout/status?prompt_id="+prompt, "prof_someone_else", nil)
	require.Equal(t, http.StatusNotFound, code, "another candidate cannot read it: %s", raw)

	e.gw.set(prompt, billing.StatusResult{Status: billing.StatusPaid, SubscriptionID: "sub_1"})
	code, body, raw = e.call(http.MethodGet, "/billing/checkout/status?prompt_id="+prompt, sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "paid", body["status"])

	got := e.row(cand.ID)
	require.Equal(t, domain.SubscriptionPaid, got.Subscription)
	require.Equal(t, []int{2, 5}, e.caps(sub), "paid caps on the index the fan-out reads")
	plan, tier, err := matching.NewIndexStore(e.db).CandidatePlanAndSubscription(e.ctx, sub)
	require.NoError(t, err)
	require.Equal(t, []string{"starter", "paid"}, []string{plan, tier}, "fan-out entitlements see the pass")

	// Paid views.
	code, body, raw = e.call(http.MethodGet, "/me/subscription", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "active", body["status"])
	require.Equal(t, float64(3), body["queued_matches"])
	require.NotEmpty(t, body["access_until"])
	require.NotContains(t, body, "renews_at")
	code, body, raw = e.call(http.MethodGet, "/me/opportunities/opp_1/apply", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Nil(t, body["locked"])
	require.Equal(t, "Email hr@co.test", body["how_to_apply"])
	r := httptest.NewRequest(http.MethodGet, "/billing/invoices", nil)
	r.Header.Set("X-Candidate-ID", sub)
	w := httptest.NewRecorder()
	e.mux.ServeHTTP(w, r)
	var invoices []map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &invoices))
	require.Len(t, invoices, 1)
	require.Equal(t, "paid", invoices[0]["status"])

	// Renewing early is refused until the last week of the pass.
	code, _, raw = e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusConflict, code, raw)
	require.Contains(t, raw, "already_subscribed")

	// Change plan (same price class) and cancel (= no reminders).
	code, _, raw = e.call(http.MethodPost, "/billing/change-plan", sub, map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusBadRequest, code, raw) // already on it
	e.exec(`UPDATE candidate_profiles SET plan_id = 'managed' WHERE id = $1`, cand.ID)
	code, body, raw = e.call(http.MethodPost, "/billing/change-plan", sub, map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	require.NotEmpty(t, body["access_until"])
	require.NotContains(t, body, "next_billing")
	code, body, raw = e.call(http.MethodPost, "/billing/cancel", sub, map[string]string{"reason": "test"})
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, body["access_until"], body["effective_date"])
	require.True(t, e.row(cand.ID).CancelAtPeriodEnd)
	require.Equal(t, domain.SubscriptionPaid, e.row(cand.ID).Subscription)

	// Notification prefs read and write the row by the sub.
	code, _, raw = e.call(http.MethodPut, "/me/notifications", sub, map[string]any{"email_digest": "daily", "weekly_summary": true})
	require.Equal(t, http.StatusOK, code, raw)
	code, body, raw = e.call(http.MethodGet, "/me/notifications", sub, nil)
	require.Equal(t, http.StatusOK, code, raw)
	require.Equal(t, "daily", body["email_digest"])

	// The digest audience carries the match key.
	page, err := adminv1.NewRepoActiveCandidateLister(e.repo).ListActivePage(e.ctx, "", 10)
	require.NoError(t, err)
	require.Len(t, page, 1)
	require.Equal(t, cand.ID, page[0].ID)
	require.Equal(t, sub, page[0].MatchKey)

	// In the last week the next month can be bought; it starts at the end
	// of the current pass, and clears the opt-out.
	e.exec(`UPDATE candidate_profiles SET current_period_end = now() + interval '2 days' WHERE id = $1`, cand.ID)
	before := *e.row(cand.ID).CurrentPeriodEnd
	code, body, raw = e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	renew := body["prompt_id"].(string)
	e.gw.set(renew, billing.StatusResult{Status: billing.StatusPaid, SubscriptionID: "sub_2"})
	res, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.Activated, "%+v", res)
	after := e.row(cand.ID)
	require.WithinDuration(t, before.AddDate(0, 1, 0), *after.CurrentPeriodEnd, time.Minute)
	require.False(t, after.CancelAtPeriodEnd)
}

// A session that expired on our side before the provider settled the charge
// is granted by the reconciler once the payment shows up.
func TestPaidLifecycle_LatePaymentAfterSessionExpired(t *testing.T) {
	e := newLifecycleEnv(t)
	const sub = "prof_late"
	cand, err := e.repo.EnsureByProfileID(e.ctx, sub)
	require.NoError(t, err)

	code, body, raw := e.call(http.MethodPost, "/billing/checkout", sub, map[string]string{"plan_id": "starter"})
	require.Equal(t, http.StatusOK, code, raw)
	prompt := body["prompt_id"].(string)

	e.gw.set(prompt, billing.StatusResult{Status: billing.StatusFailed, Error: "expired"})
	res, err := e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.Failed)
	require.Equal(t, domain.SubscriptionFree, e.row(cand.ID).Subscription)

	// Still failed on the next sweep: nothing granted.
	res, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 0, res.LatePaid)

	e.gw.set(prompt, billing.StatusResult{Status: billing.StatusPaid, SubscriptionID: "sub_late"})
	res, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.Equal(t, 1, res.LatePaid, "%+v", res)
	require.Equal(t, domain.SubscriptionPaid, e.row(cand.ID).Subscription)

	// Replays grant nothing more.
	end := *e.row(cand.ID).CurrentPeriodEnd
	_, err = e.rec.Run(e.ctx)
	require.NoError(t, err)
	require.WithinDuration(t, end, *e.row(cand.ID).CurrentPeriodEnd, time.Millisecond)
}
