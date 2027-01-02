package business

import (
	"context"
	"fmt"
	"strings"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
)

// HireProfileReader resolves a candidate's display name and contacts from
// service-profile for the internal hire import endpoint.
type HireProfileReader interface {
	CandidateInfo(ctx context.Context, profileID string) (name, phone, email string)
}

// HiresForOwner returns hired candidates across the Stawi CV Hire workspaces
// that ownerProfileID owns. Workspace membership is checked on the registry
// first; only the owned workspaces' partitions are queried.
func (s *Service) HiresForOwner(ctx context.Context, ownerProfileID string) ([]models.HiredCandidateDTO, error) {
	ownerProfileID = strings.TrimSpace(ownerProfileID)
	if ownerProfileID == "" {
		return nil, fmt.Errorf("%w: profile_id is required", models.ErrInvalid)
	}
	if s.Workspaces == nil || s.Hires == nil {
		return nil, fmt.Errorf("%w: hire storage is not configured", models.ErrUnavailable)
	}
	roles, err := s.Workspaces.ListForProfile(ctx, ownerProfileID)
	if err != nil {
		return nil, err
	}
	type workspaceMeta struct {
		id, name string
	}
	byPartition := map[string]workspaceMeta{}
	for _, wr := range roles {
		ws := wr.Workspace
		if ws == nil || wr.Role != models.RoleOwner || ws.Status != models.WorkspaceActive {
			continue
		}
		if ws.DataPartitionID == "" || ws.DataTenantID == "" {
			continue
		}
		byPartition[ws.DataPartitionID] = workspaceMeta{id: ws.ID, name: ws.Name}
	}
	out := make([]models.HiredCandidateDTO, 0)
	if len(byPartition) == 0 {
		return out, nil
	}
	partitions := make([]string, 0, len(byPartition))
	for partition := range byPartition {
		partitions = append(partitions, partition)
	}
	rows, err := s.Hires.ListHiresForPartitions(ctx, partitions)
	if err != nil {
		return nil, err
	}
	type profileInfo struct{ name, phone, email string }
	cache := map[string]profileInfo{}
	for _, row := range rows {
		ws := byPartition[row.PartitionID]
		dto := models.HiredCandidateDTO{
			WorkspaceID:   ws.id,
			WorkspaceName: ws.name,
			ApplicationID: row.ApplicationID,
			JobID:         row.JobID,
			JobTitle:      row.JobTitle,
			ProfileID:     row.ProfileID,
			EmployerName:  row.EmployerName,
			HiredAt:       row.HiredAt,
		}
		if s.HireProfiles != nil && row.ProfileID != "" &&
			!strings.HasPrefix(row.ProfileID, models.DeletedApplicantPrefix) {
			info, ok := cache[row.ProfileID]
			if !ok {
				info.name, info.phone, info.email = s.HireProfiles.CandidateInfo(ctx, row.ProfileID)
				cache[row.ProfileID] = info
			}
			dto.Name, dto.Phone, dto.Email = info.name, info.phone, info.email
		}
		out = append(out, dto)
	}
	return out, nil
}
