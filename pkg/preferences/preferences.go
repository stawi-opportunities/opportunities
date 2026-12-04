// Package preferences keeps a person's payment currency and message
// language on their platform profile (service-profile properties), read
// and written with the person's own token.
//
// Data minimisation: only the two keys below are ever written. Nothing is
// stored in this product's database.
package preferences

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/types/known/structpb"
)

// Profile property keys (service-profile contract: global, user-writable
// by the profile owner, string values, "" clears).
const (
	PropCurrency = "preferred_currency"
	PropLanguage = "preferred_language"
)

// DefaultLanguage is the language every message has a template in.
const DefaultLanguage = "en"

// Language is one language a person may prefer.
type Language struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// supportedLanguages is the one list of languages a person may prefer.
// Messages are written in English only for now; a preference for another
// language is kept and used as templates in it are added.
var supportedLanguages = []Language{
	{Code: "en", Name: "English"},
	{Code: "sw", Name: "Kiswahili"},
	{Code: "fr", Name: "Français"},
	{Code: "ar", Name: "العربية"},
	{Code: "pt", Name: "Português"},
	{Code: "am", Name: "አማርኛ"},
	{Code: "ha", Name: "Hausa"},
	{Code: "yo", Name: "Yorùbá"},
	{Code: "zu", Name: "isiZulu"},
	{Code: "so", Name: "Soomaali"},
}

// SupportedLanguages lists the languages a person may prefer.
func SupportedLanguages() []Language { return slices.Clone(supportedLanguages) }

// Errors of a preference update.
var (
	ErrUnsupportedLanguage = errors.New("preferences: language not supported")
	ErrUnavailable         = errors.New("preferences: profile unavailable")
	ErrForbidden           = errors.New("preferences: only your own preferences")
)

// NormalizeLanguage canonicalises a BCP 47 tag to a supported code ("" for
// none). "SW", " sw " and "sw-KE" become "sw"; an unsupported language is
// ErrUnsupportedLanguage.
func NormalizeLanguage(tag string) (string, error) {
	tag = strings.ToLower(strings.TrimSpace(tag))
	if tag == "" {
		return "", nil
	}
	base, _, _ := strings.Cut(strings.ReplaceAll(tag, "_", "-"), "-")
	for _, l := range supportedLanguages {
		if l.Code == base {
			return base, nil
		}
	}
	return "", fmt.Errorf("%w: %q", ErrUnsupportedLanguage, tag)
}

// NormalizeCurrency canonicalises an ISO 4217 code ("" for none).
func NormalizeCurrency(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

// Prefs are a person's preferences; "" is none.
type Prefs struct {
	Currency string
	Language string
}

// ProfileClient is the part of the service-profile client the store uses.
type ProfileClient interface {
	GetById(context.Context, *profilev1.GetByIdRequest) (*profilev1.GetByIdResponse, error)
	Update(context.Context, *profilev1.UpdateRequest) (*profilev1.UpdateResponse, error)
}

// Store reads and writes the signed-in person's preferences on their own
// profile. Client calls service-profile without this service's
// credentials: each call carries the caller's bearer token, and
// service-profile lifts tenancy for a subject reading or updating itself.
type Store struct {
	Client ProfileClient
}

// selfCall is ctx carrying the caller's bearer token for profileID, or an
// error when the caller is not profileID or has no token.
func (s *Store) selfCall(ctx context.Context, profileID string) (context.Context, error) {
	if s == nil || s.Client == nil {
		return nil, fmt.Errorf("%w: no profile client", ErrUnavailable)
	}
	claims := security.ClaimsFromContext(ctx)
	if claims == nil {
		return nil, fmt.Errorf("%w: no claims", ErrForbidden)
	}
	if strings.TrimSpace(profileID) == "" {
		return nil, ErrForbidden
	}
	if subject, _ := claims.GetSubject(); claims.GetProfileID() != profileID && subject != profileID {
		return nil, ErrForbidden
	}
	token := security.JwtFromContext(ctx)
	if token == "" {
		return nil, fmt.Errorf("%w: no caller token", ErrUnavailable)
	}
	callCtx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+token)
	return callCtx, nil
}

// Get reads profileID's preferences (the caller's own).
func (s *Store) Get(ctx context.Context, profileID string) (Prefs, error) {
	callCtx, err := s.selfCall(ctx, profileID)
	if err != nil {
		return Prefs{}, err
	}
	resp, err := s.Client.GetById(callCtx, &profilev1.GetByIdRequest{Id: profileID})
	if err != nil {
		return Prefs{}, fmt.Errorf("%w: get profile: %w", ErrUnavailable, err)
	}
	return prefsOf(resp.GetData().GetProperties()), nil
}

// Set writes both preferences ("" clears one) on profileID's own profile
// and returns what the profile then holds.
func (s *Store) Set(ctx context.Context, profileID string, p Prefs) (Prefs, error) {
	callCtx, err := s.selfCall(ctx, profileID)
	if err != nil {
		return Prefs{}, err
	}
	props, err := structpb.NewStruct(map[string]any{
		PropCurrency: p.Currency,
		PropLanguage: p.Language,
	})
	if err != nil {
		return Prefs{}, fmt.Errorf("preferences: properties: %w", err)
	}
	resp, err := s.Client.Update(callCtx, &profilev1.UpdateRequest{Id: profileID, Properties: props})
	if err != nil {
		return Prefs{}, fmt.Errorf("%w: update profile: %w", ErrUnavailable, err)
	}
	if got := resp.GetData().GetProperties(); got != nil {
		return prefsOf(got), nil
	}
	return p, nil
}

// PreferredCurrency is the caller's preferred currency, "" when they have
// none or it cannot be read (a failed read never blocks a checkout).
func (s *Store) PreferredCurrency(ctx context.Context, profileID string) string {
	p, err := s.Get(ctx, profileID)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("preferences: preferred currency unread; using the country default")
		return ""
	}
	return p.Currency
}

func prefsOf(props *structpb.Struct) Prefs {
	str := func(k string) string {
		v := props.GetFields()[k]
		if v == nil {
			return ""
		}
		return strings.TrimSpace(v.GetStringValue())
	}
	lang, err := NormalizeLanguage(str(PropLanguage))
	if err != nil {
		lang = ""
	}
	return Prefs{Currency: NormalizeCurrency(str(PropCurrency)), Language: lang}
}
