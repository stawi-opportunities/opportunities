package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
	"github.com/stawi-opportunities/opportunities/pkg/optout"
)

type fakeOptOutStore struct {
	rows map[string]optout.Entry
	n    int
}

func (f *fakeOptOutStore) List(context.Context) ([]optout.Entry, error) {
	out := make([]optout.Entry, 0, len(f.rows))
	for _, e := range f.rows {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *fakeOptOutStore) Create(_ context.Context, e *optout.Entry) error {
	for _, r := range f.rows {
		if r.Kind == e.Kind && r.Value == e.Value {
			return optout.ErrExists
		}
	}
	f.n++
	e.ID = "oo" + string(rune('0'+f.n))
	f.rows[e.ID] = *e
	return nil
}

func (f *fakeOptOutStore) Delete(_ context.Context, id string) (*optout.Entry, error) {
	e, ok := f.rows[id]
	if !ok {
		return nil, optout.ErrNotFound
	}
	delete(f.rows, id)
	return &e, nil
}

type fakeOptOutSources struct {
	rows    []*domain.Source
	stopped map[string]string // id → operator
}

func (f *fakeOptOutSources) ListAll(context.Context) ([]*domain.Source, error) { return f.rows, nil }

func (f *fakeOptOutSources) StopSource(_ context.Context, id, operator string, _ time.Time) error {
	f.stopped[id] = operator
	return nil
}

func optOutHarness(t *testing.T) (*http.ServeMux, *fakeOptOutStore, *fakeOptOutSources, *[]string, *int) {
	t.Helper()
	src := func(id, base string, st domain.SourceStatus) *domain.Source {
		return &domain.Source{BaseModel: domain.BaseModel{ID: id}, BaseURL: base, Status: st}
	}
	store := &fakeOptOutStore{rows: map[string]optout.Entry{}}
	sources := &fakeOptOutSources{stopped: map[string]string{}, rows: []*domain.Source{
		src("s-jm-ng", "https://www.jobberman.com", domain.SourceActive),
		src("s-jm-gh", "https://www.jobberman.com.gh", domain.SourcePaused),
		src("s-jm-off", "https://jobberman.com.ng", domain.SourceDisabled),
		src("s-bm", "https://www.brightermonday.co.ke", domain.SourceActive),
		src("s-gh-acme", "https://boards.greenhouse.io/acme", domain.SourceActive),
		src("s-gh-other", "https://boards.greenhouse.io/acmex", domain.SourceActive),
	}}
	var scheduled []string
	refreshed := 0
	mux := http.NewServeMux()
	registerOptOutAdmin(mux, &optOutAdmin{
		store: store, sources: sources,
		emitScheduling: func(_ context.Context, id string) { scheduled = append(scheduled, id) },
		refreshed:      func(context.Context) { refreshed++ },
		now:            func() time.Time { return time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC) },
	})
	return mux, store, sources, &scheduled, &refreshed
}

func optOutCall(t *testing.T, mux *http.ServeMux, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, err := json.Marshal(body)
		require.NoError(t, err)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	setAdminAuth(req)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	var out map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	return rr.Code, out
}

// Adding a site stops every source on it at once (not already stopped
// ones, not other sites), re-syncs their schedules, and refreshes this
// process's list; a second entry for the same site is a conflict.
func TestOptOutAdmin_AddStopsTheSitesSources(t *testing.T) {
	mux, store, sources, scheduled, refreshed := optOutHarness(t)

	code, out := optOutCall(t, mux, http.MethodPost, "/admin/opt-outs", map[string]any{
		"kind": "brand", "value": "Jobberman", "reason": "email from Jobberman's legal team", "requested_at": "2026-12-08",
	})
	require.Equal(t, http.StatusCreated, code, out)
	assert.ElementsMatch(t, []any{"s-jm-ng", "s-jm-gh"}, out["stopped_sources"])
	assert.Len(t, sources.stopped, 2)
	assert.NotContains(t, sources.stopped, "s-bm")
	assert.ElementsMatch(t, []string{"s-jm-ng", "s-jm-gh"}, *scheduled)
	assert.Equal(t, 1, *refreshed)
	require.Len(t, store.rows, 1)
	for _, e := range store.rows {
		assert.Equal(t, "jobberman", e.Value)
		assert.Equal(t, "2026-12-08", e.RequestedAt.Format(time.DateOnly))
	}

	code, _ = optOutCall(t, mux, http.MethodPost, "/admin/opt-outs", map[string]any{
		"kind": "brand", "value": "jobberman", "reason": "again",
	})
	assert.Equal(t, http.StatusConflict, code)

	// A URL prefix covers one board on a shared host, on a path boundary.
	code, out = optOutCall(t, mux, http.MethodPost, "/admin/opt-outs", map[string]any{
		"kind": "url_prefix", "value": "https://boards.greenhouse.io/acme", "reason": "Acme asked us to stop",
	})
	require.Equal(t, http.StatusCreated, code, out)
	assert.Equal(t, []any{"s-gh-acme"}, out["stopped_sources"])
	assert.NotContains(t, sources.stopped, "s-gh-other")

	code, out = optOutCall(t, mux, http.MethodGet, "/admin/opt-outs", nil)
	require.Equal(t, http.StatusOK, code)
	assert.Len(t, out["items"], 2)
}

func TestOptOutAdmin_AddValidates(t *testing.T) {
	mux, store, sources, _, _ := optOutHarness(t)
	for name, body := range map[string]map[string]any{
		"no reason":        {"kind": "domain", "value": "example.org", "reason": ""},
		"unknown kind":     {"kind": "robots", "value": "example.org", "reason": "x"},
		"bad domain":       {"kind": "domain", "value": "nodot", "reason": "x"},
		"bad date":         {"kind": "domain", "value": "example.org", "reason": "x", "requested_at": "yesterday"},
		"future date":      {"kind": "domain", "value": "example.org", "reason": "x", "requested_at": "2027-01-01"},
		"prefix with path": {"kind": "url_prefix", "value": "https://boards.greenhouse.io", "reason": "x"},
	} {
		code, _ := optOutCall(t, mux, http.MethodPost, "/admin/opt-outs", body)
		assert.Equal(t, http.StatusBadRequest, code, name)
	}
	assert.Empty(t, store.rows)
	assert.Empty(t, sources.stopped)
}

// Removing a site takes it off the list; its stopped sources stay stopped.
func TestOptOutAdmin_Remove(t *testing.T) {
	mux, store, sources, _, refreshed := optOutHarness(t)
	code, _ := optOutCall(t, mux, http.MethodPost, "/admin/opt-outs", map[string]any{
		"kind": "domain", "value": "brightermonday.co.ke", "reason": "takedown notice",
	})
	require.Equal(t, http.StatusCreated, code)
	var id string
	for k := range store.rows {
		id = k
	}
	code, _ = optOutCall(t, mux, http.MethodDelete, "/admin/opt-outs/"+id, nil)
	require.Equal(t, http.StatusBadRequest, code, "removing needs a reason")
	require.Len(t, store.rows, 1)
	code, _ = optOutCall(t, mux, http.MethodDelete, "/admin/opt-outs/"+id+"?reason=the+site+allowed+it", nil)
	require.Equal(t, http.StatusOK, code)
	assert.Empty(t, store.rows)
	assert.Contains(t, sources.stopped, "s-bm", "removing the entry does not restart the source")
	assert.Equal(t, 2, *refreshed)

	code, _ = optOutCall(t, mux, http.MethodDelete, "/admin/opt-outs/"+id+"?reason=again", nil)
	assert.Equal(t, http.StatusNotFound, code)
}

func TestOptOutAdmin_RequiresAdmin(t *testing.T) {
	mux, _, _, _, _ := optOutHarness(t)
	req := httptest.NewRequest(http.MethodGet, "/admin/opt-outs", nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	assert.Equal(t, http.StatusUnauthorized, rr.Code)
}
