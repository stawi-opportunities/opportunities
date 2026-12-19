package preferences_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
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

// profileAudience is the audience service-profile requires on a token.
const profileAudience = "https://api.stawi.org/profile"

// token is a JWT-shaped bearer naming its audiences, enough for the fake to
// check them the way service-profile does.
func token(t *testing.T, sub string, aud ...string) string {
	t.Helper()
	payload, err := json.Marshal(map[string]any{"sub": sub, "aud": aud})
	require.NoError(t, err)
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(payload) + ".sig"
}

// seekerToken is what the Stawi CV app holds: scopes openid, profile and
// offline_access, audience the app's own client, never the profile API.
func seekerToken(t *testing.T, profileID string) string {
	return token(t, profileID, "stawi-cv-app")
}

// serviceToken is matching's service-account token, minted for the profile
// audience.
func serviceToken(t *testing.T) string {
	return token(t, "opportunities-matching", profileAudience, "https://api.stawi.org/notification")
}

// audiences reads the aud claim of a bearer token ("" for none).
func audiences(bearer string) []string {
	parts := strings.Split(strings.TrimPrefix(bearer, "Bearer "), ".")
	if len(parts) != 3 {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil
	}
	var claims struct {
		Aud []string `json:"aud"`
	}
	if json.Unmarshal(raw, &claims) != nil {
		return nil
	}
	return claims.Aud
}

// fakeProfile behaves like service-profile: a token without the profile
// audience is refused as unauthenticated, as service-profile does
// ("token has invalid audience").
type fakeProfile struct {
	profilev1connect.UnimplementedProfileServiceHandler
	mu      sync.Mutex
	props   map[string]any
	auth    []string
	updates []map[string]any
	fail    bool
	// contacts are the profile's contacts.
	contacts []*profilev1.ContactObject
}

func (f *fakeProfile) record(ctx context.Context) error {
	info, _ := connect.CallInfoForServerContext(ctx)
	bearer := info.RequestHeader().Get("Authorization")
	f.auth = append(f.auth, bearer)
	if !slices.Contains(audiences(bearer), profileAudience) {
		return connect.NewError(connect.CodeUnauthenticated, "token has invalid claims: token has invalid audience")
	}
	if f.fail {
		return connect.NewError(connect.CodeUnavailable, "down")
	}
	return nil
}

func (f *fakeProfile) object(id string) *profilev1.ProfileObject {
	props, _ := structpb.NewStruct(f.props)
	return &profilev1.ProfileObject{Id: id, Properties: props, Contacts: f.contacts}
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

// bearer is a client interceptor attaching a fixed token, as the
// service-account client (common/connection OAuth2 transport) does. It
// fails the test when the store already put a token on the request: the
// store must never forward the caller's own token.
func bearer(t *testing.T, tok string) connect.ClientInterceptor {
	return func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				if got := info.RequestHeader().Get("Authorization"); got != "" {
					t.Errorf("the store set Authorization %q itself", got)
				}
				info.RequestHeader().Set("Authorization", "Bearer "+tok)
			}
			return next(ctx, spec)
		}
	}
}

// newStore is a Store over a service-profile client carrying clientToken
// (matching's service credentials), "" for a client with none.
func newStore(t *testing.T, f *fakeProfile, clientToken string) *preferences.Store {
	t.Helper()
	server := connect.NewServer()
	profilev1connect.RegisterProfileServiceHandler(server, f)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	var interceptors []connect.ClientInterceptor
	if clientToken != "" {
		interceptors = append(interceptors, bearer(t, clientToken))
	}
	return preferences.NewStore(profilev1connect.NewProfileServiceClient(
		connect.NewClient(connecthttp.NewTransport(srv.Client(), srv.URL), interceptors...)))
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

// A seeker signed in with the app's token (no profile audience) reads and
// writes their preferences: the call goes with matching's own service
// credentials, never the seeker's token, and only the two preference keys
// are written.
func TestStore_SeekerTokenWithoutProfileAudience_ReadsAndWritesOwnProfile(t *testing.T) {
	f := &fakeProfile{props: map[string]any{"name": "Amina", "preferred_currency": "usd", "preferred_language": "SW"}}
	svcTok := serviceToken(t)
	s := newStore(t, f, svcTok)
	seeker := seekerToken(t, "prof_1")
	require.NotContains(t, audiences("Bearer "+seeker), profileAudience, "fixture: the seeker token lacks the profile audience")
	ctx := signedIn("prof_1", seeker)

	got, err := s.Get(ctx, "prof_1")
	require.NoError(t, err)
	require.Equal(t, preferences.Prefs{Currency: "USD", Language: "sw"}, got)

	saved, err := s.Set(ctx, "prof_1", preferences.Prefs{Currency: "KES", Language: ""})
	require.NoError(t, err)
	require.Equal(t, preferences.Prefs{Currency: "KES"}, saved)
	require.Equal(t, []map[string]any{{"preferred_currency": "KES", "preferred_language": ""}}, f.updates,
		"data minimisation: the two preference keys only")
	require.Equal(t, "Amina", f.props["name"], "other properties untouched")
	require.Equal(t, "KES", s.PreferredCurrency(ctx, "prof_1"))

	require.NotEmpty(t, f.auth)
	for _, a := range f.auth {
		require.Equal(t, "Bearer "+svcTok, a, "matching's service token, never the seeker's")
	}
}

// Forwarding the seeker's token is what failed in production: service-profile
// refuses it for the missing audience. A client without service credentials
// does not fall back to the seeker's token.
func TestStore_NeverForwardsSeekerToken(t *testing.T) {
	f := &fakeProfile{props: map[string]any{}}
	s := newStore(t, f, "")
	ctx := signedIn("prof_1", seekerToken(t, "prof_1"))

	_, err := s.Get(ctx, "prof_1")
	require.ErrorIs(t, err, preferences.ErrUnavailable)
	// The guard: the request carried no Authorization of the store's own.
	require.Equal(t, []string{""}, f.auth, "no Authorization from the store itself")
}

// The production constructor dials service-profile with this service's
// credentials only: with none configured, the seeker's token on the
// context still never reaches service-profile.
func TestNewServiceStore_NeverForwardsSeekerToken(t *testing.T) {
	st, err := preferences.NewServiceStore(context.Background(), &struct{}{}, "  ")
	require.NoError(t, err)
	require.Nil(t, st, "no uri, no store")

	f := &fakeProfile{props: map[string]any{}}
	server := connect.NewServer()
	profilev1connect.RegisterProfileServiceHandler(server, f)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	st, err = preferences.NewServiceStore(context.Background(), &struct{}{}, srv.URL)
	require.NoError(t, err)
	require.NotNil(t, st)
	_, err = st.Get(signedIn("prof_1", seekerToken(t, "prof_1")), "prof_1")
	require.ErrorIs(t, err, preferences.ErrUnavailable)
	require.Len(t, f.auth, 1)
	require.NotContains(t, f.auth[0], seekerToken(t, "prof_1"), "the seeker's token is never forwarded")
}

func TestStore_Refusals(t *testing.T) {
	f := &fakeProfile{props: map[string]any{}}
	s := newStore(t, f, serviceToken(t))
	seeker := seekerToken(t, "prof_1")

	cases := []struct {
		name      string
		ctx       context.Context
		profileID string
		want      error
	}{
		{"another person's profile", signedIn("prof_1", seeker), "someone_else", preferences.ErrForbidden},
		{"no profile id", signedIn("", seeker), "", preferences.ErrForbidden},
		{"no claims", context.Background(), "prof_1", preferences.ErrForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.Get(tc.ctx, tc.profileID)
			require.ErrorIs(t, err, tc.want)
			_, err = s.Set(tc.ctx, tc.profileID, preferences.Prefs{Currency: "USD"})
			require.ErrorIs(t, err, tc.want)
		})
	}
	require.Empty(t, f.auth, "nothing reaches service-profile")

	f.fail = true
	_, err := s.Set(signedIn("prof_1", seeker), "prof_1", preferences.Prefs{Currency: "USD"})
	require.ErrorIs(t, err, preferences.ErrUnavailable)
	require.Empty(t, s.PreferredCurrency(signedIn("prof_1", seeker), "prof_1"), "a failed read soft-fails to none")

	var nilStore *preferences.Store
	_, err = nilStore.Get(signedIn("prof_1", seeker), "prof_1")
	require.ErrorIs(t, err, preferences.ErrUnavailable)
	require.Nil(t, preferences.NewStore(nil), "no client, no store")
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

// PayerPhones are the caller's own MSISDN contacts, deduplicated; none when
// the profile cannot be read or the caller asks about another profile.
func TestStore_PayerPhones(t *testing.T) {
	f := &fakeProfile{props: map[string]any{}, contacts: []*profilev1.ContactObject{
		{Type: profilev1.ContactType_EMAIL, Detail: "amina@example.com"},
		{Type: profilev1.ContactType_MSISDN, Detail: "+256700000001"},
		{Type: profilev1.ContactType_MSISDN, Detail: " +256700000001 "},
		{Type: profilev1.ContactType_MSISDN, Detail: "254700000002"},
	}}
	s := newStore(t, f, serviceToken(t))
	ctx := signedIn("prof_1", seekerToken(t, "prof_1"))
	require.Equal(t, []string{"+256700000001", "254700000002"}, s.PayerPhones(ctx, "prof_1"))
	require.Nil(t, s.PayerPhones(ctx, "prof_2"), "another profile")

	emailOnly := newStore(t, &fakeProfile{props: map[string]any{}, contacts: []*profilev1.ContactObject{
		{Type: profilev1.ContactType_EMAIL, Detail: "amina@example.com"},
	}}, serviceToken(t))
	require.Empty(t, emailOnly.PayerPhones(ctx, "prof_1"))

	f.fail = true
	require.Nil(t, s.PayerPhones(ctx, "prof_1"), "profile unreadable")
}
