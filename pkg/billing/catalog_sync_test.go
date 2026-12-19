package billing_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"testing"
	"time"

	billingv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/v1"
	"connectrpc.com/connect/v2"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// fakeCatalog is an in-memory BillingService catalog.
type fakeCatalog struct {
	mu         sync.Mutex
	n          int
	versions   map[string]*billingv1.CatalogVersion
	plans      []*billingv1.CreatePlanRequest
	components []*billingv1.CreateComponentRequest
	tiers      []*billingv1.CreateTierRequest
	publishes  int
}

func newFakeCatalog() *fakeCatalog {
	return &fakeCatalog{versions: map[string]*billingv1.CatalogVersion{}}
}

func (f *fakeCatalog) id(prefix string) string {
	f.n++
	return fmt.Sprintf("%s%d", prefix, f.n)
}

func (f *fakeCatalog) CreateCatalogVersion(_ context.Context, req *billingv1.CreateCatalogVersionRequest) (*billingv1.CreateCatalogVersionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cv := &billingv1.CatalogVersion{Id: f.id("cv"), CatalogId: req.GetCatalogId(), Currency: req.GetCurrency()}
	f.versions[cv.GetId()] = cv
	return &billingv1.CreateCatalogVersionResponse{Data: cv}, nil
}

func (f *fakeCatalog) GetCatalogVersion(_ context.Context, req *billingv1.GetCatalogVersionRequest) (*billingv1.GetCatalogVersionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	cv, ok := f.versions[req.GetId()]
	if !ok {
		return nil, connect.NewError(connect.CodeNotFound, "no version "+req.GetId())
	}
	return &billingv1.GetCatalogVersionResponse{Data: cv}, nil
}

func (f *fakeCatalog) PublishCatalogVersion(_ context.Context, req *billingv1.PublishCatalogVersionRequest) (*billingv1.PublishCatalogVersionResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.publishes++
	cv := f.versions[req.GetId()]
	cv.PublishedAt = timestamppb.Now()
	cv.EffectiveAt = req.GetEffectiveAt()
	return &billingv1.PublishCatalogVersionResponse{Data: cv}, nil
}

func (f *fakeCatalog) CreatePlan(_ context.Context, req *billingv1.CreatePlanRequest) (*billingv1.CreatePlanResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.plans = append(f.plans, req)
	return &billingv1.CreatePlanResponse{Data: &billingv1.Plan{Id: f.id("plan"), CatalogVersionId: req.GetCatalogVersionId(),
		ExternalId: req.GetExternalId()}}, nil
}

func (f *fakeCatalog) CreateComponent(_ context.Context, req *billingv1.CreateComponentRequest) (*billingv1.CreateComponentResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.components = append(f.components, req)
	return &billingv1.CreateComponentResponse{Data: &billingv1.Component{Id: f.id("comp"), PlanId: req.GetPlanId()}}, nil
}

func (f *fakeCatalog) CreateTier(_ context.Context, req *billingv1.CreateTierRequest) (*billingv1.CreateTierResponse, error) {
	// Mirrors service-billing: tiers.lower_bound and tiers.unit_price are NOT NULL.
	if req.GetLowerBound() == nil || req.GetUnitPrice() == nil {
		return nil, connect.NewError(connect.CodeInternal, "null value in a NOT NULL column of relation \"tiers\"")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tiers = append(f.tiers, req)
	return &billingv1.CreateTierResponse{Data: &billingv1.Tier{Id: f.id("tier")}}, nil
}

func TestSyncCatalog_PublishesOneFlatMonthlyPlanPerSeekerPlan(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cat, store := newFakeCatalog(), &memBindings{}
	plans := billing.RecurringPlans()
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)

	res, err := billing.SyncCatalog(ctx, cat, store, billing.CurrencyUSD, plans, nil, now)
	require.NoError(t, err)
	require.True(t, res.Created)
	require.Equal(t, 1, cat.publishes)
	require.Len(t, cat.plans, len(plans))
	require.Len(t, cat.components, len(plans))
	require.Len(t, cat.tiers, len(plans))
	for i, p := range plans {
		require.Equal(t, string(p.ID), cat.plans[i].GetExternalId())
		require.Equal(t, res.CatalogVersionID, cat.plans[i].GetCatalogVersionId())
		require.Equal(t, billingv1.PricingModel_FLAT, cat.components[i].GetPricingModel())
		fee := cat.tiers[i].GetFlatFee()
		require.Equal(t, "USD", fee.GetCurrencyCode())
		lower := cat.tiers[i].GetLowerBound()
		require.Equal(t, "USD", lower.GetCurrencyCode(), "the tier starts at zero in the plan's currency")
		require.Zero(t, lower.GetUnits())
		require.Zero(t, lower.GetNanos())
		require.Zero(t, cat.tiers[i].GetUnitPrice().GetUnits(), "FLAT: priced by the flat fee alone")
		require.Equal(t, int64(p.USDCents/100), fee.GetUnits(), "plan %s", p.ID)
		require.Equal(t, int32(p.USDCents%100)*10_000_000, fee.GetNanos())
	}
	require.Equal(t, now, cat.versions[res.CatalogVersionID].GetEffectiveAt().AsTime())

	starter, err := store.BindingFor(ctx, string(billing.PlanStarter), billing.CurrencyUSD)
	require.NoError(t, err)
	require.Equal(t, res.CatalogVersionID, starter.CatalogVersionID)
	require.Equal(t, int64(1100), starter.AmountCents)
	require.Equal(t, billing.SeekerCatalogID, starter.CatalogID)

	// Re-running is a no-op.
	again, err := billing.SyncCatalog(ctx, cat, store, billing.CurrencyUSD, plans, nil, now)
	require.NoError(t, err)
	require.False(t, again.Created)
	require.Equal(t, res.CatalogVersionID, again.CatalogVersionID)
	require.Len(t, cat.versions, 1)
	require.Equal(t, 1, cat.publishes)
}

func TestSyncCatalog_PriceChangePublishesNewVersionKeepingOldBindings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cat, store := newFakeCatalog(), &memBindings{}
	plans := billing.RecurringPlans()
	first, err := billing.SyncCatalog(ctx, cat, store, billing.CurrencyUSD, plans, nil, time.Now())
	require.NoError(t, err)
	old, err := store.BindingFor(ctx, "starter", billing.CurrencyUSD)
	require.NoError(t, err)

	changed := append([]billing.Plan(nil), plans...)
	changed[0].USDCents, changed[0].Amount = 1200, 12
	second, err := billing.SyncCatalog(ctx, cat, store, billing.CurrencyUSD, changed, nil, time.Now())
	require.NoError(t, err)
	require.True(t, second.Created)
	require.NotEqual(t, first.CatalogVersionID, second.CatalogVersionID)

	cur, err := store.BindingFor(ctx, "starter", billing.CurrencyUSD)
	require.NoError(t, err)
	require.Equal(t, int64(1200), cur.AmountCents)
	code, err := store.PlanCodeFor(ctx, old.BillingPlanID)
	require.NoError(t, err)
	require.Equal(t, "starter", code, "existing subscribers' plan still maps back")
}

func TestSyncCatalog_RepublishesUnpublishedAndRebuildsMissing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cat, store := newFakeCatalog(), &memBindings{}
	plans := billing.RecurringPlans()
	res, err := billing.SyncCatalog(ctx, cat, store, billing.CurrencyUSD, plans, nil, time.Now())
	require.NoError(t, err)

	cat.versions[res.CatalogVersionID].PublishedAt = nil
	again, err := billing.SyncCatalog(ctx, cat, store, billing.CurrencyUSD, plans, nil, time.Now())
	require.NoError(t, err)
	require.False(t, again.Created)
	require.NotNil(t, cat.versions[res.CatalogVersionID].GetPublishedAt())

	delete(cat.versions, res.CatalogVersionID)
	rebuilt, err := billing.SyncCatalog(ctx, cat, store, billing.CurrencyUSD, plans, nil, time.Now())
	require.NoError(t, err)
	require.True(t, rebuilt.Created)
	require.NotEqual(t, res.CatalogVersionID, rebuilt.CatalogVersionID)
}

func TestSyncCatalog_RequiresClients(t *testing.T) {
	t.Parallel()
	_, err := billing.SyncCatalog(context.Background(), nil, &memBindings{}, billing.CurrencyUSD, billing.RecurringPlans(), nil, time.Now())
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable)
}

// Each charge currency gets its own catalog (a billing catalog version has
// one currency and a subscription renews in it): both plans are published in
// USD and in every local currency at the local price.
func TestSyncCatalogs_PublishesOneCatalogPerCurrency(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cat, store := newFakeCatalog(), &memBindings{}
	now := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)

	results, err := billing.SyncCatalogs(ctx, cat, store, billing.RecurringPlans(), nil, now)
	require.NoError(t, err)
	require.Len(t, results, len(billing.ChargeCurrencies()))
	want := map[string]struct {
		catalog string
		units   int64
	}{
		"USD": {"stawi-cv-seekers", 11},
		"KES": {"stawi-cv-seekers-kes", 1429},
		"NGN": {"stawi-cv-seekers-ngn", 16493},
		"GHS": {"stawi-cv-seekers-ghs", 163},
		"UGX": {"stawi-cv-seekers-ugx", 40699},
		"ZAR": {"stawi-cv-seekers-zar", 190},
	}
	for _, res := range results {
		w, ok := want[res.Currency]
		require.True(t, ok, res.Currency)
		require.True(t, res.Created)
		cv := cat.versions[res.CatalogVersionID]
		require.Equal(t, w.catalog, cv.GetCatalogId())
		require.Equal(t, res.Currency, cv.GetCurrency())
		require.NotNil(t, cv.GetPublishedAt())

		b, err := store.BindingFor(ctx, "starter", res.Currency)
		require.NoError(t, err)
		require.Equal(t, res.CatalogVersionID, b.CatalogVersionID)
		require.Equal(t, w.units*100, b.AmountCents)
		require.Equal(t, w.catalog, b.CatalogID)
	}
	for _, tier := range cat.tiers {
		require.Zero(t, tier.GetFlatFee().GetNanos(), "whole units")
	}
	for currency, units := range map[string]int64{"USD": 97, "KES": 12601, "NGN": 145441, "GHS": 1439, "UGX": 358901} {
		managed, err := store.BindingFor(ctx, "managed", currency)
		require.NoError(t, err)
		require.Equal(t, units*100, managed.AmountCents, currency)
	}

	// Idempotent, and a USD price change republishes only USD.
	versions := len(cat.versions)
	again, err := billing.SyncCatalogs(ctx, cat, store, billing.RecurringPlans(), nil, now)
	require.NoError(t, err)
	for _, r := range again {
		require.False(t, r.Created, r.Currency)
	}
	require.Len(t, cat.versions, versions)
	changed := billing.RecurringPlans()
	changed[0].USDCents, changed[0].Amount = 1200, 12
	third, err := billing.SyncCatalogs(ctx, cat, store, changed, nil, now)
	require.NoError(t, err)
	for _, r := range third {
		require.Equal(t, r.Currency == "USD", r.Created, r.Currency)
	}
	kes, err := store.BindingFor(ctx, "starter", "KES")
	require.NoError(t, err)
	require.Equal(t, int64(142900), kes.AmountCents, "the KES binding is untouched")
}

// A plan with a provider product is published with it, so billing hands its
// charges (and every renewal) to the provider. The products come from the
// environment: setting, changing or dropping one publishes a new version of
// that currency only, and bindings without one stay current.
func TestSyncCatalogs_ProviderProducts(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	cat, store := newFakeCatalog(), &memBindings{}
	now := time.Date(2026, 12, 19, 0, 0, 0, 0, time.UTC)
	_, err := billing.SyncCatalogs(ctx, cat, store, billing.RecurringPlans(), nil, now)
	require.NoError(t, err)
	for _, p := range cat.plans {
		require.NotContains(t, p.GetData().AsMap(), "paymentProvider", "billing collects a plan without a product")
	}

	for _, raw := range []string{"starter:USD=dodo/pdt_s,managed:USD=dodo/pdt_m", "starter:USD=dodo/pdt_s2,managed:USD=dodo/pdt_m"} {
		products, err := billing.ParsePlanProducts(raw)
		require.NoError(t, err)
		cat.plans = nil
		results, err := billing.SyncCatalogs(ctx, cat, store, billing.RecurringPlans(), products, now)
		require.NoError(t, err)
		for _, r := range results {
			require.Equal(t, r.Currency == "USD", r.Created, r.Currency)
		}
		require.Len(t, cat.plans, 2)
		for _, p := range cat.plans {
			want, ok := products.For(billing.PlanID(p.GetExternalId()), "USD")
			require.True(t, ok)
			data := p.GetData().AsMap()
			require.Equal(t, want.Provider, data["paymentProvider"])
			require.Equal(t, want.ProductID, data["providerProductId"])
			require.Equal(t, p.GetExternalId(), data["plan_code"])
		}
		again, err := billing.SyncCatalogs(ctx, cat, store, billing.RecurringPlans(), products, now)
		require.NoError(t, err)
		for _, r := range again {
			require.False(t, r.Created, r.Currency)
		}
	}
}

func TestParsePlanProducts(t *testing.T) {
	t.Parallel()
	got, err := billing.ParsePlanProducts(" starter:usd = Dodo/pdt_1 , managed:USD=dodo/pdt_2, ")
	require.NoError(t, err)
	require.Equal(t, billing.PlanProducts{
		"starter:USD": {Provider: "dodo", ProductID: "pdt_1"},
		"managed:USD": {Provider: "dodo", ProductID: "pdt_2"},
	}, got)
	empty, err := billing.ParsePlanProducts("")
	require.NoError(t, err)
	require.Empty(t, empty)
	for _, bad := range []string{
		"starter=dodo/pdt_1", "starter:USD=pdt_1", "starter:USD=dodo/", "starter:USD",
		"gold:USD=dodo/pdt_1", "ats_report:USD=dodo/pdt_1", "starter:EUR=dodo/pdt_1",
		"starter:USD=dodo/pdt_1,starter:usd=dodo/pdt_2",
	} {
		_, err := billing.ParsePlanProducts(bad)
		require.Error(t, err, bad)
	}
}

// The USD fingerprint is the one published before local prices, so the
// first sync after this change keeps the live USD catalog version.
func TestPlanSpecHash_USDUnchanged(t *testing.T) {
	t.Parallel()
	starter, _ := billing.PlanByID(billing.PlanStarter)
	usd, _ := billing.PriceInCurrency(starter, "USD")
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%s|%s|%s",
		starter.ID, starter.Name, starter.USDCents, "USD", starter.Interval, starter.Recurrence)))
	require.Equal(t, hex.EncodeToString(sum[:8]), billing.PlanSpecHash(starter, usd))
	kes, _ := billing.PriceInCurrency(starter, "KES")
	require.NotEqual(t, billing.PlanSpecHash(starter, usd), billing.PlanSpecHash(starter, kes))
}

func TestCatalogIDFor(t *testing.T) {
	t.Parallel()
	require.Equal(t, billing.SeekerCatalogID, billing.CatalogIDFor("USD"))
	require.Equal(t, billing.SeekerCatalogID, billing.CatalogIDFor(""))
	require.Equal(t, "stawi-cv-seekers-kes", billing.CatalogIDFor("kes"))
}
