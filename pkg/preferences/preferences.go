// Package preferences keeps a person's payment currency and message
// language on their platform profile (service-profile properties), read
// and written by this service on the person's behalf.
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
// profile. Client is this service's own service-profile client (its
// service-account credentials, profile audience, profile_view and
// profile_update grants). A seeker's token cannot be forwarded: it carries
// only openid/profile/offline_access, not the profile API audience, and
// service-profile refuses it. The store itself enforces that a caller only
// ever reads or writes their own profile.
type Store struct {
	Client ProfileClient
}

// NewStore is a Store over client, nil when there is no client.
func NewStore(client ProfileClient) *Store {
	if client == nil {
		return nil
	}
	return &Store{Client: client}
}

// checkSelf refuses a call unless the signed-in caller is profileID.
func (s *Store) checkSelf(ctx context.Context, profileID string) error {
	if s == nil || s.Client == nil {
		return fmt.Errorf("%w: no profile client", ErrUnavailable)
	}
	claims := security.ClaimsFromContext(ctx)
	if claims == nil {
		return fmt.Errorf("%w: no claims", ErrForbidden)
	}
	if strings.TrimSpace(profileID) == "" {
		return ErrForbidden
	}
	if subject, _ := claims.GetSubject(); claims.GetProfileID() != profileID && subject != profileID {
		return ErrForbidden
	}
	return nil
}

// Get reads profileID's preferences (the caller's own).
func (s *Store) Get(ctx context.Context, profileID string) (Prefs, error) {
	if err := s.checkSelf(ctx, profileID); err != nil {
		return Prefs{}, err
	}
	resp, err := s.Client.GetById(ctx, &profilev1.GetByIdRequest{Id: profileID})
	if err != nil {
		return Prefs{}, fmt.Errorf("%w: get profile: %w", ErrUnavailable, err)
	}
	return prefsOf(resp.GetData().GetProperties()), nil
}

// Set writes both preferences ("" clears one) on profileID's own profile
// and returns what the profile then holds.
func (s *Store) Set(ctx context.Context, profileID string, p Prefs) (Prefs, error) {
	if err := s.checkSelf(ctx, profileID); err != nil {
		return Prefs{}, err
	}
	props, err := structpb.NewStruct(map[string]any{
		PropCurrency: p.Currency,
		PropLanguage: p.Language,
	})
	if err != nil {
		return Prefs{}, fmt.Errorf("preferences: properties: %w", err)
	}
	resp, err := s.Client.Update(ctx, &profilev1.UpdateRequest{Id: profileID, Properties: props})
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

// PayerPhones are the phone numbers (MSISDN contacts) on the caller's own
// profile: the numbers the hosted checkout can charge by mobile money. nil
// when there are none or the profile cannot be read (the checkout is then
// priced for card).
func (s *Store) PayerPhones(ctx context.Context, profileID string) []string {
	if err := s.checkSelf(ctx, profileID); err != nil {
		return nil
	}
	resp, err := s.Client.GetById(ctx, &profilev1.GetByIdRequest{Id: profileID})
	if err != nil {
		util.Log(ctx).WithError(err).Warn("preferences: profile contacts unread; pricing the checkout for card")
		return nil
	}
	var phones []string
	for _, c := range resp.GetData().GetContacts() {
		if c.GetType() != profilev1.ContactType_MSISDN {
			continue
		}
		if d := strings.TrimSpace(c.GetDetail()); d != "" && !slices.Contains(phones, d) {
			phones = append(phones, d)
		}
	}
	return phones
}
