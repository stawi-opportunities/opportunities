package billing_test

import (
	"context"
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

	res, err := billing.SyncCatalog(ctx, cat, store, plans, now)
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
		require.Equal(t, int64(p.USDCents/100), fee.GetUnits(), "plan %s", p.ID)
		require.Equal(t, int32(p.USDCents%100)*10_000_000, fee.GetNanos())
	}
	require.Equal(t, now, cat.versions[res.CatalogVersionID].GetEffectiveAt().AsTime())

	starter, err := store.BindingFor(ctx, string(billing.PlanStarter))
	require.NoError(t, err)
	require.Equal(t, res.CatalogVersionID, starter.CatalogVersionID)
	require.Equal(t, int64(1000), starter.AmountCents)
	require.Equal(t, billing.SeekerCatalogID, starter.CatalogID)

	// Re-running is a no-op.
	again, err := billing.SyncCatalog(ctx, cat, store, plans, now)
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
	first, err := billing.SyncCatalog(ctx, cat, store, plans, time.Now())
	require.NoError(t, err)
	old, err := store.BindingFor(ctx, "starter")
	require.NoError(t, err)

	changed := append([]billing.Plan(nil), plans...)
	changed[0].USDCents, changed[0].Amount = 1200, 12
	second, err := billing.SyncCatalog(ctx, cat, store, changed, time.Now())
	require.NoError(t, err)
	require.True(t, second.Created)
	require.NotEqual(t, first.CatalogVersionID, second.CatalogVersionID)

	cur, err := store.BindingFor(ctx, "starter")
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
	res, err := billing.SyncCatalog(ctx, cat, store, plans, time.Now())
	require.NoError(t, err)

	cat.versions[res.CatalogVersionID].PublishedAt = nil
	again, err := billing.SyncCatalog(ctx, cat, store, plans, time.Now())
	require.NoError(t, err)
	require.False(t, again.Created)
	require.NotNil(t, cat.versions[res.CatalogVersionID].GetPublishedAt())

	delete(cat.versions, res.CatalogVersionID)
	rebuilt, err := billing.SyncCatalog(ctx, cat, store, plans, time.Now())
	require.NoError(t, err)
	require.True(t, rebuilt.Created)
	require.NotEqual(t, res.CatalogVersionID, rebuilt.CatalogVersionID)
}

func TestSyncCatalog_RequiresClients(t *testing.T) {
	t.Parallel()
	_, err := billing.SyncCatalog(context.Background(), nil, &memBindings{}, billing.RecurringPlans(), time.Now())
	require.ErrorIs(t, err, billing.ErrGatewayUnavailable)
}
