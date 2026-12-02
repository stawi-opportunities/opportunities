package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"

	"github.com/stawi-opportunities/opportunities/pkg/jobqueue"
)

type fakePostStore struct {
	phone, method string
	err           error
	statuses      []jobqueue.PostStatus

	gotProfile, gotSlug string
	gotLimit            int
	gotNetwork          string
	gotNetworkLimit     int
	gotIDs              []string
}

func (f *fakePostStore) RevealPostContact(_ context.Context, req jobqueue.RevealRequest) (string, string, error) {
	f.gotProfile, f.gotSlug, f.gotLimit = req.ProfileID, req.Slug, req.PerProfileDay
	f.gotNetwork, f.gotNetworkLimit = req.NetworkKey, req.PerNetworkDay
	return f.phone, f.method, f.err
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
	registerPostRoutes(context.Background(), mux, store, mgr, 30, 300, "test-secret")
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set("Authorization", "Bearer token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestContactRoute(t *testing.T) {
	signedIn := stubAuthenticator{subject: "seeker-1"}
	cases := []struct {
		name      string
		auth      security.Authenticator
		store     *fakePostStore
		wantCode  int
		wantBody  map[string]any
		wantError string
	}{
		{name: "no authenticator fails closed", auth: nil, store: &fakePostStore{}, wantCode: http.StatusServiceUnavailable},
		{name: "unverified token rejected", auth: stubAuthenticator{}, store: &fakePostStore{}, wantCode: http.StatusForbidden},
		{
			name: "both methods give both links", auth: signedIn,
			store:    &fakePostStore{phone: "+254712345678", method: "both"},
			wantCode: http.StatusOK,
			wantBody: map[string]any{"phone": "+254712345678", "method": "both",
				"whatsapp_url": "https://wa.me/254712345678", "tel_url": "tel:+254712345678"},
		},
		{
			name: "call only has no WhatsApp link", auth: signedIn,
			store:    &fakePostStore{phone: "+254712345678", method: "call"},
			wantCode: http.StatusOK,
			wantBody: map[string]any{"phone": "+254712345678", "method": "call", "tel_url": "tel:+254712345678"},
		},
		{
			name: "WhatsApp only has no tel link", auth: signedIn,
			store:    &fakePostStore{phone: "+254712345678", method: "whatsapp"},
			wantCode: http.StatusOK,
			wantBody: map[string]any{"phone": "+254712345678", "method": "whatsapp", "whatsapp_url": "https://wa.me/254712345678"},
		},
		{name: "not available", auth: signedIn, store: &fakePostStore{err: jobqueue.ErrContactNotAvailable},
			wantCode: http.StatusNotFound, wantError: "not_available"},
		{name: "daily limit", auth: signedIn, store: &fakePostStore{err: jobqueue.ErrContactRevealLimit},
			wantCode: http.StatusTooManyRequests, wantError: "reveal_limit"},
		{name: "store failure", auth: signedIn, store: &fakePostStore{err: errors.New("db down")},
			wantCode: http.StatusInternalServerError, wantError: "reveal_failed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := servePosts(t, tc.store, tc.auth, "/opportunities/house-help-abc/contact")

			require.Equal(t, tc.wantCode, rec.Code, rec.Body.String())
			require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
			if tc.wantBody != nil {
				var got map[string]any
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
				require.Equal(t, tc.wantBody, got)
				require.Equal(t, "seeker-1", tc.store.gotProfile)
				require.Equal(t, "house-help-abc", tc.store.gotSlug)
				require.Equal(t, 30, tc.store.gotLimit)
				require.Len(t, tc.store.gotNetwork, 64, "the caller's network, hashed")
				require.Equal(t, 300, tc.store.gotNetworkLimit)
			}
			if tc.wantError != "" {
				var got errorEnvelope
				require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
				require.Equal(t, tc.wantError, got.Error.Code)
				require.NotContains(t, rec.Body.String(), "+254")
			}
		})
	}
}

func TestPostStatusRoute(t *testing.T) {
	signedIn := stubAuthenticator{subject: "poster-1"}
	t.Run("requires a verified token", func(t *testing.T) {
		rec := servePosts(t, &fakePostStore{}, stubAuthenticator{}, "/posts/status?ids=a")
		require.Equal(t, http.StatusForbidden, rec.Code)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	})
	t.Run("returns the caller's posts", func(t *testing.T) {
		store := &fakePostStore{statuses: []jobqueue.PostStatus{{JobID: "a", Slug: "s-a", State: jobqueue.PostStateLive, Reveals: 3}}}
		rec := servePosts(t, store, signedIn, "/posts/status?ids=a,%20b,,a")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		require.Equal(t, "poster-1", store.gotProfile)
		require.Equal(t, []string{"a", "b", "a"}, store.gotIDs)
		require.JSONEq(t, `{"posts":[{"id":"a","slug":"s-a","state":"live","reveals":3}]}`, rec.Body.String())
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
