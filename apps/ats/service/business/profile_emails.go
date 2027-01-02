package business

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/frame/v3/security"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// ProfileEmails is the signed-in person's verified email addresses and
// phone numbers, read from their own profile by this service.
//
// Client is the ATS's own service-profile client: its service-account
// credentials, the profile audience, and the profile_view grant on its home
// partition (the platform root). The caller's token cannot be forwarded: a
// Stawi CV app token carries no profile audience, and service-profile
// refuses it ("token has invalid audience"). ProfileEmails itself enforces
// that a caller only reads their own profile.
//
// Which emails: the contact the person proved at sign-in (the token's
// contact_id: an OTP-verified address, or one an identity provider
// vouched for), plus any contact service-profile reports as verified.
// service-profile renders profile contacts with verification hidden, so
// the sign-in contact is what proves an address today.
type ProfileEmails struct {
	Client profilev1connect.ProfileServiceClient
}

// VerifiedContacts is the caller's verified email addresses and phone
// numbers. It answers only for the caller themself (profileID is their
// subject).
func (p ProfileEmails) VerifiedContacts(ctx context.Context, profileID string) (VerifiedContacts, error) {
	if p.Client == nil {
		return VerifiedContacts{}, fmt.Errorf("%w: profile client required", models.ErrUnavailable)
	}
	claims := security.ClaimsFromContext(ctx)
	if claims == nil {
		return VerifiedContacts{}, fmt.Errorf("%w: missing claims", models.ErrForbidden)
	}
	if strings.TrimSpace(profileID) == "" {
		return VerifiedContacts{}, fmt.Errorf("%w: no profile to read", models.ErrForbidden)
	}
	// GetProfileID is the token's profile id, else its subject.
	if claims.GetProfileID() != profileID {
		return VerifiedContacts{}, fmt.Errorf("%w: only the caller's own emails can be read", models.ErrForbidden)
	}
	resp, err := p.Client.GetById(atHomePartition(ctx), &profilev1.GetByIdRequest{Id: profileID})
	if err != nil {
		var ce *connect.Error
		if errors.As(err, &ce) && ce.Code() == connect.CodeNotFound {
			// The caller's own profile is never NotFound unless something
			// is wrong (the profile is gone, or the read left the home
			// partition): an error, never a silent "no verified email".
			util.Log(ctx).WithField("profile_id", profileID).Error("ats: own profile not found in service-profile")
			return VerifiedContacts{}, fmt.Errorf("%w: your profile could not be read; try again later", models.ErrUnavailable)
		}
		// The reason is service-profile's: logged with its cause by the
		// handlers, never returned to the caller.
		return VerifiedContacts{}, fmt.Errorf("%w: profile: %w", models.ErrUnavailable, err)
	}
	return verifiedContacts(resp.GetData().GetContacts(), claims.GetContactID()), nil
}

// CandidateInfo resolves the public display name, phone and email of a
// profile for the internal hire import endpoint. Errors are treated as an
// unavailable detail (the hire row still imports by profile id).
func (p ProfileEmails) CandidateInfo(ctx context.Context, profileID string) (name, phone, email string) {
	profileID = strings.TrimSpace(profileID)
	if p.Client == nil || profileID == "" {
		return "", "", ""
	}
	resp, err := p.Client.GetById(atHomePartition(ctx), &profilev1.GetByIdRequest{Id: profileID})
	if err != nil || resp.GetData() == nil {
		return "", "", ""
	}
	profile := resp.GetData()
	if props := profile.GetProperties(); props != nil {
		for _, key := range []string{"name", "display_name", "full_name"} {
			if value, ok := props.AsMap()[key].(string); ok && strings.TrimSpace(value) != "" {
				name = strings.TrimSpace(value)
				break
			}
		}
	}
	if name == "" {
		name = strings.TrimPrefix(strings.TrimSpace(profile.GetHandle()), "@")
	}
	var fallbackPhone, fallbackEmail string
	for _, contact := range profile.GetContacts() {
		detail := strings.TrimSpace(contact.GetDetail())
		if detail == "" {
			continue
		}
		switch contact.GetType() {
		case profilev1.ContactType_MSISDN:
			if contact.GetVerified() && phone == "" {
				phone = detail
			} else if fallbackPhone == "" {
				fallbackPhone = detail
			}
		case profilev1.ContactType_EMAIL:
			if contact.GetVerified() && email == "" {
				email = detail
			} else if fallbackEmail == "" {
				fallbackEmail = detail
			}
		}
	}
	if phone == "" {
		phone = fallbackPhone
	}
	if email == "" {
		email = fallbackEmail
	}
	return name, phone, email
}

// atHomePartition is ctx without a bound partition, so a service-profile
// call goes out in this service account's home partition (the platform
// root): profiles are homed there, and the ATS's profile grant is there. A
// workspace or Stawi CV partition the request bound would otherwise be sent
// as X-Partition-Id, where the profile is not found.
func atHomePartition(ctx context.Context) context.Context {
	return util.SetTenancy(ctx, nil)
}

// verifiedContacts is the email and phone contacts that are verified, or
// that are the contact the person signed in with (signInContactID).
func verifiedContacts(contacts []*profilev1.ContactObject, signInContactID string) VerifiedContacts {
	signInContactID = strings.TrimSpace(signInContactID)
	seen := map[string]bool{}
	var out VerifiedContacts
	for _, c := range contacts {
		detail := strings.ToLower(strings.TrimSpace(c.GetDetail()))
		if detail == "" || seen[detail] {
			continue
		}
		if !c.GetVerified() && (signInContactID == "" || c.GetId() != signInContactID) {
			continue
		}
		switch c.GetType() {
		case profilev1.ContactType_EMAIL:
			out.Emails = append(out.Emails, detail)
		case profilev1.ContactType_MSISDN:
			out.Phones = append(out.Phones, detail)
		default:
			continue
		}
		seen[detail] = true
	}
	return out
}
