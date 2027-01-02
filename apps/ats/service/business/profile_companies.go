package business

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// Company profile property keys in service-profile, shared with the
// institution profile contract documented in service-profile's
// docs/COMPANY_PROFILES.md.
const (
	companyPropertyName        = "au_name"
	companyPropertyLogo        = "au_avater_uri"
	companyPropertyDescription = "description"
	companyPropertyWebsite     = "website"
	companyPropertyIndustry    = "industry"
	companyPropertyCountry     = "country"
	companyPropertyCity        = "city"
	companyPropertyExternalRef = "external_ref"
)

// CompanyProfileInput is the editable company brand shown to applicants.
type CompanyProfileInput struct {
	Name        string
	LogoURL     string
	Description string
	Website     string
	Industry    string
	Country     string
	City        string
}

// CompanyProfile is a company workspace's service-profile institution
// profile: one profile per workspace, reused by every job and listing.
// Verified, VerificationStatus and VerifiedAt are the workspace's employer
// verification state, not properties of the service-profile institution.
type CompanyProfile struct {
	ProfileID string
	CompanyProfileInput
	Verified           bool
	VerificationStatus string
	VerifiedAt         *time.Time
}

// CompanyProfiles stores company profiles in service-profile as institution
// profiles. CreateProfile is idempotent by externalRef: a retry returns the
// profile created the first time (never a duplicate). GetProfile returns
// the profile's current properties. UpdateProfile replaces the editable
// properties; externalRef is never changed.
type CompanyProfiles interface {
	CreateProfile(ctx context.Context, externalRef string, in CompanyProfileInput) (profileID string, err error)
	GetProfile(ctx context.Context, profileID string) (CompanyProfile, error)
	UpdateProfile(ctx context.Context, profileID string, in CompanyProfileInput) error
}

// ProfileCompanies is the service-profile implementation of CompanyProfiles.
// Client is the ATS's own service-profile client: its service-account
// credentials, the profile audience and the profile_view, profile_create and
// profile_update grants on its home partition (the platform root). A
// caller's app token has no profile audience and is never forwarded.
type ProfileCompanies struct {
	Client profilev1connect.ProfileServiceClient
}

func (p ProfileCompanies) CreateProfile(
	ctx context.Context, externalRef string, in CompanyProfileInput,
) (string, error) {
	if p.Client == nil {
		return "", fmt.Errorf("%w: profile client required", models.ErrUnavailable)
	}
	props := companyProfileProperties(in)
	props[companyPropertyExternalRef] = externalRef
	st, err := structpb.NewStruct(props)
	if err != nil {
		return "", fmt.Errorf("%w: company properties: %w", models.ErrInvalid, err)
	}
	// CreateRequest.contact is required by the wire contract (3-255 chars)
	// and an institution profile has no contact: a platform service passes
	// the external reference here; service-profile treats a non-address on
	// a platform-service institution create as contactless.
	contact := strings.TrimSpace(externalRef)
	if len(contact) < 3 {
		contact = "company-profile"
	}
	resp, err := p.Client.Create(atHomePartition(ctx), &profilev1.CreateRequest{
		Type:       profilev1.ProfileType_INSTITUTION,
		Contact:    contact,
		Properties: st,
	})
	if err != nil {
		return "", mapProfileError(err)
	}
	if resp.GetData().GetType() != profilev1.ProfileType_INSTITUTION {
		return "", fmt.Errorf("%w: profile service returned a non-institution profile", models.ErrUnavailable)
	}
	if id := strings.TrimSpace(resp.GetData().GetId()); id != "" {
		return id, nil
	}
	return "", fmt.Errorf("%w: profile service returned no profile id", models.ErrUnavailable)
}

func (p ProfileCompanies) GetProfile(ctx context.Context, profileID string) (CompanyProfile, error) {
	if p.Client == nil {
		return CompanyProfile{}, fmt.Errorf("%w: profile client required", models.ErrUnavailable)
	}
	resp, err := p.Client.GetById(atHomePartition(ctx), &profilev1.GetByIdRequest{Id: profileID})
	if err != nil {
		return CompanyProfile{}, mapProfileError(err)
	}
	return companyProfileFromObject(resp.GetData(), profileID)
}

func (p ProfileCompanies) UpdateProfile(
	ctx context.Context, profileID string, in CompanyProfileInput,
) error {
	if p.Client == nil {
		return fmt.Errorf("%w: profile client required", models.ErrUnavailable)
	}
	st, err := structpb.NewStruct(companyProfileProperties(in))
	if err != nil {
		return fmt.Errorf("%w: company properties: %w", models.ErrInvalid, err)
	}
	resp, err := p.Client.Update(atHomePartition(ctx), &profilev1.UpdateRequest{
		Id:         profileID,
		Properties: st,
	})
	if err != nil {
		return mapProfileError(err)
	}
	if resp.GetData().GetType() != profilev1.ProfileType_INSTITUTION {
		return fmt.Errorf("%w: profile service returned a non-institution profile", models.ErrUnavailable)
	}
	return nil
}

func companyProfileProperties(in CompanyProfileInput) map[string]any {
	return map[string]any{
		companyPropertyName:        in.Name,
		companyPropertyLogo:        in.LogoURL,
		companyPropertyDescription: in.Description,
		companyPropertyWebsite:     in.Website,
		companyPropertyIndustry:    in.Industry,
		companyPropertyCountry:     in.Country,
		companyPropertyCity:        in.City,
	}
}

func companyProfileFromObject(obj *profilev1.ProfileObject, profileID string) (CompanyProfile, error) {
	if obj == nil {
		return CompanyProfile{}, fmt.Errorf("%w: profile service returned no profile", models.ErrUnavailable)
	}
	if obj.GetType() != profilev1.ProfileType_INSTITUTION {
		return CompanyProfile{}, fmt.Errorf("%w: profile %s is not an institution profile", models.ErrUnavailable, profileID)
	}
	props := obj.GetProperties().AsMap()
	str := func(key string) string {
		v, _ := props[key].(string)
		return strings.TrimSpace(v)
	}
	id := strings.TrimSpace(obj.GetId())
	if id == "" {
		id = profileID
	}
	return CompanyProfile{
		ProfileID: id,
		CompanyProfileInput: CompanyProfileInput{
			Name:        str(companyPropertyName),
			LogoURL:     str(companyPropertyLogo),
			Description: str(companyPropertyDescription),
			Website:     str(companyPropertyWebsite),
			Industry:    str(companyPropertyIndustry),
			Country:     str(companyPropertyCountry),
			City:        str(companyPropertyCity),
		},
	}, nil
}

// mapProfileError keeps a validation message the caller can act on and
// hides every other service-profile failure behind ErrUnavailable (the
// handler logs the cause, never returns peer internals).
func mapProfileError(err error) error {
	var ce *connect.Error
	if errors.As(err, &ce) && ce.Code() == connect.CodeInvalidArgument {
		return fmt.Errorf("%w: %s", models.ErrInvalid, ce.Message())
	}
	return fmt.Errorf("%w: profile: %w", models.ErrUnavailable, err)
}
