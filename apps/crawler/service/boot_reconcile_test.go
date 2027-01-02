package service

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	workflowv1 "github.com/antinvestor/service-trustage/gen/go/workflow/v1"
	"github.com/pitabwire/frame/v3"
	"github.com/pitabwire/frame/v3/frametests"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/background"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

type fakeScheduleLister struct {
	sources []*domain.Source
	err     error
	calls   atomic.Int32
}

func (l *fakeScheduleLister) ListAll(context.Context) ([]*domain.Source, error) {
	l.calls.Add(1)
	if l.err != nil {
		return nil, l.err
	}
	return l.sources, nil
}

// blockingListWorkflowClient blocks the first Trustage ListWorkflows call until
// its context is cancelled, simulating an unavailable/slow Trustage at boot.
type blockingListWorkflowClient struct {
	*fakeWorkflowClient
	started chan struct{}
	once    sync.Once
}

func (b *blockingListWorkflowClient) ListWorkflows(ctx context.Context, _ *workflowv1.ListWorkflowsRequest) (*workflowv1.ListWorkflowsResponse, error) {
	b.once.Do(func() { close(b.started) })
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestBootReconcileLoop_ReconcilesOnceAndFinishes(t *testing.T) {
	f := &fakeWorkflowClient{existing: map[string]string{
		workflowName("paused1"): "wf_paused1",
	}}
	lister := &fakeScheduleLister{sources: []*domain.Source{
		src("active1", domain.SourceActive, 3600),
		src("active2", domain.SourceDegraded, 7200),
		src("paused1", domain.SourcePaused, 3600),
	}}

	done := make(chan error, 1)
	go func() { done <- background.Consumer(BootReconcileLoop(lister, f, testTarget(t)))(context.Background()) }()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("one-shot boot reconcile loop did not finish")
	}
	require.EqualValues(t, 1, lister.calls.Load(), "boot reconcile lists sources once")
	require.Equal(t, []string{workflowName("active1"), workflowName("active2")}, f.created)
	require.Equal(t, []string{"wf_paused1"}, f.archived)
}

func TestBootReconcileLoop_FailureDoesNotStopService(t *testing.T) {
	t.Run("list failure is swallowed", func(t *testing.T) {
		f := &fakeWorkflowClient{}
		lister := &fakeScheduleLister{err: errors.New("database unavailable")}
		done := make(chan error, 1)
		go func() { done <- background.Consumer(BootReconcileLoop(lister, f, testTarget(t)))(context.Background()) }()

		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("boot reconcile loop did not finish after ListAll failure")
		}
		require.EqualValues(t, 1, lister.calls.Load())
		require.Empty(t, f.created)
	})

	t.Run("nil client is a no-op", func(t *testing.T) {
		lister := &fakeScheduleLister{sources: []*domain.Source{src("s1", domain.SourceActive, 3600)}}
		done := make(chan error, 1)
		go func() {
			done <- background.Consumer(BootReconcileLoop(lister, nil, testTarget(t)))(context.Background())
		}()

		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("boot reconcile loop did not finish without a client")
		}
		require.Zero(t, lister.calls.Load(), "no Trustage client means no reconciliation")
	})
}

func TestBootReconcileLoop_DoesNotBlockFrameStartupAndStopsOnShutdown(t *testing.T) {
	f := &blockingListWorkflowClient{
		fakeWorkflowClient: &fakeWorkflowClient{existing: map[string]string{}},
		started:            make(chan struct{}),
	}
	lister := &fakeScheduleLister{sources: []*domain.Source{src("s1", domain.SourceActive, 3600)}}
	boot := BootReconcileLoop(lister, f, testTarget(t))
	otherStarted := make(chan struct{})
	other := background.Loop{Name: "other", Run: func(ctx context.Context) error {
		close(otherStarted)
		<-ctx.Done()
		return nil
	}}

	t.Setenv("OTEL_TRACES_EXPORTER", "none")
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	ctx, svc := frame.NewServiceWithContext(ctx,
		frame.WithName("boot-reconcile-test"),
		frametests.WithNoopDriver(),
		background.Option(boot, other),
	)
	t.Cleanup(func() { svc.Stop(ctx) })

	runDone := make(chan error, 1)
	go func() { runDone <- svc.Run(ctx, "") }()

	select {
	case <-f.started:
	case <-time.After(5 * time.Second):
		t.Fatal("boot reconcile never called Trustage")
	}
	select {
	case <-otherStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("slow Trustage blocked service startup and other background loops")
	}

	cancel()
	select {
	case err := <-runDone:
		if err != nil {
			require.ErrorIs(t, err, context.Canceled)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("service shutdown blocked on slow Trustage")
	}
}
