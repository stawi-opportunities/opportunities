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

// ProfileEmails is the signed-in person's verified email addresses, read
// from their own profile with their own token.
//
// Why their token: service-authentication homes a profile in the partition
// that created it (the platform root, for a first sign-in), and
// service-profile lifts tenancy only for a subject reading itself. A
// service account asking from the Stawi CV partition gets NotFound.
//
// Which emails: the contact the person proved at sign-in (the token's
// contact_id: an OTP-verified address, or one an identity provider
// vouched for), plus any contact service-profile reports as verified.
// service-profile renders profile contacts with verification hidden, so
// the sign-in contact is what proves an address today.
type ProfileEmails struct {
	// Client calls service-profile without this service's own credentials:
	// each call carries the caller's bearer token (no tenancy headers).
	Client profilev1connect.ProfileServiceClient
}

// VerifiedEmails is the caller's verified email addresses, lower-cased.
// It answers only for the caller themself (profileID is their subject).
func (p ProfileEmails) VerifiedEmails(ctx context.Context, profileID string) ([]string, error) {
	if p.Client == nil {
		return nil, fmt.Errorf("%w: profile client required", models.ErrUnavailable)
	}
	claims := security.ClaimsFromContext(ctx)
	if claims == nil {
		return nil, fmt.Errorf("%w: missing claims", models.ErrForbidden)
	}
	if subject, _ := claims.GetSubject(); claims.GetProfileID() != profileID && subject != profileID {
		return nil, fmt.Errorf("%w: only the caller's own emails can be read", models.ErrForbidden)
	}
	token := security.JwtFromContext(ctx)
	if token == "" {
		return nil, fmt.Errorf("%w: no caller token to read the profile with", models.ErrUnavailable)
	}
	callCtx, info := connect.NewClientContext(ctx)
	info.RequestHeader().Set("Authorization", "Bearer "+token)
	resp, err := p.Client.GetById(callCtx, &profilev1.GetByIdRequest{Id: profileID})
	if err != nil {
		var ce *connect.Error
		if errors.As(err, &ce) && ce.Code() == connect.CodeNotFound {
			// Reading one's own profile is never NotFound unless something
			// is wrong (the profile is gone, or the read was not treated as
			// self-access): an error, never a silent "no verified email".
			util.Log(ctx).WithField("profile_id", profileID).Error("ats: own profile not found in service-profile")
			return nil, fmt.Errorf("%w: your profile could not be read; try again later", models.ErrUnavailable)
		}
		return nil, fmt.Errorf("%w: profile: %w", models.ErrUnavailable, err)
	}
	return verifiedEmails(resp.GetData().GetContacts(), claims.GetContactID()), nil
}

// verifiedEmails is the email contacts that are verified, or that are the
// contact the person signed in with (signInContactID).
func verifiedEmails(contacts []*profilev1.ContactObject, signInContactID string) []string {
	signInContactID = strings.TrimSpace(signInContactID)
	seen := map[string]bool{}
	var out []string
	for _, c := range contacts {
		detail := strings.ToLower(strings.TrimSpace(c.GetDetail()))
		if c.GetType() != profilev1.ContactType_EMAIL || detail == "" || seen[detail] {
			continue
		}
		if c.GetVerified() || (signInContactID != "" && c.GetId() == signInContactID) {
			seen[detail] = true
			out = append(out, detail)
		}
	}
	return out
}
