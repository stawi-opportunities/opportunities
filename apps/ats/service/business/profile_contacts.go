package business

import (
	"context"
	"errors"
	"fmt"
	"strings"

	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// ContactResolver gives the profile-service contact of an email address or
// phone number. service-notification delivers only to a profile or a
// contact id; it ignores a bare address in ContactLink.Detail.
type ContactResolver interface {
	ContactID(ctx context.Context, detail string) (string, error)
}

// ProfileContactClient is the part of service-profile ProfileContacts uses.
type ProfileContactClient interface {
	CreateContact(context.Context, *profilev1.CreateContactRequest) (*profilev1.CreateContactResponse, error)
}

// ProfileContacts resolves an address with service-profile CreateContact,
// which returns the existing contact for the address or creates it. Only a
// contact is created, never a profile: whether an invitee or an SMS poster
// gets a profile is decided where they sign in.
//
// Client is the ATS's own service-profile client (its contact_manage grant
// is on its home partition, the platform root).
type ProfileContacts struct {
	Client ProfileContactClient
}

// contactSource marks the contacts the ATS creates.
const contactSource = "opportunities_ats"

// ContactID is the id of detail's contact, created when there is none.
func (p ProfileContacts) ContactID(ctx context.Context, detail string) (string, error) {
	detail = strings.TrimSpace(detail)
	if detail == "" {
		return "", errors.New("ats: no address to resolve")
	}
	if p.Client == nil {
		return "", fmt.Errorf("%w: profile client required", models.ErrUnavailable)
	}
	extras, err := structpb.NewStruct(map[string]any{"source": contactSource})
	if err != nil {
		return "", fmt.Errorf("ats: contact extras: %w", err)
	}
	resp, err := p.Client.CreateContact(atHomePartition(ctx), &profilev1.CreateContactRequest{Contact: detail, Extras: extras})
	if err != nil {
		return "", fmt.Errorf("ats: profile CreateContact: %w", err)
	}
	id := strings.TrimSpace(resp.GetData().GetId())
	if id == "" {
		return "", errors.New("ats: profile CreateContact returned no contact id")
	}
	return id, nil
}
