package tests

import (
	"context"
	"time"

	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/frametests/rlstest"
	"github.com/pitabwire/frame/v3/tenancy"
	"github.com/pitabwire/util"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/business"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// These tests check the ATS tables under Frame's fail-closed RLS policy,
// with queries running as a role that does not bypass RLS. The test database
// is shared between tests, so each test uses its own tenants.

func (s *OutboxSuite) TestQueriesRunAsRLSRole() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	var role string
	require.NoError(t, deps.Outbox.Pool().DB(ctx, true).Raw("SELECT current_user").Scan(&role).Error)
	require.Equal(t, rlstest.Role, role)
}

func (s *OutboxSuite) TestTenantSeesOnlyItsOwnRows() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	t1, t2 := "t-"+util.IDString(), "t-"+util.IDString()
	j, err := deps.Svc.CreateJob(ClaimsContext(ctx, t1, "p1", "rec-1"),
		business.CreateJobInput{Title: "Data engineer", Status: models.JobStatusOpen})
	require.NoError(t, err)

	_, err = deps.Svc.GetJob(ClaimsContext(ctx, t2, "p1", "rec-2"), j.ID)
	require.Error(t, err, "another tenant must not read the job")
	jobs, _, err := deps.Svc.ListJobs(ClaimsContext(ctx, t2, "p1", "rec-2"), "", 0, "")
	require.NoError(t, err)
	require.Empty(t, jobs)

	got, err := deps.Svc.GetJob(ClaimsContext(ctx, t1, "p1", "rec-1"), j.ID)
	require.NoError(t, err)
	require.Equal(t, j.ID, got.ID)
}

// Under a secure tenancy mode a claimless context is refused, and the outbox
// worker still delivers every tenant's rows through its system principal.
func (s *OutboxSuite) TestOutboxWorkerDrainsAllTenantsInHybridMode() {
	t := s.T()
	fake, cli := newFakeNotification(t)
	ctx, deps := s.CreateServiceInMode(t, cli, tenancy.ModeHybrid)

	// Booking sends at once; fail that send so the rows wait for the worker.
	fake.setFail(connect.CodeUnavailable)
	t1, t2 := "t-"+util.IDString(), "t-"+util.IDString()
	s.bookInterviewInTenant(ctx, deps, t1, "cand-hybrid-1")
	s.bookInterviewInTenant(ctx, deps, t2, "cand-hybrid-2")
	require.Empty(t, fake.sentTo("cand-hybrid-1"))
	fake.setFail(0)

	_, err := deps.Outbox.Claim(context.Background(), 10, time.Minute)
	require.Error(t, err, "a claimless context must not reach tenant rows in hybrid mode")

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	w := &business.OutboxWorker{Outbox: deps.Outbox, Notify: cli, Interval: 5 * time.Millisecond, RetryBase: time.Millisecond}
	go w.Run(runCtx)

	// The drain marks a row sent right after the send: both conditions are
	// awaited together (counting at the moment of the send raced MarkSent).
	require.Eventually(t, func() bool {
		if len(fake.sentTo("cand-hybrid-1")) != 1 || len(fake.sentTo("cand-hybrid-2")) != 1 {
			return false
		}
		var pending int64
		err := deps.Outbox.Pool().DB(repository.SystemScope(ctx, "test"), true).
			Model(&models.OutboxMessage{}).
			Where("tenant_id IN ? AND kind = ? AND status <> ?", []string{t1, t2}, models.OutboxKindInterviewScheduled, "sent").
			Count(&pending).Error
		return err == nil && pending == 0
	}, 10*time.Second, 10*time.Millisecond, "every tenant's interview email is delivered and its row closed")
}

// Every ats table carries exactly Frame's RLS policy, forced, and no other
// (a second permissive policy would widen what a tenant sees; frame v3.0.6
// refuses to install next to one).
func (s *OutboxSuite) TestEveryTableHasOnlyTheTenancyPolicy() {
	t := s.T()
	ctx, deps := s.CreateService(t)
	db := deps.Outbox.Pool().DB(ctx, true)

	var tables []string
	require.NoError(t, db.Raw(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind = 'r' AND c.relname LIKE 'ats_%'
		  AND c.relrowsecurity AND c.relforcerowsecurity ORDER BY 1`).Scan(&tables).Error)
	var all []string
	require.NoError(t, db.Raw(`SELECT c.relname FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public' AND c.relkind = 'r' AND c.relname LIKE 'ats_%' ORDER BY 1`).Scan(&all).Error)
	require.NotEmpty(t, all)
	require.Equal(t, all, tables, "every table has row security enabled and forced")

	var policies []string
	require.NoError(t, db.Raw(`SELECT tablename || ' ' || policyname || ' ' || permissive FROM pg_policies
		WHERE schemaname = 'public' AND tablename LIKE 'ats_%' ORDER BY 1`).Scan(&policies).Error)
	want := make([]string, 0, len(all))
	for _, tbl := range all {
		want = append(want, tbl+" app_tenancy_isolation PERMISSIVE")
	}
	require.Equal(t, want, policies, "one policy per table, Frame's")
}
