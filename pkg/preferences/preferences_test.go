package preferences_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/pitabwire/frame/v3/security"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/pkg/preferences"
)

// fakeProfile behaves like service-profile for the subject itself: reads
// and merges properties for the caller's own token only.
type fakeProfile struct {
	profilev1connect.UnimplementedProfileServiceHandler
	mu        sync.Mutex
	props     map[string]any
	auth      []string
	tenantHdr []string
	updates   []map[string]any
	fail      bool
}

func (f *fakeProfile) record(ctx context.Context) error {
	info, _ := connect.CallInfoForServerContext(ctx)
	f.auth = append(f.auth, info.RequestHeader().Get("Authorization"))
	f.tenantHdr = append(f.tenantHdr, info.RequestHeader().Get("X-Tenant-Id")+info.RequestHeader().Get("X-Partition-Id"))
	if f.fail {
		return connect.NewError(connect.CodeUnavailable, "down")
	}
	if info.RequestHeader().Get("Authorization") != "Bearer user-jwt" {
		return connect.NewError(connect.CodeNotFound, "profile not found")
	}
	return nil
}

func (f *fakeProfile) object(id string) *profilev1.ProfileObject {
	props, _ := structpb.NewStruct(f.props)
	return &profilev1.ProfileObject{Id: id, Properties: props}
}

func (f *fakeProfile) GetById(ctx context.Context, req *profilev1.GetByIdRequest) (*profilev1.GetByIdResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record(ctx); err != nil {
		return nil, err
	}
	return &profilev1.GetByIdResponse{Data: f.object(req.GetId())}, nil
}

func (f *fakeProfile) Update(ctx context.Context, req *profilev1.UpdateRequest) (*profilev1.UpdateResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.record(ctx); err != nil {
		return nil, err
	}
	in := req.GetProperties().AsMap()
	f.updates = append(f.updates, in)
	for k, v := range in {
		if v == "" {
			delete(f.props, k)
			continue
		}
		f.props[k] = v
	}
	return &profilev1.UpdateResponse{Data: f.object(req.GetId())}, nil
}

func newStore(t *testing.T, f *fakeProfile) *preferences.Store {
	t.Helper()
	server := connect.NewServer()
	profilev1connect.RegisterProfileServiceHandler(server, f)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &preferences.Store{Client: profilev1connect.NewProfileServiceClient(
		connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL)))}
}

func signedIn(profileID, jwt string) context.Context {
	c := &security.AuthenticationClaims{TenantID: "t1", PartitionID: "p1"}
	c.Subject = profileID
	ctx := c.ClaimsToContext(context.Background())
	if jwt != "" {
		ctx = security.JwtToContext(ctx, jwt)
	}
	return ctx
}

// Preferences are read and written on the caller's own profile with the
// caller's own token, no tenancy headers, and only the two preference keys
// are ever written.
func TestStore_ReadsAndWritesOwnProfile(t *testing.T) {
	f := &fakeProfile{props: map[string]any{"name": "Amina", "preferred_currency": "usd", "preferred_language": "SW"}}
	s := newStore(t, f)
	ctx := signedIn("prof_1", "user-jwt")

	got, err := s.Get(ctx, "prof_1")
	require.NoError(t, err)
	require.Equal(t, preferences.Prefs{Currency: "USD", Language: "sw"}, got)

	saved, err := s.Set(ctx, "prof_1", preferences.Prefs{Currency: "KES", Language: ""})
	require.NoError(t, err)
	require.Equal(t, preferences.Prefs{Currency: "KES"}, saved)
	require.Equal(t, []map[string]any{{"preferred_currency": "KES", "preferred_language": ""}}, f.updates,
		"data minimisation: the two preference keys only")
	require.Equal(t, "Amina", f.props["name"], "other properties untouched")
	for i := range f.auth {
		require.Equal(t, "Bearer user-jwt", f.auth[i], "the caller's own token")
		require.Empty(t, f.tenantHdr[i], "no tenancy headers: self access")
	}

	require.Equal(t, "KES", s.PreferredCurrency(ctx, "prof_1"))
}

func TestStore_Refusals(t *testing.T) {
	f := &fakeProfile{props: map[string]any{}}
	s := newStore(t, f)

	_, err := s.Get(signedIn("prof_1", "user-jwt"), "someone_else")
	require.ErrorIs(t, err, preferences.ErrForbidden, "only the caller's own profile")
	_, err = s.Get(signedIn("prof_1", ""), "prof_1")
	require.ErrorIs(t, err, preferences.ErrUnavailable, "no caller token")
	_, err = s.Get(signedIn("", "user-jwt"), "")
	require.ErrorIs(t, err, preferences.ErrForbidden, "no profile id")
	_, err = s.Get(context.Background(), "prof_1")
	require.ErrorIs(t, err, preferences.ErrForbidden, "no claims")
	require.Empty(t, f.auth, "nothing reaches service-profile")

	f.fail = true
	_, err = s.Set(signedIn("prof_1", "user-jwt"), "prof_1", preferences.Prefs{Currency: "USD"})
	require.ErrorIs(t, err, preferences.ErrUnavailable)
	require.Empty(t, s.PreferredCurrency(signedIn("prof_1", "user-jwt"), "prof_1"), "a failed read soft-fails to none")

	var nilStore *preferences.Store
	_, err = nilStore.Get(signedIn("prof_1", "user-jwt"), "prof_1")
	require.ErrorIs(t, err, preferences.ErrUnavailable)
}

func TestNormalizeLanguage(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in, want string
		wantErr  bool
	}{
		{"en", "en", false},
		{" SW ", "sw", false},
		{"sw-KE", "sw", false},
		{"pt_BR", "pt", false},
		{"so", "so", false},
		{"", "", false},
		{"de", "", true},
		{"klingon", "", true},
	}
	for _, tc := range cases {
		got, err := preferences.NormalizeLanguage(tc.in)
		if tc.wantErr {
			require.ErrorIs(t, err, preferences.ErrUnsupportedLanguage, tc.in)
			continue
		}
		require.NoError(t, err, tc.in)
		require.Equal(t, tc.want, got, tc.in)
	}
	codes := map[string]bool{}
	for _, l := range preferences.SupportedLanguages() {
		require.NotEmpty(t, l.Name)
		require.False(t, codes[l.Code], "duplicate %s", l.Code)
		codes[l.Code] = true
	}
	require.Len(t, codes, 10)
	require.True(t, codes[preferences.DefaultLanguage])
}
