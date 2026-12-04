package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"
)

// fakeReviewProfiles is service-profile's payer-name review surface.
type fakeReviewProfiles struct {
	profilev1connect.UnimplementedProfileServiceHandler
	mu       sync.Mutex
	profiles []*profilev1.ProfileObject
	searches []*profilev1.SearchRequest
	updates  []*profilev1.UpdateRequest
	failWith error
}

func (f *fakeReviewProfiles) Search(_ context.Context, req *profilev1.SearchRequest, stream profilev1connect.ProfileServiceSearchServerStream) error {
	f.mu.Lock()
	f.searches = append(f.searches, req)
	profiles, fail := f.profiles, f.failWith
	f.mu.Unlock()
	if fail != nil {
		return fail
	}
	// service-profile streams pages; send in two messages.
	half := len(profiles) / 2
	for _, batch := range [][]*profilev1.ProfileObject{profiles[:half], profiles[half:]} {
		if err := stream.Send(&profilev1.SearchResponse{Data: batch}); err != nil {
			return err
		}
	}
	return nil
}

func (f *fakeReviewProfiles) Update(_ context.Context, req *profilev1.UpdateRequest) (*profilev1.UpdateResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return nil, f.failWith
	}
	f.updates = append(f.updates, req)
	return &profilev1.UpdateResponse{Data: &profilev1.ProfileObject{Id: req.GetId()}}, nil
}

func reviewMux(t *testing.T, f *fakeReviewProfiles) *http.ServeMux {
	t.Helper()
	server := connect.NewServer()
	profilev1connect.RegisterProfileServiceHandler(server, f)
	pm := http.NewServeMux()
	connecthttp.Mount(pm, server)
	srv := httptest.NewServer(pm)
	t.Cleanup(srv.Close)
	cli := profilev1connect.NewProfileServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
	mux := http.NewServeMux()
	registerPayerReviewsAdmin(mux, cli)
	return mux
}

func profileWithIdentity(t *testing.T, id, handle, name string, identity any) *profilev1.ProfileObject {
	t.Helper()
	props := map[string]any{"name": name}
	switch v := identity.(type) {
	case string:
		props[payerIdentityProp] = v
	case nil:
	default:
		raw, err := json.Marshal(v)
		require.NoError(t, err)
		props[payerIdentityProp] = string(raw)
	}
	s, err := structpb.NewStruct(props)
	require.NoError(t, err)
	return &profilev1.ProfileObject{Id: id, Handle: handle, Properties: s}
}

func TestPayerReviews_ListMapsTheReview(t *testing.T) {
	f := &fakeReviewProfiles{profiles: []*profilev1.ProfileObject{
		profileWithIdentity(t, "prof_1", "amina.w", "Amina Wanjiru", map[string]any{
			"status": "review", "reasons": []string{"profile_name_mismatch", "many_payer_names"},
			"evaluated_at": "2026-12-01T10:00:00Z", "profile_name": "Amina Wanjiru",
			"names": []map[string]any{
				{"name": "JOHN DOE", "provider": "mpesa", "first_seen": "2026-11-01T00:00:00Z",
					"last_seen": "2026-11-20T00:00:00Z", "count": 2, "matches_profile": false, "future": "ignored"},
			},
			"shared_contact_profiles": 3, "shared_name_profiles": 1, "unknown_field": true,
		}),
		profileWithIdentity(t, "prof_2", "", "Bare", nil),
		profileWithIdentity(t, "prof_3", "", "Broken", "{not json"),
	}}
	mux := reviewMux(t, f)

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, asVerified(httptest.NewRequest(http.MethodGet, "/admin/payer-reviews?count=10&page=2", nil), operatorClaims("admin")))
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Equal(t, "no-store", rr.Header().Get("Cache-Control"))

	require.Len(t, f.searches, 1)
	require.Equal(t, "review", f.searches[0].GetExtras().AsMap()[payerReviewExtra], "defaults to the review queue")
	require.Equal(t, int64(20), f.searches[0].GetPage(), "page 2 of 10 is row offset 20")
	require.Equal(t, int32(10), f.searches[0].GetCount())

	var got payerReviewList
	require.NoError(t, json.Unmarshal(rr.Body.Bytes(), &got))
	require.Equal(t, "review", got.Status)
	require.Equal(t, 3, got.Count)
	require.False(t, got.HasMore)
	require.Equal(t, payerReview{
		ProfileID: "prof_1", Handle: "amina.w", ProfileName: "Amina Wanjiru", Status: "review",
		Reasons: []string{"profile_name_mismatch", "many_payer_names"},
		Names: []payerName{{Name: "JOHN DOE", Provider: "mpesa", FirstSeen: "2026-11-01T00:00:00Z",
			LastSeen: "2026-11-20T00:00:00Z", Count: 2, MatchesProfile: false}},
		SharedContactProfiles: 3, SharedNameProfiles: 1, EvaluatedAt: "2026-12-01T10:00:00Z",
	}, got.Items[0])
	for _, p := range got.Items[1:] {
		require.Equal(t, "unknown", p.Status, "missing or malformed identity: no names")
		require.Empty(t, p.Names)
		require.NotNil(t, p.Reasons)
	}
}

func TestPayerReviews_ListValidatesAndCaps(t *testing.T) {
	f := &fakeReviewProfiles{}
	mux := reviewMux(t, f)
	for _, target := range []string{"/admin/payer-reviews?status=bogus", "/admin/payer-reviews?page=-1", "/admin/payer-reviews?count=0", "/admin/payer-reviews?count=x"} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, asVerified(httptest.NewRequest(http.MethodGet, target, nil), operatorClaims("admin")))
		require.Equal(t, http.StatusBadRequest, rr.Code, target)
	}
	require.Empty(t, f.searches)

	for _, status := range []string{"cleared", "all"} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, asVerified(httptest.NewRequest(http.MethodGet, "/admin/payer-reviews?count=1000&status="+status, nil), operatorClaims("admin")))
		require.Equal(t, http.StatusOK, rr.Code)
	}
	require.Equal(t, "cleared", f.searches[0].GetExtras().AsMap()[payerReviewExtra])
	require.Equal(t, "all", f.searches[1].GetExtras().AsMap()[payerReviewExtra])
	require.Equal(t, int32(payerReviewMaxCount), f.searches[1].GetCount(), "capped")
}

func TestPayerReviews_AdminOnly(t *testing.T) {
	f := &fakeReviewProfiles{profiles: []*profilev1.ProfileObject{profileWithIdentity(t, "prof_1", "", "A", nil)}}
	mux := reviewMux(t, f)
	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/admin/payer-reviews", nil),
		asVerified(httptest.NewRequest(http.MethodGet, "/admin/payer-reviews", nil), operatorClaims("candidate")),
		asVerified(httptest.NewRequest(http.MethodPost, "/admin/payer-reviews/prof_1/clear", nil), operatorClaims("member")),
	} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		require.Contains(t, []int{http.StatusUnauthorized, http.StatusForbidden}, rr.Code, req.URL.Path)
		require.NotContains(t, rr.Body.String(), "prof_1")
	}
	require.Empty(t, f.searches, "service-profile never asked")
	require.Empty(t, f.updates)
}

func TestPayerReviews_ClearIsAudited(t *testing.T) {
	rec := &fakeRecorder{}
	prev := adminAudit
	adminAudit = rec
	t.Cleanup(func() { adminAudit = prev })

	f := &fakeReviewProfiles{}
	mux := reviewMux(t, f)
	rr := httptest.NewRecorder()
	req := asVerified(httptest.NewRequest(http.MethodPost, "/admin/payer-reviews/prof_1/clear", nil), operatorClaims("admin"))
	mux.ServeHTTP(rr, req)
	require.Equal(t, http.StatusOK, rr.Code, rr.Body.String())
	require.Len(t, f.updates, 1)
	require.Equal(t, "prof_1", f.updates[0].GetId())
	require.Equal(t, map[string]any{payerReviewExtra: "cleared"}, f.updates[0].GetProperties().AsMap(), "only the review flag")

	require.Len(t, rec.changes, 2, "intent and outcome")
	for _, c := range rec.changes {
		require.Equal(t, "payer_review.clear", c.Action)
		require.Equal(t, "profile", c.ResourceType)
		require.Equal(t, "prof_1", c.ResourceID)
		require.Equal(t, "p1", c.ActorID)
	}

	// Without an audit log the change is not attempted.
	adminAudit = nil
	rr = httptest.NewRecorder()
	mux.ServeHTTP(rr, asVerified(httptest.NewRequest(http.MethodPost, "/admin/payer-reviews/prof_2/clear", nil), operatorClaims("admin")))
	require.Equal(t, http.StatusServiceUnavailable, rr.Code)
	require.Len(t, f.updates, 1)
}

func TestPayerReviews_ProfileFailures(t *testing.T) {
	f := &fakeReviewProfiles{failWith: connect.NewError(connect.CodePermissionDenied, "no profile_view")}
	mux := reviewMux(t, f)
	for _, req := range []*http.Request{
		asVerified(httptest.NewRequest(http.MethodGet, "/admin/payer-reviews", nil), operatorClaims("admin")),
		asVerified(httptest.NewRequest(http.MethodPost, "/admin/payer-reviews/prof_1/clear", nil), operatorClaims("admin")),
	} {
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		require.Equal(t, http.StatusBadGateway, rr.Code, req.URL.Path)
		require.True(t, strings.Contains(rr.Body.String(), "profile_unavailable"))
	}

	mux = http.NewServeMux()
	registerPayerReviewsAdmin(mux, nil)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, asVerified(httptest.NewRequest(http.MethodGet, "/admin/payer-reviews", nil), operatorClaims("admin")))
	require.Equal(t, http.StatusServiceUnavailable, rr.Code)
}
