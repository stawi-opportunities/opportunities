package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

type fakePostStore struct {
	err      error
	statuses []jobqueue.PostStatus

	gotProfile string
	gotIDs     []string
}

func (f *fakePostStore) PosterPostStatuses(_ context.Context, poster string, ids []string) ([]jobqueue.PostStatus, error) {
	f.gotProfile, f.gotIDs = poster, ids
	return f.statuses, f.err
}

type stubSecurityManager struct {
	security.Manager
	auth security.Authenticator
}

func (s stubSecurityManager) GetAuthenticator(context.Context) security.Authenticator { return s.auth }

func servePosts(t *testing.T, store postStore, auth security.Authenticator, path string) *httptest.ResponseRecorder {
	t.Helper()
	mux := http.NewServeMux()
	var mgr security.Manager
	if auth != nil {
		mgr = stubSecurityManager{auth: auth}
	}
	registerPostRoutes(context.Background(), mux, store, mgr)
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

// The contact reveal is gone: posts show no contact details.
func TestContactRouteRemoved(t *testing.T) {
	rec := servePosts(t, &fakePostStore{}, stubAuthenticator{subject: "seeker-1"}, "/opportunities/house-help-abc/contact")
	require.Equal(t, http.StatusNotFound, rec.Code)
}

func TestPostStatusRoute(t *testing.T) {
	signedIn := stubAuthenticator{subject: "poster-1"}
	t.Run("requires a verified token", func(t *testing.T) {
		rec := servePosts(t, &fakePostStore{}, stubAuthenticator{}, "/posts/status?ids=a")
		require.Equal(t, http.StatusForbidden, rec.Code)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	})
	t.Run("returns the caller's posts", func(t *testing.T) {
		store := &fakePostStore{statuses: []jobqueue.PostStatus{{JobID: "a", Slug: "s-a", State: jobqueue.PostStateLive}}}
		rec := servePosts(t, store, signedIn, "/posts/status?ids=a,%20b,,a")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		require.Equal(t, "poster-1", store.gotProfile)
		require.Equal(t, []string{"a", "b", "a"}, store.gotIDs)
		require.JSONEq(t, `{"posts":[{"id":"a","slug":"s-a","state":"live"}]}`, rec.Body.String())
	})
	t.Run("no ids gives an empty list", func(t *testing.T) {
		store := &fakePostStore{statuses: []jobqueue.PostStatus{}}
		rec := servePosts(t, store, signedIn, "/posts/status")
		require.Equal(t, http.StatusOK, rec.Code)
		require.JSONEq(t, `{"posts":[]}`, rec.Body.String())
	})
	t.Run("too many ids", func(t *testing.T) {
		ids := "x"
		for range jobqueue.MaxPostStatusIDs {
			ids += ",x"
		}
		rec := servePosts(t, &fakePostStore{}, signedIn, "/posts/status?ids="+ids)
		require.Equal(t, http.StatusBadRequest, rec.Code)
	})
}
