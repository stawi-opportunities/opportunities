package v1

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/transparency"
)

type fakeTransparencyRefresher struct {
	snapshot transparency.Snapshot
	err      error
	calls    int
}

func (f *fakeTransparencyRefresher) Refresh(context.Context) (transparency.Snapshot, error) {
	f.calls++
	return f.snapshot, f.err
}

func TestTransparencySnapshotHandler(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	n := int64(12)
	two := int64(7)
	refresher := &fakeTransparencyRefresher{snapshot: transparency.Snapshot{
		SnapshotDate: "2027-01-02", GeneratedAt: now, WindowDays: 30,
		SuppressionThreshold: 5,
		Interviews: transparency.OutcomeCounts{
			ATSConfirmed:      transparency.SuppressedCount{Value: &n},
			TwoSourceVerified: transparency.SuppressedCount{Value: &two},
			EmailOnly:         transparency.SuppressedCount{Suppressed: true},
		},
	}}
	h := TransparencySnapshotHandler(TransparencySnapshotDeps{Refresher: refresher})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/transparency/snapshot", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, 1, refresher.calls)
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	var body transparency.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.True(t, body.Published)
	require.NotNil(t, body.Snapshot)
	require.Equal(t, int64(12), *body.Snapshot.Interviews.ATSConfirmed.Value)
	require.NotContains(t, rec.Body.String(), "email_only\":{\"value\"")

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/_admin/transparency/snapshot", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
	require.Equal(t, 1, refresher.calls)

	refresher.err = errors.New("db unavailable")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/_admin/transparency/snapshot", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)

	rec = httptest.NewRecorder()
	TransparencySnapshotHandler(TransparencySnapshotDeps{})(rec, httptest.NewRequest(http.MethodPost, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
