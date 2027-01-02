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

type fakeTransparencyReader struct {
	snapshot transparency.Snapshot
	found    bool
	err      error
}

func (f *fakeTransparencyReader) Latest(context.Context) (transparency.Snapshot, bool, error) {
	return f.snapshot, f.found, f.err
}

func TestTransparencyHandler(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	n := int64(20)
	reader := &fakeTransparencyReader{
		found: true,
		snapshot: transparency.Snapshot{
			SnapshotDate: "2027-01-02", GeneratedAt: now, WindowDays: 30,
			SuppressionThreshold: 5,
			Interviews: transparency.OutcomeCounts{
				ATSConfirmed: transparency.SuppressedCount{Value: &n},
			},
		},
	}
	h := TransparencyHandler(TransparencyDeps{Reader: reader})

	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/transparency", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "public, max-age=300", rec.Header().Get("Cache-Control"))
	var body transparency.Response
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.True(t, body.Published)
	require.NotNil(t, body.Snapshot)
	require.Equal(t, int64(20), *body.Snapshot.Interviews.ATSConfirmed.Value)
	require.NotContains(t, rec.Body.String(), "candidate_id")

	// No snapshot yet: explicitly unpublished, never fabricated.
	reader.found = false
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/transparency", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.JSONEq(t, `{"published":false}`, rec.Body.String())

	// Errors map to a problem response and never leak details.
	reader.err = errors.New("db down")
	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodGet, "/transparency", nil))
	require.Equal(t, http.StatusBadGateway, rec.Code)
	require.NotContains(t, rec.Body.String(), "db down")

	rec = httptest.NewRecorder()
	h(rec, httptest.NewRequest(http.MethodPost, "/transparency", nil))
	require.Equal(t, http.StatusMethodNotAllowed, rec.Code)

	rec = httptest.NewRecorder()
	TransparencyHandler(TransparencyDeps{})(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	require.Equal(t, http.StatusServiceUnavailable, rec.Code)
}
