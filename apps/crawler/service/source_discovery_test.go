package service

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/sourcediscovery"
)

func TestSourceDiscoveryDisabledSkips(t *testing.T) {
	d := NewSourceDiscovery(false, func(context.Context) (sourcediscovery.RunReport, error) {
		t.Fatal("must not run")
		return sourcediscovery.RunReport{}, nil
	})
	rr := httptest.NewRecorder()
	d.Handler()(rr, httptest.NewRequest(http.MethodPost, "/admin/sources/discovery/run", nil))
	require.Equal(t, http.StatusOK, rr.Code)
	require.Contains(t, rr.Body.String(), "disabled")
}

// The endpoint only wakes the loop; requests while a run waits are
// coalesced, and the loop runs once per wake until cancelled.
func TestSourceDiscoveryRunsOncePerWake(t *testing.T) {
	var runs atomic.Int32
	release := make(chan struct{})
	d := NewSourceDiscovery(true, func(ctx context.Context) (sourcediscovery.RunReport, error) {
		runs.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return sourcediscovery.RunReport{Proposed: 3}, nil
	})
	post := func() map[string]any {
		rr := httptest.NewRecorder()
		d.Handler()(rr, httptest.NewRequest(http.MethodPost, "/admin/sources/discovery/run", nil))
		require.Equal(t, http.StatusAccepted, rr.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &body))
		return body
	}
	require.Equal(t, true, post()["queued"])
	require.Equal(t, false, post()["queued"], "a second request while one waits is coalesced")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Loop(ctx) }()

	require.Eventually(t, func() bool { return runs.Load() == 1 }, 2*time.Second, 5*time.Millisecond)
	during := post()
	require.Equal(t, true, during["running"])
	require.Equal(t, true, during["queued"], "one more run may wait behind the current one")
	require.Equal(t, false, post()["queued"], "and only one")
	release <- struct{}{}
	require.Eventually(t, func() bool { return runs.Load() == 2 }, 2*time.Second, 5*time.Millisecond)
	release <- struct{}{}
	require.Eventually(t, func() bool { return !d.running.Load() }, 2*time.Second, 5*time.Millisecond)
	last := post()["last_run"].(map[string]any) // queues a third run
	require.EqualValues(t, 3, last["proposed"])
	require.Eventually(t, func() bool { return runs.Load() == 3 }, 2*time.Second, 5*time.Millisecond)

	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("loop did not stop on cancel")
	}
	require.EqualValues(t, 3, runs.Load(), "the third run was cancelled, nothing more ran")
}
