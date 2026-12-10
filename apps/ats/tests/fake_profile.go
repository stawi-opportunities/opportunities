package tests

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
	"github.com/antinvestor/common/v3/interceptors"
)

// ProfileAudience is the audience service-profile requires on a token.
const ProfileAudience = "https://api.stawi.org/profile"

// FakeToken is a JWT-shaped bearer naming its subject and audiences, enough
// for FakeProfile to check them the way service-profile does.
func FakeToken(sub string, aud ...string) string {
	payload, _ := json.Marshal(map[string]any{"sub": sub, "aud": aud})
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc(payload) + ".sig"
}

// AppToken is what the Stawi CV app holds for a signed-in person: scopes
// openid, profile and offline_access, audience the app's own client, never
// the profile API.
func AppToken(profileID string) string { return FakeToken(profileID, "stawi-cv-app") }

// ATSServiceToken is the ATS service-account token, minted for the profile
// audience among others.
func ATSServiceToken() string {
	return FakeToken("service-ats", ProfileAudience, "https://api.stawi.org/notification")
}

func tokenAudiences(bearer string) []string {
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

// FakeProfile is service-profile as deployed, for the ATS service account:
//   - a token without the profile audience is refused as unauthenticated
//     ("token has invalid audience"), as a Stawi CV app token is;
//   - profiles are found from the account's home partition
//     (the platform root, no tenancy headers); a call that names another
//     partition finds no profile and holds no contact_manage there;
//   - CreateContact is lookup-or-create by detail;
//   - profile contacts come back with verification hidden.
type FakeProfile struct {
	profilev1connect.UnimplementedProfileServiceHandler

	mu sync.Mutex
	// Profiles by id.
	Profiles map[string]*profilev1.ProfileObject
	// contacts by detail (lower-cased), created by CreateContact.
	contacts map[string]*profilev1.ContactObject
	// Created is every detail CreateContact was asked for, in order.
	Created []string
	// Auth is every Authorization header received, in order.
	Auth []string
	// Fail makes every call Unavailable.
	Fail bool
}

func (f *FakeProfile) admit(ctx context.Context) (homed bool, err error) {
	info, ok := connect.CallInfoForServerContext(ctx)
	if !ok {
		return false, connect.NewError(connect.CodeInternal, "no call info")
	}
	bearer := info.RequestHeader().Get("Authorization")
	f.Auth = append(f.Auth, bearer)
	if !slices.Contains(tokenAudiences(bearer), ProfileAudience) {
		return false, connect.NewError(connect.CodeUnauthenticated, "token has invalid claims: token has invalid audience")
	}
	if f.Fail {
		return false, connect.NewError(connect.CodeUnavailable, "service-profile down")
	}
	return info.RequestHeader().Get("X-Partition-Id") == "", nil
}

func (f *FakeProfile) GetById(ctx context.Context, req *profilev1.GetByIdRequest) (*profilev1.GetByIdResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	homed, err := f.admit(ctx)
	if err != nil {
		return nil, err
	}
	p, ok := f.Profiles[req.GetId()]
	if !ok || !homed {
		return nil, connect.NewError(connect.CodeNotFound, "profile not found")
	}
	out := &profilev1.ProfileObject{Id: p.GetId()}
	for _, c := range p.GetContacts() {
		out.Contacts = append(out.Contacts, &profilev1.ContactObject{Id: c.GetId(), Type: c.GetType(), Detail: c.GetDetail()})
	}
	return &profilev1.GetByIdResponse{Data: out}, nil
}

func (f *FakeProfile) CreateContact(ctx context.Context, req *profilev1.CreateContactRequest) (*profilev1.CreateContactResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	homed, err := f.admit(ctx)
	if err != nil {
		return nil, err
	}
	if !homed {
		return nil, connect.NewError(connect.CodePermissionDenied, "permission denied: service_profile contact_manage")
	}
	detail := strings.ToLower(strings.TrimSpace(req.GetContact()))
	if detail == "" {
		return nil, connect.NewError(connect.CodeInvalidArgument, "contact is empty")
	}
	f.Created = append(f.Created, detail)
	if f.contacts == nil {
		f.contacts = map[string]*profilev1.ContactObject{}
	}
	c, ok := f.contacts[detail]
	if !ok {
		typ := profilev1.ContactType_EMAIL
		if strings.HasPrefix(detail, "+") {
			typ = profilev1.ContactType_MSISDN
		}
		c = &profilev1.ContactObject{Id: "contact-" + base64.RawURLEncoding.EncodeToString([]byte(detail)), Type: typ, Detail: detail}
		f.contacts[detail] = c
	}
	return &profilev1.CreateContactResponse{Data: c}, nil
}

// ContactID is the id CreateContact gave detail, "" when none was created.
func (f *FakeProfile) ContactID(detail string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.contacts[strings.ToLower(strings.TrimSpace(detail))].GetId()
}

// Tokens is a copy of every Authorization header received, in order.
func (f *FakeProfile) Tokens() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Auth...)
}

// SetFail makes every call Unavailable (true) or answered (false).
func (f *FakeProfile) SetFail(fail bool) {
	f.mu.Lock()
	f.Fail = fail
	f.mu.Unlock()
}

// Serve starts f as a service-profile server for the test and returns its
// URL.
func (f *FakeProfile) Serve(t *testing.T) string {
	t.Helper()
	server := connect.NewServer()
	profilev1connect.RegisterProfileServiceHandler(server, f)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, server)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// Client is a service-profile client over f that attaches clientToken to
// every call, as the service-account client (common/connection OAuth2
// transport) does. It fails the test when the caller already put a token
// on the request: the caller's own token must never be forwarded.
func (f *FakeProfile) Client(t *testing.T, clientToken string) profilev1connect.ProfileServiceClient {
	t.Helper()
	url := f.Serve(t)
	bearer := func(next connect.ClientFunc) connect.ClientFunc {
		return func(ctx context.Context, spec connect.Spec) (connect.ClientStream, error) {
			if info, ok := connect.CallInfoForClientContext(ctx); ok {
				if got := info.RequestHeader().Get("Authorization"); got != "" {
					t.Errorf("the caller set Authorization %q itself", got)
				}
				info.RequestHeader().Set("Authorization", "Bearer "+clientToken)
			}
			return next(ctx, spec)
		}
	}
	// The partition interceptor is the service client's: it sends the
	// context tenancy as X-Tenant-Id/X-Partition-Id.
	return profilev1connect.NewProfileServiceClient(connect.NewClient(
		connecthttp.NewTransport(http.DefaultClient, url), bearer, interceptors.NewPartitionInfoInterceptor("opportunities-ats")))
}
