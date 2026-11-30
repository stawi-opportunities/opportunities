package business

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"buf.build/gen/go/antinvestor/profile/connectrpc/go/v2/profile/v1/profilev1connect"
	profilev1 "buf.build/gen/go/antinvestor/profile/protocolbuffers/go/profile/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// ProfileEmails reads a profile's verified email contacts from
// service-profile (GetById, as this service account).
type ProfileEmails struct {
	Client profilev1connect.ProfileServiceClient
	// TenantID / PartitionID: the Stawi CV partition the call acts in
	// (service_ats's profile_view grant is anchored there; users sign in
	// to it).
	TenantID, PartitionID string
}

// VerifiedEmails is the profile's verified email addresses, lower-cased.
// A profile that does not exist has none.
func (p ProfileEmails) VerifiedEmails(ctx context.Context, profileID string) ([]string, error) {
	if p.Client == nil {
		return nil, fmt.Errorf("%w: profile client required", models.ErrUnavailable)
	}
	ctx = util.SetTenancy(ctx, partitionTenancy{tenant: p.TenantID, partition: p.PartitionID})
	resp, err := p.Client.GetById(ctx, &profilev1.GetByIdRequest{Id: profileID})
	if err != nil {
		var ce *connect.Error
		if errors.As(err, &ce) && ce.Code() == connect.CodeNotFound {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: profile: %w", models.ErrUnavailable, err)
	}
	return verifiedEmails(resp.GetData().GetContacts()), nil
}

func verifiedEmails(contacts []*profilev1.ContactObject) []string {
	var out []string
	for _, c := range contacts {
		if c.GetType() == profilev1.ContactType_EMAIL && c.GetVerified() && strings.TrimSpace(c.GetDetail()) != "" {
			out = append(out, strings.ToLower(strings.TrimSpace(c.GetDetail())))
		}
	}
	return out
}
