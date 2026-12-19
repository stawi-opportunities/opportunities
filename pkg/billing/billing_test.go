package billing_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	paymentv1 "buf.build/gen/go/antinvestor/payment/protocolbuffers/go/v1"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// structFields builds a structpb.Struct from a flat string map for the
// payment provider's Extras field (e.g. redirect_url).
func structFields(m map[string]string) (*structpb.Struct, error) {
	fields := make(map[string]any, len(m))
	for k, v := range m {
		fields[k] = v
	}
	return structpb.NewStruct(fields)
}

// --- catalog -----------------------------------------------------------

func TestCatalog_MirrorsPlansTs(t *testing.T) {
	t.Parallel()
	c := billing.Catalog()
	require.Len(t, c, 2)
	byID := map[billing.PlanID]billing.Plan{}
	for _, p := range c {
		byID[p.ID] = p
	}
	require.Equal(t, 1100, byID[billing.PlanStarter].USDCents)
	require.Equal(t, 9700, byID[billing.PlanManaged].USDCents)
	_, hasPro := byID[billing.PlanPro]
	require.False(t, hasPro, "pro is no longer sold")
}

func TestPlanByID_And_Normalize(t *testing.T) {
	t.Parallel()
	_, ok := billing.PlanByID("pro")
	require.False(t, ok, "pro not in sellable catalog")
	_, ok = billing.PlanByID("managed")
	require.True(t, ok)
	_, ok = billing.PlanByID("free")
	require.False(t, ok)

	// Legacy pro checkouts map to managed.
	id, ok := billing.NormalizePlan("  Pro ")
	require.True(t, ok)
	require.Equal(t, billing.PlanManaged, id)

	_, ok = billing.NormalizePlan("free")
	require.False(t, ok)
}

// --- route selection ---------------------------------------------------

func TestRouteLabels(t *testing.T) {
	t.Parallel()
	// New checkouts name no provider; the retired Flutterwave label stays
	// readable for stored rows.
	require.Equal(t, billing.Route("CHECKOUT"), billing.RouteCheckout)
	require.Equal(t, billing.Route("FLUTTERWAVE"), billing.RouteFlutterwave)
}

// --- payment gateway adapter ------------------------------------------

type fakePayment struct {
	linkResp   *commonv1.StatusResponse
	promptResp *commonv1.StatusResponse
	statusResp *commonv1.StatusResponse
	// statusSequence lets short-poll tests return evolving statuses.
	statusSequence []*commonv1.StatusResponse
	statusCalls    int
	err            error

	sawLink    bool
	sawPrompt  bool
	lastPrompt *paymentv1.InitiatePromptRequest
	lastStatus *commonv1.StatusRequest
}

func (f *fakePayment) CreatePaymentLink(_ context.Context, _ *paymentv1.CreatePaymentLinkRequest) (*paymentv1.CreatePaymentLinkResponse, error) {
	f.sawLink = true
	if f.err != nil {
		return nil, f.err
	}
	return paymentv1.CreatePaymentLinkResponse_builder{Data: f.linkResp}.Build(), nil
}

func (f *fakePayment) InitiatePrompt(_ context.Context, req *paymentv1.InitiatePromptRequest) (*paymentv1.InitiatePromptResponse, error) {
	f.sawPrompt = true
	f.lastPrompt = req
	if f.err != nil {
		return nil, f.err
	}
	return paymentv1.InitiatePromptResponse_builder{Data: f.promptResp}.Build(), nil
}

func (f *fakePayment) Status(_ context.Context, req *commonv1.StatusRequest) (*commonv1.StatusResponse, error) {
	f.lastStatus = req
	f.statusCalls++
	if f.err != nil {
		return nil, f.err
	}
	if len(f.statusSequence) > 0 {
		idx := f.statusCalls - 1
		if idx >= len(f.statusSequence) {
			idx = len(f.statusSequence) - 1
		}
		return f.statusSequence[idx], nil
	}
	return f.statusResp, nil
}

func proPlan(t *testing.T) billing.Plan {
	t.Helper()
	// historical name; checkout tests use Managed (US$97).
	p, ok := billing.PlanByID(billing.PlanManaged)
	require.True(t, ok)
	return p
}

func TestPaymentGateway_CardRequiresHostedCheckout(t *testing.T) {
	t.Parallel()
	// Without the checkout service there is no fallback: nothing is
	// prompted directly and the checkout is refused.
	fp := &fakePayment{}
	g := billing.NewPaymentGateway(fp, billing.GatewayOptions{
		PublicSiteURL: "https://stawicv.com",
	})
	res, err := g.CreateCheckout(context.Background(), billing.CheckoutRequest{
		CandidateID: "cand_1", Plan: proPlan(t), Email: "a@b.co",
	})
	require.NoError(t, err)
	require.False(t, fp.sawPrompt)
	require.Equal(t, billing.StatusFailed, res.Status)
	require.Equal(t, billing.RouteCheckout, res.Route)
	require.Contains(t, res.Error, "CHECKOUT_SERVICE_URI")
}

func TestPaymentGateway_StatusMapping(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in   commonv1.STATUS
		want billing.Status
	}{
		{commonv1.STATUS_SUCCESSFUL, billing.StatusPaid},
		{commonv1.STATUS_FAILED, billing.StatusFailed},
		{commonv1.STATUS_QUEUED, billing.StatusPending},
		{commonv1.STATUS_IN_PROCESS, billing.StatusPending},
		{commonv1.STATUS_UNKNOWN, billing.StatusPending},
	}
	for _, tc := range cases {
		fp := &fakePayment{statusResp: commonv1.StatusResponse_builder{
			Id: "p", Status: tc.in, ExternalId: "sub-9",
		}.Build()}
		g := billing.NewPaymentGateway(fp, billing.GatewayOptions{})
		got, err := g.CheckoutStatus(context.Background(), "p")
		require.NoError(t, err)
		require.Equal(t, tc.want, got.Status)
		require.Equal(t, "sub-9", got.SubscriptionID)
		// Status requests must carry entity_type=prompt for service-payment.
		require.Equal(t, "prompt", fp.lastStatus.GetExtras().GetFields()["entity_type"].GetStringValue())
	}
}

func TestPaymentGateway_StatusReadsCheckoutURL(t *testing.T) {
	t.Parallel()
	fields, err := structFields(map[string]string{"checkout_url": "https://polar.sh/c/1"})
	require.NoError(t, err)
	fp := &fakePayment{statusResp: commonv1.StatusResponse_builder{
		Id: "p", Status: commonv1.STATUS_IN_PROCESS, Extras: fields,
	}.Build()}
	g := billing.NewPaymentGateway(fp, billing.GatewayOptions{})
	got, err := g.CheckoutStatus(context.Background(), "p")
	require.NoError(t, err)
	require.Equal(t, "https://polar.sh/c/1", got.RedirectURL)
}

func TestPaymentGateway_HostedCheckoutPreferred(t *testing.T) {
	t.Parallel()
	// When CheckoutService is configured, open pay.stawi.org instead of FW multipay.
	fc := &fakeCheckout{
		create: billing.CreateHostedSessionResult{
			Ref:     "sess_abc",
			PageURL: "https://pay.stawi.org/c/sess_abc",
		},
	}
	fp := &fakePayment{}
	g := billing.NewPaymentGatewayWithCheckout(fp, fc, billing.GatewayOptions{
		PublicSiteURL: "https://stawicv.com",
	})
	res, err := g.CreateCheckout(context.Background(), billing.CheckoutRequest{
		CandidateID: "cand_h",
		ProfileID:   "prof_platform_1",
		Plan:        proPlan(t),
		Email:       "h@b.co",
		Phone:       "254700000000",
	})
	require.NoError(t, err)
	require.False(t, fp.sawPrompt, "must not InitiatePrompt when hosted checkout succeeds")
	require.Equal(t, billing.StatusRedirect, res.Status)
	require.Equal(t, billing.RouteCheckout, res.Route, "a new checkout names no provider")
	require.Equal(t, "https://pay.stawi.org/c/sess_abc", res.RedirectURL)
	require.True(t, strings.HasPrefix(res.PromptID, "chk_"), "ledger/return/poll key must be minted chk_* order_ref")
	require.Equal(t, fc.last.OrderRef, res.PromptID, "OrderRef and PromptID must match")
	require.Equal(t, []string{"card"}, fc.last.Methods)
	// Platform profile id is what checkout uses for GetById (contacts + au_name).
	require.Equal(t, "prof_platform_1", fc.last.ProfileID)
	// The browser comes back to the public site (PUBLIC_SITE_URL), not to pay.
	ret, err := url.Parse(fc.last.ReturnURL)
	require.NoError(t, err)
	require.Equal(t, "https", ret.Scheme)
	require.Equal(t, "stawicv.com", ret.Host)
	require.Equal(t, "/dashboard/", ret.Path)
	require.Equal(t, "success", ret.Query().Get("billing"))
	require.Equal(t, res.PromptID, ret.Query().Get("prompt_id"))
}

// A job post returns to the post-a-job page (which polls the payment) and
// is charged its exact catalog price, jobs × length, as one one-time
// payment. The session names no processor product: product_id is the card
// processor's key, and the processor charges the session's amount.
func TestPaymentGateway_HostedCheckout_PostingProduct(t *testing.T) {
	t.Parallel()
	cases := []struct {
		id     billing.PlanID
		amount string
	}{
		{"post_30d", "13.00"},
		{"post_90d", "39.00"},
		{"post_30d_x3", "39.00"},
		{"post_14d_x5", "35.00"},
		{"post_60d_x10", "260.00"},
	}
	for _, tc := range cases {
		t.Run(string(tc.id), func(t *testing.T) {
			t.Parallel()
			fc := &fakeCheckout{create: billing.CreateHostedSessionResult{Ref: "sess_p", PageURL: "https://pay.stawi.org/c/sess_p"}}
			g := billing.NewPaymentGatewayWithCheckout(nil, fc, billing.GatewayOptions{PublicSiteURL: "https://stawicv.com"})
			product, ok := billing.PostingProductByID(tc.id)
			require.True(t, ok)
			res, err := g.CreateCheckout(context.Background(), billing.CheckoutRequest{
				CandidateID: "poster_1", ProfileID: "poster_1", Plan: product.Plan,
			})
			require.NoError(t, err)
			require.Equal(t, billing.StatusRedirect, res.Status)
			require.Equal(t, tc.amount, fc.last.Amount)
			require.Equal(t, "USD", fc.last.Currency)
			require.Equal(t, []string{"card"}, fc.last.Methods, "the same methods as every checkout")
			require.Equal(t, "one_time", fc.last.Metadata["product"])
			require.Equal(t, string(tc.id), fc.last.Metadata["plan_id"])
			require.Equal(t, "job_post", fc.last.Metadata["product_id"], "the kind of item, charged by amount")
			require.Equal(t, "https://stawicv.com/post-job/?payment="+res.PromptID, fc.last.ReturnURL)
		})
	}
}

func TestPaymentGateway_HostedCheckout_ProfileIDFallsBackToCandidate(t *testing.T) {
	fc := &fakeCheckout{
		create: billing.CreateHostedSessionResult{
			Ref: "sess_x", PageURL: "https://pay.stawi.org/c/sess_x",
		},
	}
	g := billing.NewPaymentGatewayWithCheckout(&fakePayment{}, fc, billing.GatewayOptions{
		PublicSiteURL: "https://stawicv.com",
	})
	_, err := g.CreateCheckout(context.Background(), billing.CheckoutRequest{
		CandidateID: "jwt_sub_as_profile", Plan: proPlan(t),
	})
	require.NoError(t, err)
	require.Equal(t, "jwt_sub_as_profile", fc.last.ProfileID)
}

type fakeCheckout struct {
	create billing.CreateHostedSessionResult
	last   billing.CreateHostedSessionRequest
	err    error
}

func (f *fakeCheckout) CreateSession(_ context.Context, req billing.CreateHostedSessionRequest) (billing.CreateHostedSessionResult, error) {
	f.last = req
	if f.err != nil {
		return billing.CreateHostedSessionResult{}, f.err
	}
	return f.create, nil
}

func (f *fakeCheckout) GetSession(_ context.Context, ref string) (billing.HostedSessionStatus, error) {
	return billing.HostedSessionStatus{Ref: ref, Status: "pending"}, nil
}

func TestEntitlementsFor(t *testing.T) {
	starter := billing.EntitlementsFor(billing.PlanStarter)
	require.Equal(t, 30, starter.InvokeDailyLimit)
	require.Equal(t, 0, starter.DailyCap)
	require.Equal(t, 0, starter.WeeklyCap)
	require.False(t, starter.AutoApply)

	// Legacy pro inherits managed entitlements (invoke limit, unlimited rows).
	// AutoApply stays false until real apply automation ships.
	pro := billing.EntitlementsFor(billing.PlanPro)
	require.Equal(t, 100, pro.InvokeDailyLimit)
	require.Equal(t, 0, pro.WeeklyCap)
	require.False(t, pro.AutoApply)

	managed := billing.EntitlementsFor(billing.PlanManaged)
	require.Equal(t, 100, managed.InvokeDailyLimit)
	require.Equal(t, 0, managed.WeeklyCap)
	require.False(t, managed.AutoApply)

	// Unknown / free → proof invoke limit (value before pay); unlimited match rows.
	unknown := billing.EntitlementsFor(billing.PlanID("free"))
	require.Equal(t, 1, unknown.InvokeDailyLimit)
	require.Equal(t, 0, unknown.DailyCap)
	require.Equal(t, 0, unknown.WeeklyCap)
	require.False(t, unknown.AutoApply)
}

func TestNopGateway(t *testing.T) {
	t.Parallel()
	_, err := billing.NopGateway{}.CreateCheckout(context.Background(), billing.CheckoutRequest{})
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable)
	st, err := billing.NopGateway{}.CheckoutStatus(context.Background(), "x")
	require.NoError(t, err)
	require.Equal(t, billing.StatusPending, st.Status)
}

// --- activator (idempotent flip) --------------------------------------

type fakeStore struct {
	rows       map[string]billing.Checkout
	claims     map[string]bool
	attempts   int
	released   int
	stuck      int64
	superseded int64
	unrefunded map[string]int64
	outcomes   map[string]string
}

func newFakeStore() *fakeStore { return &fakeStore{rows: map[string]billing.Checkout{}} }

func (s *fakeStore) GetByPromptID(_ context.Context, id string) (billing.Checkout, error) {
	c, ok := s.rows[id]
	if !ok {
		return billing.Checkout{}, billing.ErrNotFound
	}
	return c, nil
}

// ResolveStatus mirrors Store.ResolveStatus's transition rules.
func (s *fakeStore) ResolveStatus(_ context.Context, id string, status billing.Status, subID, errMsg string) (billing.Checkout, bool, error) {
	c, ok := s.rows[id]
	if !ok {
		return billing.Checkout{}, false, billing.ErrNotFound
	}
	if !billing.CanTransition(c.Status, status) {
		return c, false, nil
	}
	c.Status = status
	if subID != "" {
		c.SubscriptionID = subID
	}
	c.Error = errMsg
	s.rows[id] = c
	return c, true, nil
}

func (s *fakeStore) MarkActivated(_ context.Context, id, outcome string) error {
	c := s.rows[id]
	if c.ActivatedAt == nil {
		now := time.Now()
		c.ActivatedAt = &now
	}
	s.rows[id] = c
	if s.outcomes == nil {
		s.outcomes = map[string]string{}
	}
	if s.outcomes[id] == "" {
		s.outcomes[id] = outcome
	}
	delete(s.claims, id)
	return nil
}

// ClaimActivation mirrors Store.ClaimActivation: paid, unactivated, no claim.
func (s *fakeStore) ClaimActivation(_ context.Context, id string) (billing.ActivationClaim, bool, error) {
	if s.claims == nil {
		s.claims = map[string]bool{}
	}
	c := s.rows[id]
	if c.Status != billing.StatusPaid || c.ActivatedAt != nil || s.claims[id] {
		return billing.ActivationClaim{}, false, nil
	}
	s.claims[id] = true
	s.attempts++
	return billing.ActivationClaim{At: time.Now()}, true, nil
}

func (s *fakeStore) ReleaseActivation(_ context.Context, id string, _ billing.ActivationClaim, _ error) error {
	delete(s.claims, id)
	s.released++
	return nil
}

// HasNewerActivatedSubscription mirrors the store: another subscription
// checkout activated (not superseded) after c was paid.
func (s *fakeStore) HasNewerActivatedSubscription(_ context.Context, c billing.Checkout) (bool, error) {
	paidAt := c.CreatedAt
	if c.PaidAt != nil {
		paidAt = *c.PaidAt
	}
	for _, o := range s.rows {
		if o.CandidateID == c.CandidateID && o.PromptID != c.PromptID && o.ActivatedAt != nil &&
			s.outcomes[o.PromptID] != billing.OutcomeSuperseded &&
			newerPaid(o).After(paidAt) && !billing.IsOneTimeProduct(billing.PlanID(o.PlanID)) {
			return true, nil
		}
	}
	return false, nil
}

func newerPaid(o billing.Checkout) time.Time {
	if o.PaidAt != nil {
		return *o.PaidAt
	}
	return *o.ActivatedAt
}

func (s *fakeStore) CountStuckActivations(context.Context) (int64, error) { return s.stuck, nil }

func (s *fakeStore) CountSupersededSince(context.Context, time.Time) (int64, error) {
	return s.superseded, nil
}

func (s *fakeStore) CountUnrefunded(_ context.Context, outcome string) (int64, error) {
	return s.unrefunded[outcome], nil
}

func (s *fakeStore) ListPending(_ context.Context, limit int) ([]billing.Checkout, error) {
	return s.list(limit, func(c billing.Checkout) bool { return c.Status == billing.StatusPending }), nil
}

func (s *fakeStore) ListPaidUnactivated(_ context.Context, limit int) ([]billing.Checkout, error) {
	return s.list(limit, func(c billing.Checkout) bool {
		return c.Status == billing.StatusPaid && c.ActivatedAt == nil
	}), nil
}

func (s *fakeStore) ListRecentlyFailed(_ context.Context, since time.Time, limit int) ([]billing.Checkout, error) {
	return s.list(limit, func(c billing.Checkout) bool {
		return c.Status == billing.StatusFailed && !c.CreatedAt.Before(since)
	}), nil
}

func (s *fakeStore) TouchChecked(_ context.Context, id string) error {
	c := s.rows[id]
	c.UpdatedAt = time.Now()
	s.rows[id] = c
	return nil
}

func (s *fakeStore) list(limit int, keep func(billing.Checkout) bool) []billing.Checkout {
	out := []billing.Checkout{}
	for _, c := range s.rows {
		if keep(c) {
			out = append(out, c)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

type fakeActivator struct {
	holds    string // subscription id the candidate already holds
	calls    int
	changed  bool
	lastSub  string
	lastCID  string
	lastPlan string
	err      error
}

func (a *fakeActivator) HoldsSubscription(_ context.Context, _ string, subID string) (bool, error) {
	return subID != "" && subID == a.holds, nil
}

func (a *fakeActivator) ActivateSubscription(_ context.Context, candidateID, subID, planID string) (bool, error) {
	a.calls++
	a.lastPlan = planID
	a.lastCID = candidateID
	a.lastSub = subID
	if a.err != nil {
		return false, a.err
	}
	// Simulate idempotency: first call changes, subsequent ones don't.
	changed := a.changed
	a.changed = false
	return changed, nil
}

func TestActivator_PaidFlipsCandidateOnce(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_1"] = billing.Checkout{PromptID: "chk_1", CandidateID: "cand_x", PlanID: "pro", Status: billing.StatusPending}
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs)

	require.NoError(t, act.Activate(context.Background(), "chk_1", billing.StatusPaid, "sub-77", ""))
	require.Equal(t, billing.StatusPaid, store.rows["chk_1"].Status)
	require.Equal(t, 1, subs.calls)
	require.Equal(t, "cand_x", subs.lastCID)
	require.Equal(t, "chk_1", subs.lastSub, "the prompt id keys the grant, not the provider id")

	require.NotNil(t, store.rows["chk_1"].ActivatedAt)

	// Re-fire (double webhook or replayed body): no second grant.
	require.NoError(t, act.Activate(context.Background(), "chk_1", billing.StatusPaid, "sub-77", ""))
	require.Equal(t, 1, subs.calls)
}

func TestActivator_LateFailedDoesNotOverwritePaid(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_p"] = billing.Checkout{PromptID: "chk_p", CandidateID: "cand", PlanID: "pro", Status: billing.StatusPending}
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs)

	require.NoError(t, act.Activate(context.Background(), "chk_p", billing.StatusPaid, "s", ""))
	require.NoError(t, act.Activate(context.Background(), "chk_p", billing.StatusFailed, "", "late failure"))
	require.Equal(t, billing.StatusPaid, store.rows["chk_p"].Status)
	require.Empty(t, store.rows["chk_p"].Error)
}

func TestActivator_PaidAfterFailedIsHonoured(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_f"] = billing.Checkout{PromptID: "chk_f", CandidateID: "cand", PlanID: "pro", Status: billing.StatusFailed}
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs)

	require.NoError(t, act.Activate(context.Background(), "chk_f", billing.StatusPaid, "s", ""))
	require.Equal(t, billing.StatusPaid, store.rows["chk_f"].Status)
	require.Equal(t, 1, subs.calls)
}

func TestActivator_RetriesActivationThatFailedAfterPaid(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_r"] = billing.Checkout{PromptID: "chk_r", CandidateID: "cand", PlanID: "pro", Status: billing.StatusPending}
	subs := &fakeActivator{changed: true, err: errors.New("db blip")}
	act := billing.NewActivator(store, subs)

	require.Error(t, act.Activate(context.Background(), "chk_r", billing.StatusPaid, "s", ""))
	require.Equal(t, billing.StatusPaid, store.rows["chk_r"].Status)
	require.Nil(t, store.rows["chk_r"].ActivatedAt)

	subs.err = nil
	require.NoError(t, act.Activate(context.Background(), "chk_r", billing.StatusPaid, "s", ""))
	require.Equal(t, 2, subs.calls)
	require.NotNil(t, store.rows["chk_r"].ActivatedAt)
}

func TestActivator_ClaimHeldElsewhereRunsNoSideEffects(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk"] = billing.Checkout{PromptID: "chk", CandidateID: "c", PlanID: "pro", Status: billing.StatusPaid}
	store.claims = map[string]bool{"chk": true} // e.g. the status poll is mid-activation
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs)

	require.NoError(t, act.Activate(context.Background(), "chk", billing.StatusPaid, "s", ""))
	require.Equal(t, 0, subs.calls)
	require.Nil(t, store.rows["chk"].ActivatedAt, "the claim holder records activation, not us")
}

func TestActivator_OneTimeFulfilledOnceAcrossDuplicateCalls(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["rep"] = billing.Checkout{PromptID: "rep", CandidateID: "c", PlanID: string(billing.ProductATSReport), Status: billing.StatusPending}
	ful := &countingFulfiller{}
	act := billing.NewActivator(store, &fakeActivator{}).WithOneTimeFulfiller(ful)

	for i := 0; i < 3; i++ { // status poll, webhook, reconciler
		require.NoError(t, act.Activate(context.Background(), "rep", billing.StatusPaid, "", ""))
	}
	require.Equal(t, 1, ful.calls)
}

func TestActivator_OlderCheckoutDoesNotDowngradeNewerPlan(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	now := time.Now()
	paidOld := now.Add(-2 * time.Hour) // starter paid, activation failed
	store.rows["old"] = billing.Checkout{PromptID: "old", CandidateID: "c", PlanID: "starter", Status: billing.StatusPaid, CreatedAt: now.Add(-3 * time.Hour), PaidAt: &paidOld}
	store.rows["new"] = billing.Checkout{PromptID: "new", CandidateID: "c", PlanID: "pro", Status: billing.StatusPaid, CreatedAt: now.Add(-time.Hour), ActivatedAt: &now}
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs)

	require.NoError(t, act.Activate(context.Background(), "old", billing.StatusPaid, "sub-old", ""))
	// Passes stack: the older payment still buys its month, but must not
	// switch the plan back from the pro bought after it.
	require.Equal(t, 1, subs.calls)
	require.Equal(t, "", subs.lastPlan, "plan left as the newer purchase set it")
	require.Equal(t, "old", subs.lastSub)
	require.NotNil(t, store.rows["old"].ActivatedAt)
	require.Equal(t, billing.OutcomeApplied, store.outcomes["old"])
}

// Reviewer scenario: the user abandons a Pro checkout, buys Starter, then pays
// the old Pro link. Pro was paid last, so it must be applied.
func TestActivator_PayingAnOlderCheckoutLinkLastStillApplies(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	now := time.Now()
	starterActivated := now.Add(-time.Hour)
	store.rows["pro"] = billing.Checkout{PromptID: "pro", CandidateID: "c", PlanID: "pro", Status: billing.StatusPending, CreatedAt: now.Add(-48 * time.Hour)}
	store.rows["starter"] = billing.Checkout{PromptID: "starter", CandidateID: "c", PlanID: "starter", Status: billing.StatusPaid, CreatedAt: now.Add(-2 * time.Hour), ActivatedAt: &starterActivated}
	paidNow := now
	row := store.rows["pro"]
	row.PaidAt = &paidNow
	store.rows["pro"] = row
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs)

	require.NoError(t, act.Activate(context.Background(), "pro", billing.StatusPaid, "sub-pro", ""))
	require.Equal(t, 1, subs.calls)
	require.Equal(t, billing.OutcomeApplied, store.outcomes["pro"])
}

// The status poll passes its HTTP request context; a disconnect after the
// side effects must not leave the activation unrecorded.
func TestActivator_CancelledCallerContextStillRecordsActivation(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["rep"] = billing.Checkout{PromptID: "rep", CandidateID: "c", PlanID: string(billing.ProductATSReport), Status: billing.StatusPaid}
	ctx, cancel := context.WithCancel(context.Background())
	ful := &cancellingFulfiller{cancel: cancel}
	act := billing.NewActivator(store, &fakeActivator{}).WithOneTimeFulfiller(ful)

	require.NoError(t, act.Activate(ctx, "rep", billing.StatusPaid, "", ""))
	require.NotNil(t, store.rows["rep"].ActivatedAt)
	require.NoError(t, ful.sawCtxErr, "fulfilment ran on a context detached from the caller")
}

type cancellingFulfiller struct {
	cancel    context.CancelFunc
	sawCtxErr error
}

func (f *cancellingFulfiller) FulfillOneTime(ctx context.Context, _, _, _ string) error {
	f.cancel() // the browser disconnects mid-request
	f.sawCtxErr = ctx.Err()
	return nil
}

func TestActivator_NewerOneTimePurchaseDoesNotBlockSubscription(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	now := time.Now()
	store.rows["sub"] = billing.Checkout{PromptID: "sub", CandidateID: "c", PlanID: "pro", Status: billing.StatusPending, CreatedAt: now.Add(-time.Hour)}
	store.rows["rep"] = billing.Checkout{PromptID: "rep", CandidateID: "c", PlanID: string(billing.ProductATSReport), Status: billing.StatusPaid, CreatedAt: now, ActivatedAt: &now}
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs)

	require.NoError(t, act.Activate(context.Background(), "sub", billing.StatusPaid, "s", ""))
	require.Equal(t, 1, subs.calls)
}

func TestActivator_RetrySkipsWhenSubscriptionAlreadyHeld(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	// Paid by the previous release, which never recorded activated_at.
	store.rows["chk"] = billing.Checkout{PromptID: "chk", CandidateID: "c", PlanID: "pro", Status: billing.StatusPaid, SubscriptionID: "sub-1"}
	subs := &fakeActivator{changed: true, holds: "sub-1"}
	act := billing.NewActivator(store, subs)

	require.NoError(t, act.Activate(context.Background(), "chk", billing.StatusPaid, "", ""))
	require.Equal(t, 0, subs.calls, "re-activating would clear a later cancellation")
	require.NotNil(t, store.rows["chk"].ActivatedAt)
}

func TestActivator_FailureReleasesClaimForRetry(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk"] = billing.Checkout{PromptID: "chk", CandidateID: "c", PlanID: "pro", Status: billing.StatusPending}
	subs := &fakeActivator{err: errors.New("db blip")}
	act := billing.NewActivator(store, subs)

	require.Error(t, act.Activate(context.Background(), "chk", billing.StatusPaid, "s", ""))
	require.Equal(t, 1, store.released)
	require.False(t, store.claims["chk"], "claim released so a retry can run")
}

func TestReconciler_ReportsStuckAndSupersededActivations(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.stuck = 2
	store.superseded = 1
	store.unrefunded = map[string]int64{billing.OutcomeDuplicateSubscription: 3, billing.OutcomeRefundDue: 4}
	rec := billing.NewReconciler(store, &fakeGateway{}, billing.NewActivator(store, &fakeActivator{}), 10)
	res, err := rec.Run(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 2, res.StuckActivations)
	require.EqualValues(t, 1, res.SupersededLast24h)
	require.EqualValues(t, 3, res.DuplicateSubscriptionsUnrefunded)
	require.EqualValues(t, 4, res.RefundsDue)
}

type countingFulfiller struct{ calls int }

func (f *countingFulfiller) FulfillOneTime(context.Context, string, string, string) error {
	f.calls++
	return nil
}

func TestReconciler_RetriesPaidButUnactivated(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["u"] = billing.Checkout{PromptID: "u", CandidateID: "c1", PlanID: "pro", Status: billing.StatusPaid}
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs)
	rec := billing.NewReconciler(store, &fakeGateway{}, act, 100)

	res, err := rec.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, res.Activated)
	require.Equal(t, 1, subs.calls)
	require.NotNil(t, store.rows["u"].ActivatedAt)
}

func TestActivator_FailedRecordsNoFlip(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_2"] = billing.Checkout{PromptID: "chk_2", CandidateID: "cand_y", Status: billing.StatusPending}
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs)

	require.NoError(t, act.Activate(context.Background(), "chk_2", billing.StatusFailed, "", "card declined"))
	require.Equal(t, billing.StatusFailed, store.rows["chk_2"].Status)
	require.Equal(t, 0, subs.calls)
}

func TestActivator_UnknownPromptIsIgnored(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	subs := &fakeActivator{}
	act := billing.NewActivator(store, subs)
	require.NoError(t, act.Activate(context.Background(), "nope", billing.StatusPaid, "s", ""))
	require.Equal(t, 0, subs.calls)
}

func TestActivator_NonTerminalIsNoop(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_3"] = billing.Checkout{PromptID: "chk_3", Status: billing.StatusPending}
	subs := &fakeActivator{}
	act := billing.NewActivator(store, subs)
	require.NoError(t, act.Activate(context.Background(), "chk_3", billing.StatusPending, "", ""))
	require.Equal(t, billing.StatusPending, store.rows["chk_3"].Status)
	require.Equal(t, 0, subs.calls)
}

// --- reconciler --------------------------------------------------------

type fakeGateway struct {
	statuses map[string]billing.StatusResult
	err      error
}

func (g *fakeGateway) CreateCheckout(_ context.Context, _ billing.CheckoutRequest) (billing.CheckoutResult, error) {
	return billing.CheckoutResult{}, nil
}

func (g *fakeGateway) CheckoutStatus(_ context.Context, id string) (billing.StatusResult, error) {
	if g.err != nil {
		return billing.StatusResult{}, g.err
	}
	return g.statuses[id], nil
}

func TestReconciler_ActivatesConfirmedPending(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["a"] = billing.Checkout{PromptID: "a", CandidateID: "c1", Status: billing.StatusPending}
	store.rows["b"] = billing.Checkout{PromptID: "b", CandidateID: "c2", Status: billing.StatusPending}
	store.rows["c"] = billing.Checkout{PromptID: "c", CandidateID: "c3", Status: billing.StatusPending}
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs)
	gw := &fakeGateway{statuses: map[string]billing.StatusResult{
		"a": {Status: billing.StatusPaid, SubscriptionID: "s-a"},
		"b": {Status: billing.StatusFailed, Error: "x"},
		"c": {Status: billing.StatusPending},
	}}
	rec := billing.NewReconciler(store, gw, act, 100)

	res, err := rec.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, 3, res.Examined)
	require.Equal(t, 1, res.Activated)
	require.Equal(t, 1, res.Failed)
	require.Equal(t, 0, res.Errors)
	require.Equal(t, billing.StatusPaid, store.rows["a"].Status)
	require.Equal(t, billing.StatusFailed, store.rows["b"].Status)
	require.Equal(t, billing.StatusPending, store.rows["c"].Status)
}

func TestReconciler_GatewayErrorCountsButContinues(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["a"] = billing.Checkout{PromptID: "a", CandidateID: "c1", Status: billing.StatusPending}
	subs := &fakeActivator{changed: true}
	act := billing.NewActivator(store, subs)
	gw := &fakeGateway{err: errors.New("provider down")}
	rec := billing.NewReconciler(store, gw, act, 100)

	res, err := rec.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, res.Examined)
	require.Equal(t, 1, res.Errors)
	require.Equal(t, 0, res.Activated)
}

// A hosted session that expired on our side (checkout marked failed) can
// still settle at the provider. The reconciler re-polls failed checkouts for
// LatePaymentWindow and grants the pass when the payment turns up.
func TestReconciler_GrantsLatePaymentOnFailedCheckout(t *testing.T) {
	t.Parallel()
	now := time.Now()
	store := newFakeStore()
	store.rows["late"] = billing.Checkout{PromptID: "late", CandidateID: "c1", PlanID: "starter", Status: billing.StatusFailed, CreatedAt: now.Add(-3 * time.Hour)}
	// The card provider's page takes payment for 24 hours from its opening,
	// up to 30 minutes after the checkout was created.
	store.rows["last"] = billing.Checkout{PromptID: "last", CandidateID: "c4", PlanID: "starter", Status: billing.StatusFailed, CreatedAt: now.Add(-24*time.Hour - 20*time.Minute)}
	store.rows["dead"] = billing.Checkout{PromptID: "dead", CandidateID: "c2", PlanID: "starter", Status: billing.StatusFailed, CreatedAt: now.Add(-time.Hour)}
	store.rows["old"] = billing.Checkout{PromptID: "old", CandidateID: "c3", PlanID: "starter", Status: billing.StatusFailed, CreatedAt: now.Add(-billing.LatePaymentWindow - time.Minute)}
	subs := &fakeActivator{changed: true}
	gw := &fakeGateway{statuses: map[string]billing.StatusResult{
		"late": {Status: billing.StatusPaid, SubscriptionID: "s-late"},
		"last": {Status: billing.StatusPaid, SubscriptionID: "s-last"},
		"dead": {Status: billing.StatusFailed},
		"old":  {Status: billing.StatusPaid, SubscriptionID: "s-old"},
	}}
	rec := billing.NewReconciler(store, gw, billing.NewActivator(store, subs), 100)

	res, err := rec.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, 2, res.LatePaid)
	require.Equal(t, 2, res.Activated)
	for _, id := range []string{"late", "last"} {
		require.Equal(t, billing.StatusPaid, store.rows[id].Status, id)
		require.NotNil(t, store.rows[id].ActivatedAt, id)
	}
	require.Contains(t, map[string]string{"c1": "late", "c4": "last"}, subs.lastCID)
	require.Equal(t, map[string]string{"c1": "late", "c4": "last"}[subs.lastCID], subs.lastSub, "the prompt id keys the grant")
	require.Equal(t, billing.StatusFailed, store.rows["dead"].Status)
	require.False(t, store.rows["dead"].UpdatedAt.IsZero(), "a still-failed checkout is touched so polling rotates")
	require.Equal(t, billing.StatusFailed, store.rows["old"].Status, "outside the window: not re-polled")

	// The next sweep does not grant again.
	res, err = rec.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, 0, res.LatePaid)
	require.Equal(t, 2, subs.calls)
}

// A checkout the pending sweep just found failed is not polled twice in one run.
func TestReconciler_DoesNotRepollJustFailedCheckout(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["a"] = billing.Checkout{PromptID: "a", CandidateID: "c1", Status: billing.StatusPending, CreatedAt: time.Now()}
	gw := &countingGateway{status: billing.StatusResult{Status: billing.StatusFailed}}
	rec := billing.NewReconciler(store, gw, billing.NewActivator(store, &fakeActivator{}), 100)
	res, err := rec.Run(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, res.Failed)
	require.Equal(t, 1, gw.calls)
}

type countingGateway struct {
	status billing.StatusResult
	calls  int
}

func (g *countingGateway) CreateCheckout(context.Context, billing.CheckoutRequest) (billing.CheckoutResult, error) {
	return billing.CheckoutResult{}, nil
}

func (g *countingGateway) CheckoutStatus(context.Context, string) (billing.StatusResult, error) {
	g.calls++
	return g.status, nil
}

// Activation is idempotent per subscription id. When the provider reports
// none, the checkout's prompt id stands in, so a second purchase is never
// taken for a replay of the first.
func TestActivator_PromptIDKeysGrantWithoutProviderID(t *testing.T) {
	t.Parallel()
	store := newFakeStore()
	store.rows["chk_9"] = billing.Checkout{PromptID: "chk_9", CandidateID: "cand_x", PlanID: "starter", Status: billing.StatusPending}
	subs := &fakeActivator{changed: true}
	require.NoError(t, billing.NewActivator(store, subs).Activate(context.Background(), "chk_9", billing.StatusPaid, "", ""))
	require.Equal(t, "chk_9", subs.lastSub)
}

// A local-currency checkout links card in USD for the hosted page where the
// payer's country may pay that way; USD checkouts, job posts and countries
// not offered USD carry none.
func TestPaymentGateway_HostedCheckout_CardAlternative(t *testing.T) {
	t.Parallel()
	post, ok := billing.PostingProductByID("post_14d_x5")
	require.True(t, ok)
	tests := []struct {
		name     string
		plan     billing.Plan
		country  string
		currency string
		want     bool
	}{
		{name: "KES CV report", plan: billing.ATSReportProduct(), country: "KE", want: true},
		{name: "the same report in USD", plan: billing.ATSReportProduct(), country: "KE", currency: "USD"},
		{name: "Nigeria is offered card in USD", plan: billing.ATSReportProduct(), country: "NG", want: true},
		{name: "South Africa pays USD already", plan: billing.ATSReportProduct(), country: "ZA"},
		{name: "job posts use the post page", plan: post.Plan, country: "KE"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fc := &fakeCheckout{create: billing.CreateHostedSessionResult{Ref: "sess_a", PageURL: "https://pay.stawi.org/c/sess_a"}}
			g := billing.NewPaymentGatewayWithCheckout(nil, fc, billing.GatewayOptions{PublicSiteURL: "https://stawicv.com"})
			res, err := g.CreateCheckout(context.Background(), billing.CheckoutRequest{
				CandidateID: "cand_1", Plan: tt.plan, Country: tt.country, Price: priceIn(t, tt.plan, tt.country, tt.currency),
			})
			require.NoError(t, err)
			if !tt.want {
				require.Empty(t, fc.last.Alternatives)
				return
			}
			require.Len(t, fc.last.Alternatives, 1)
			alt := fc.last.Alternatives[0]
			require.Equal(t, "card", alt.MethodType)
			require.Equal(t, "Pay by card in USD (US$7)", alt.Label)
			require.Equal(t, "https://stawicv.com/dashboard/?checkout_alternative=card&checkout_ref="+res.PromptID, alt.URL)
		})
	}
}
