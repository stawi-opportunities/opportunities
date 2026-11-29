package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRelatedTerms(t *testing.T) {
	cases := []struct {
		name, title, entity string
		want                []string
	}{
		{
			name:  "role tokens without stop and seniority words",
			title: "Senior Backend Engineer (Remote) — Go / PostgreSQL", entity: "Acme",
			want: []string{"backend", "engineer", "postgresql"},
		},
		{
			name:  "at most five tokens",
			title: "Nurse Midwife Pharmacist Surgeon Dentist Radiologist", entity: "",
			want: []string{"nurse", "midwife", "pharmacist", "surgeon", "dentist"},
		},
		{
			name:  "entity phrase when the title has no token",
			title: "II - of", entity: "  World Health Org ",
			want: []string{"World Health Org"},
		},
		{
			name:  "entity query syntax is neutralised",
			title: "II - of", entity: `Acme OR -evil "x" (y)`,
			want: []string{"Acme OR evil x y"},
		},
		{name: "entity with no words", title: "", entity: `"- -"`, want: []string{}},
		{name: "nothing to match", title: "", entity: "", want: []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := relatedTerms(tc.title, tc.entity)
			if len(tc.want) == 0 {
				require.Empty(t, got)
				return
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// relatedStub serves one live source listing; the embedded nil interface
// panics on any call the related handler should not make.
type relatedStub struct {
	JobsBackend
	searchErr error
}

func (relatedStub) GetBySlug(context.Context, string) (*job, error) {
	return &job{Slug: "src", Title: "Backend Engineer", Kind: "job", Visibility: visibilityLive}, nil
}

func (s relatedStub) SearchPage(context.Context, searchRequest) (searchPage, error) {
	return searchPage{Hits: []job{{Slug: "other", Title: "Backend Dev"}}}, s.searchErr
}

func (relatedStub) SearchFiltered(context.Context, []map[string]any, int, string) ([]job, error) {
	return []job{{Slug: "recent"}}, nil
}

func TestRelatedDegradedAnswerIsNotCached(t *testing.T) {
	serve := func(b JobsBackend) *httptest.ResponseRecorder {
		mux := http.NewServeMux()
		mux.HandleFunc("GET /api/opportunities/{id}/related", publicCache(detailCache, relatedHandler(b)))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/opportunities/src/related", nil))
		return rec
	}
	ok := serve(relatedStub{})
	require.Equal(t, http.StatusOK, ok.Code)
	require.Equal(t, detailCache.header(true), ok.Header().Get("Cache-Control"))

	bad := serve(relatedStub{searchErr: errors.New("search down")})
	require.Equal(t, http.StatusOK, bad.Code, "recent listings still answer")
	require.Equal(t, cacheControlNoStore, bad.Header().Get("Cache-Control"))
}

func TestFirstRootCause(t *testing.T) {
	root := errors.New("count failed")
	require.Equal(t, root, firstRootCause(context.Canceled, root))
	require.Equal(t, root, firstRootCause(root, context.Canceled))
	require.ErrorIs(t, firstRootCause(context.Canceled, nil), context.Canceled)
	require.NoError(t, firstRootCause(nil, nil))
}
