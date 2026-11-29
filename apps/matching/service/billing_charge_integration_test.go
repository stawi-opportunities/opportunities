//go:build integration

package service_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"

	httpv1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/pkg/notify"
	"github.com/stawi-opportunities/opportunities/pkg/repository"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

// hostedSessions stands in for checkout's internal session API.
type hostedSessions struct {
	mu   sync.Mutex
	last billing.CreateHostedSessionRequest
	done map[string]bool
}

func (h *hostedSessions) CreateSession(_ context.Context, req billing.CreateHostedSessionRequest) (billing.CreateHostedSessionResult, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.last = req
	return billing.CreateHostedSessionResult{Ref: "sess_" + req.OrderRef, PageURL: "https://pay.test/c/sess_" + req.OrderRef}, nil
}

func (h *hostedSessions) GetSession(_ context.Context, ref string) (billing.HostedSessionStatus, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	st := "pending"
	if h.done[ref] {
		st = "completed"
	}
	return billing.HostedSessionStatus{Ref: ref, Status: st, OrderRef: ref}, nil
}

// The ledger records what the payer was charged (local currency or the USD
// card option), and a paid checkout gets exactly one receipt however many
// times its activation fires.
func TestBillingChargesLocallyAndSendsOneReceipt(t *testing.T) {
	ctx := context.Background()
	db := testhelpers.PostgresContainer(t, ctx)
	g, err := gorm.Open(postgres.New(postgres.Config{Conn: db}), &gorm.Config{})
	require.NoError(t, err)
	repo := repository.NewCandidateRepository(func(_ context.Context, _ bool) *gorm.DB { return g })
	store := billing.NewStore(db)
	sessions := &hostedSessions{done: map[string]bool{}}
	gw := billing.NewPaymentGatewayWithCheckout(nil, sessions, billing.GatewayOptions{PublicSiteURL: "https://stawicv.com"})

	var mu sync.Mutex
	var mails []notify.Message
	act := billing.NewActivator(store, repo).WithReceiptSender(&httpv1.ReceiptMailer{
		Candidates: repo, Template: notify.DefaultTemplatePaymentReceipt, PublicSiteURL: "https://stawicv.com",
		Send: func(_ context.Context, msg notify.Message) error {
			mu.Lock()
			defer mu.Unlock()
			mails = append(mails, msg)
			return nil
		},
	})
	mux := http.NewServeMux()
	auth := httpmw.NewCandidateAuth(nil)
	mux.Handle("POST /billing/checkout", auth(httpv1.CheckoutHandler(httpv1.CheckoutDeps{Gateway: gw, Store: store, Candidates: repo})))
	checkout := func(sub, country string, body map[string]string) string {
		var buf bytes.Buffer
		require.NoError(t, json.NewEncoder(&buf).Encode(body))
		r := httptest.NewRequest(http.MethodPost, "/billing/checkout", &buf)
		r.Header.Set("X-Candidate-ID", sub)
		r.Header.Set("CF-IPCountry", country)
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		var out map[string]any
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &out))
		require.Equal(t, "CHECKOUT", out["route"])
		return out["prompt_id"].(string)
	}
	ledger := func(prompt string) (int64, string, string) {
		var amount int64
		var currency, route string
		require.NoError(t, db.QueryRowContext(ctx,
			`SELECT amount_cents, currency, route FROM candidate_checkouts WHERE prompt_id = $1`, prompt).Scan(&amount, &currency, &route))
		return amount, currency, route
	}

	// Managed is withdrawn: refused before anything is charged or recorded.
	{
		var buf bytes.Buffer
		require.NoError(t, json.NewEncoder(&buf).Encode(map[string]string{"plan_id": "managed"}))
		r := httptest.NewRequest(http.MethodPost, "/billing/checkout", &buf)
		r.Header.Set("X-Candidate-ID", "prof_managed")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
		require.Contains(t, w.Body.String(), "plan_not_available")
		var n int
		require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM candidate_checkouts`).Scan(&n))
		require.Zero(t, n)
	}

	kes := checkout("prof_ke", "KE", map[string]string{"plan_id": "starter"})
	amount, currency, route := ledger(kes)
	require.Equal(t, []any{int64(130000), "KES", "CHECKOUT"}, []any{amount, currency, route})
	require.Equal(t, "1300.00", sessions.last.Amount)
	require.Empty(t, sessions.last.Methods, "every KES method (mobile money, bank transfer)")

	usd := checkout("prof_ke_card", "KE", map[string]string{"plan_id": "starter", "currency": "USD"})
	amount, currency, _ = ledger(usd)
	require.Equal(t, []any{int64(1000), "USD"}, []any{amount, currency}, "the USD card option")
	require.Equal(t, []string{"card"}, sessions.last.Methods)

	// Paid: webhook, status poll and reconciler all fire.
	for range 3 {
		require.NoError(t, act.Activate(ctx, kes, billing.StatusPaid, "", ""))
	}
	sessions.mu.Lock()
	sessions.done[kes] = true
	sessions.mu.Unlock()
	_, err = billing.NewReconciler(store, gw, act, 100).Run(ctx)
	require.NoError(t, err)

	require.Len(t, mails, 1, "one receipt per payment")
	cand, err := repo.EnsureByProfileID(ctx, "prof_ke")
	require.NoError(t, err)
	require.Equal(t, "receipt_"+kes, mails[0].ID)
	require.Equal(t, "prof_ke", mails[0].ProfileID)
	require.Equal(t, "1,300.00", mails[0].Variables["amount"])
	require.Equal(t, "KES", mails[0].Variables["currency"])
	require.NotEmpty(t, mails[0].Variables["access_until"], "the pass end of %s", cand.ID)
}
