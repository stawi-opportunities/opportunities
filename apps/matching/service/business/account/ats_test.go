package account

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/golang-jwt/jwt/v5"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"

	atsv1 "github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1"
	"github.com/stawi-opportunities/opportunities/apps/ats/gen/ats/v1/atsv1connect"
)

// stubATS answers the candidate RPCs and records the bearer token each call
// carried.
type stubATS struct {
	atsv1connect.UnimplementedAtsServiceHandler
	mu     sync.Mutex
	tokens []string
	pages  [][]*atsv1.Application
}

func (s *stubATS) record(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if info, ok := connect.CallInfoForServerContext(ctx); ok {
		s.tokens = append(s.tokens, info.RequestHeader().Get("Authorization"))
	}
}

func (s *stubATS) ListMyApplications(ctx context.Context, req *atsv1.ListMyApplicationsRequest) (*atsv1.ListMyApplicationsResponse, error) {
	s.record(ctx)
	i := 0
	if req.GetPageToken() != "" {
		i = int(req.GetPageToken()[0] - '0')
	}
	resp := &atsv1.ListMyApplicationsResponse{Applications: s.pages[i]}
	if i+1 < len(s.pages) {
		resp.NextPageToken = string(rune('0' + i + 1))
	}
	return resp, nil
}

func (s *stubATS) DeleteMyApplications(ctx context.Context, _ *atsv1.DeleteMyApplicationsRequest) (*atsv1.DeleteMyApplicationsResponse, error) {
	s.record(ctx)
	return &atsv1.DeleteMyApplicationsResponse{Applications: 3}, nil
}

func startStubATS(t *testing.T, stub *stubATS) atsv1connect.AtsServiceClient {
	t.Helper()
	server := connect.NewServer()
	atsv1connect.RegisterAtsServiceHandler(server, stub)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return atsv1connect.NewAtsServiceClient(connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))
}

func signedIn(profileID, token string) context.Context {
	c := &security.AuthenticationClaims{ProfileID: profileID, RegisteredClaims: jwt.RegisteredClaims{Subject: profileID}}
	return security.JwtToContext(c.ClaimsToContext(context.Background()), token)
}

func TestATSApplications_ForwardsTheSeekersOwnToken(t *testing.T) {
	stub := &stubATS{pages: [][]*atsv1.Application{
		{{Id: "a1", JobTitle: "Cook", EmployerName: "Hotel", Stage: "applied", Status: "active", CoverNote: "Hello",
			ConsentAt: "2026-12-01T10:00:00Z", CreatedAt: "2026-12-01T10:00:00Z", StageRevision: 3}},
		{{Id: "a2", JobTitle: "Watchman", Status: "rejected"}},
	}}
	ats := ATSApplications{Client: startStubATS(t, stub)}
	ctx := signedIn("p1", "seeker-token")

	apps, more, err := ats.List(ctx, "p1")
	require.NoError(t, err)
	require.False(t, more)
	require.Len(t, apps, 2, "every page is read")
	require.Equal(t, "Hello", apps[0].CoverNote)
	require.Equal(t, "Hotel", apps[0].Employer)
	require.NotNil(t, apps[0].ConsentAt)
	require.Nil(t, apps[1].ConsentAt)
	require.Equal(t, int64(3), apps[0].StageRevision, "stage revision is carried for fallback dedupe")
	require.Zero(t, apps[1].StageRevision, "older ATS payloads without stage_revision still map")

	n, err := ats.Delete(ctx, "p1")
	require.NoError(t, err)
	require.Equal(t, int64(3), n)

	require.Len(t, stub.tokens, 3)
	for _, tok := range stub.tokens {
		require.Equal(t, "Bearer seeker-token", tok)
	}
}

func TestATSApplications_RefusesAnyoneButTheCaller(t *testing.T) {
	stub := &stubATS{pages: [][]*atsv1.Application{{}}}
	ats := ATSApplications{Client: startStubATS(t, stub)}
	for name, ctx := range map[string]context.Context{
		"another seeker": signedIn("p2", "tok"),
		"no claims":      context.Background(),
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ats.Delete(ctx, "p1")
			require.ErrorIs(t, err, errNotSelf)
			_, _, err = ats.List(ctx, "p1")
			require.ErrorIs(t, err, errNotSelf)
		})
	}
	_, err := ats.Delete(signedIn("p1", ""), "p1")
	require.Error(t, err, "no token to forward")
	require.Empty(t, stub.tokens, "nothing reached the ATS")
}
