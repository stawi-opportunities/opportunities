//go:build integration

package v1_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	v1 "github.com/stawi-opportunities/opportunities/apps/matching/service/http/v1"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/httpmw"
	"github.com/stawi-opportunities/opportunities/tests/integration/testhelpers"
)

const startPayBase = "https://pay.test"

// startCollection opens one billing subscription and checkout page per call.
type startCollection struct {
	mu      sync.Mutex
	n       int
	paid    bool // ConfirmPayment reports the open checkout paid
	failErr error
}

func (c *startCollection) StartSubscription(context.Context, billing.StartSubscriptionRequest) (billing.StartSubscriptionResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.failErr != nil {
		return billing.StartSubscriptionResult{}, c.failErr
	}
	c.n++
	ref := fmt.Sprintf("sess%d", c.n)
	return billing.StartSubscriptionResult{
		PageURL: startPayBase + "/c/" + ref, SessionRef: ref,
		SubscriptionID: fmt.Sprintf("sub%d", c.n), InvoiceID: fmt.Sprintf("inv%d", c.n),
	}, nil
}

func (c *startCollection) ConfirmPayment(context.Context, string) (billing.ConfirmPaymentResult, error) {
	return billing.ConfirmPaymentResult{Paid: c.paid}, nil
}

func (c *startCollection) CancelSubscription(context.Context, string) (billing.CancelSubscriptionResult, error) {
	return billing.CancelSubscriptionResult{}, nil
}

func (c *startCollection) CollectPayment(context.Context, billing.CollectPaymentRequest) (billing.StartSubscriptionResult, error) {
	return billing.StartSubscriptionResult{}, errors.New("not used")
}

// startBindings binds every plan in every currency.
type startBindings struct{}

func (startBindings) CurrentBindings(context.Context, string) ([]billing.PlanBinding, error) {
	return nil, nil
}
func (startBindings) ReplaceCurrent(context.Context, string, []billing.PlanBinding) error { return nil }
func (startBindings) BindingFor(_ context.Context, plan, currency string) (billing.PlanBinding, error) {
	return billing.PlanBinding{BillingPlanID: "bp_" + plan, PlanCode: plan, CatalogVersionID: "cv1", AmountCents: 1000, Currency: currency}, nil
}
func (startBindings) PlanCodeFor(context.Context, string) (string, error) { return "", nil }
func (startBindings) BindingOf(context.Context, string) (billing.PlanBinding, error) {
	return billing.PlanBinding{}, billing.ErrPlanNotBound
}

// recordingStarter records each start and answers err (nil: "card").
type recordingStarter struct {
	mu   sync.Mutex
	refs []string
	err  error
}

func (s *recordingStarter) StartSession(_ context.Context, ref string) (billing.StartSessionResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refs = append(s.refs, ref)
	if s.err != nil {
		return billing.StartSessionResult{}, s.err
	}
	return billing.StartSessionResult{Outcome: billing.StartOutcomeCard, PageURL: startPayBase + "/c/" + ref}, nil
}

func (s *recordingStarter) started() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.refs...)
}

// fixedCandidate answers every profile with the same job-seeker row.
type fixedCandidate struct{ c domain.CandidateProfile }

func (f fixedCandidate) EnsureByProfileID(context.Context, string) (*domain.CandidateProfile, error) {
	c := f.c
	return &c, nil
}

// candidateRow is job seeker cand_1, subscribed (and paid) to subID when set.
func candidateRow(subID string) fixedCandidate {
	c := domain.CandidateProfile{BillingSubscriptionID: subID}
	c.ID = "cand_1"
	if subID != "" {
		c.Subscription = "paid"
	}
	return fixedCandidate{c: c}
}

type startEnv struct {
	store   *billing.Store
	coll    *startCollection
	starter *recordingStarter
	deps    v1.CheckoutDeps
}

func newStartEnv(t *testing.T) *startEnv {
	t.Helper()
	ctx := context.Background()
	db := testhelpers.PostgresContainerNoMigrate(t, ctx)
	testhelpers.ApplyGreenfieldSchema(t, ctx, db)
	store := billing.NewStore(db)
	coll := &startCollection{}
	subs := billing.NewSubscriptionCheckout(coll, startBindings{}, "https://site.test").WithPending(store)
	starter := &recordingStarter{}
	return &startEnv{
		store: store, coll: coll, starter: starter,
		deps: v1.CheckoutDeps{
			Gateway: &stubGateway{}, Store: store, Subscriptions: subs,
			Candidates: candidateRow(""),
			Starter:    starter, CheckoutPublicBaseURL: startPayBase,
		},
	}
}

func (e *startEnv) checkout(t *testing.T, body string) *httptest.ResponseRecorder {
	t.Helper()
	h := httpmw.NewCandidateAuth(nil)(v1.CheckoutHandler(e.deps))
	req := candReq(t, http.MethodPost, "/billing/checkout", "cand_1", body)
	req.Header.Set("CF-IPCountry", "US")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func redirectOf(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var out struct {
		RedirectURL string `json:"redirect_url"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	return out.RedirectURL
}

// Upgrade starts the subscription checkout's payment once; a second tap
// reopens the same checkout, whose start is checkout's idempotent no-op
// (the same session, never a second one).
func TestCheckoutHandler_StartsSubscriptionPaymentOnUpgrade(t *testing.T) {
	e := newStartEnv(t)

	rec := e.checkout(t, `{"plan_id":"starter"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, startPayBase+"/c/sess1", redirectOf(t, rec))
	require.Equal(t, []string{"sess1"}, e.starter.started())

	rec = e.checkout(t, `{"plan_id":"starter"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, startPayBase+"/c/sess1", redirectOf(t, rec), "the open checkout is reused")
	require.Equal(t, []string{"sess1", "sess1"}, e.starter.started(), "the same session is started")
	require.Equal(t, 1, e.coll.n, "one billing subscription")
}

// A start that fails changes nothing for the payer: the page URL comes back.
func TestCheckoutHandler_StartFailureKeepsThePage(t *testing.T) {
	e := newStartEnv(t)
	e.starter.err = errors.New("checkout http 404: not_found")

	rec := e.checkout(t, `{"plan_id":"starter"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, startPayBase+"/c/sess1", redirectOf(t, rec))
	require.Equal(t, []string{"sess1"}, e.starter.started())
}

// Nothing is started when no checkout is opened.
func TestCheckoutHandler_NoStartWithoutAnOpenCheckout(t *testing.T) {
	cases := []struct {
		name     string
		arrange  func(*startEnv)
		wantCode int
	}{
		{"already subscribed", func(e *startEnv) {
			e.deps.Candidates = candidateRow("sub_x")
		}, http.StatusConflict},
		{"payment in progress", func(e *startEnv) {
			require.NoError(t, e.store.Create(context.Background(), billing.Checkout{
				PromptID: "old_sess", CandidateID: "cand_1", PlanID: "starter", Status: billing.StatusPending,
				Kind: billing.KindSubscription, Currency: "KES", RedirectURL: startPayBase + "/c/old_sess",
			}))
			e.coll.paid = true
		}, http.StatusConflict},
		{"billing fails", func(e *startEnv) { e.coll.failErr = errors.New("billing down") }, http.StatusBadGateway},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e := newStartEnv(t)
			tc.arrange(e)
			rec := e.checkout(t, `{"plan_id":"starter"}`)
			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			require.Empty(t, e.starter.started())
		})
	}
}
