package tests

import (
	"context"
	"time"

	"github.com/pitabwire/frame/v3/frametests/rlstest"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/calendar/service/business"
	"github.com/stawi-opportunities/opportunities/apps/calendar/service/models"
)

// These tests check the calendar tables under Frame's fail-closed RLS policy,
// with queries running as a role that does not bypass RLS. The test database
// is shared between tests, so each test uses its own tenants.

// bookExport creates a resource exporting to the memory provider and one
// confirmed booking for it in tenant, leaving one pending export row.
func (s *BusinessSuite) bookExport(ctx context.Context, deps *Deps, tenant string) *models.Resource {
	t := s.T()
	actor := ClaimsContext(ctx, tenant, "p1", "user-"+tenant)
	res, err := deps.Svc.EnsureResource(actor, business.EnsureResourceInput{
		Type: "person", SubjectKind: "profile", SubjectID: "prof-" + tenant, Timezone: "UTC",
	})
	require.NoError(t, err)
	_, err = deps.Svc.SetAvailability(actor, business.SetAvailabilityInput{
		ResourceID: res.ID, Timezone: "UTC", Rules: weekdays9to5(),
	})
	require.NoError(t, err)
	_, err = deps.Svc.UpsertExternalConnection(actor, business.UpsertConnectionInput{
		ResourceID: res.ID, Provider: "memory", ExternalCalendarID: "primary", ExportBookings: true,
	})
	require.NoError(t, err)
	slots, err := deps.Svc.ListSlots(actor, []string{res.ID}, 30, time.Time{}, time.Time{})
	require.NoError(t, err)
	require.NotEmpty(t, slots)
	_, _, err = deps.Svc.CreateBooking(actor, business.CreateBookingInput{
		Lines: []models.BookingLine{{ResourceID: res.ID}},
		Start: slots[0].Start, End: slots[0].End,
		Status: models.BookingConfirmed, IdempotencyKey: "rls-" + tenant,
	})
	require.NoError(t, err)
	return res
}

func (s *BusinessSuite) TestQueriesRunAsRLSRole() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	var role string
	require.NoError(t, deps.SyncOutbox.Pool().DB(ctx, true).Raw("SELECT current_user").Scan(&role).Error)
	require.Equal(t, rlstest.Role, role)
}

func (s *BusinessSuite) TestTenantSeesOnlyItsOwnResources() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	t1, t2 := "t-"+util.IDString(), "t-"+util.IDString()
	res, err := deps.Svc.EnsureResource(ClaimsContext(ctx, t1, "p1", "user-1"), business.EnsureResourceInput{
		Type: "person", SubjectKind: "profile", SubjectID: "prof-rls", Timezone: "UTC",
	})
	require.NoError(t, err)

	_, err = deps.Svc.GetResource(ClaimsContext(ctx, t2, "p1", "user-2"), res.ID)
	require.Error(t, err, "another tenant must not read the resource")

	got, err := deps.Svc.GetResource(ClaimsContext(ctx, t1, "p1", "user-1"), res.ID)
	require.NoError(t, err)
	require.Equal(t, res.ID, got.ID)
}

// Under a secure tenancy mode a claimless drain is refused, and the sync
// worker still exports every tenant's bookings through its system principal.
func (s *BusinessSuite) TestSyncWorkerExportsAllTenantsInHybridMode() {
	t := s.T()
	ctx, deps := s.CreateServiceInMode(t, tenancy.ModeHybrid)
	s.bookExport(ctx, deps, "t-"+util.IDString())
	s.bookExport(ctx, deps, "t-"+util.IDString())

	sent, errs := deps.Svc.DrainExportOutbox(context.Background(), 10)
	require.Zero(t, sent, "a claimless context must not reach tenant rows in hybrid mode")
	require.Positive(t, errs, "the claim is refused")
	require.Zero(t, deps.Memory.ExportCalls())

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := &business.SyncWorker{Service: deps.Svc, Interval: 10 * time.Millisecond}
	go w.Run(runCtx)

	require.Eventually(t, func() bool { return deps.Memory.ExportCalls() == 2 },
		10*time.Second, 10*time.Millisecond)
}

// Every calendar table carries exactly Frame's RLS policy, forced, and no other
// (a second permissive policy would widen what a tenant sees; frame v3.0.6
// refuses to install next to one).
func (s *BusinessSuite) TestEveryTableHasOnlyTheTenancyPolicy() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	db := deps.SyncOutbox.Pool().DB(ctx, true)

	var tables []string
	require.NoError(t, db.Raw(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind = 'r' AND c.relname LIKE 'cal_%'
		  AND c.relrowsecurity AND c.relforcerowsecurity ORDER BY 1`).Scan(&tables).Error)
	var all []string
	require.NoError(t, db.Raw(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind = 'r' AND c.relname LIKE 'cal_%' ORDER BY 1`).Scan(&all).Error)
	require.NotEmpty(t, all)
	require.Equal(t, all, tables, "every table has row security enabled and forced")

	var policies []string
	require.NoError(t, db.Raw(`SELECT tablename || ' ' || policyname || ' ' || permissive FROM pg_policies
		WHERE schemaname = 'public' AND tablename LIKE 'cal_%' ORDER BY 1`).Scan(&policies).Error)
	want := make([]string, 0, len(all))
	for _, tbl := range all {
		want = append(want, tbl+" app_tenancy_isolation PERMISSIVE")
	}
	require.Equal(t, want, policies, "one policy per table, Frame's")
}
