package business

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
)

// Employer verification checks (criteria version 1). The checks are
// deterministic and documented in docs/ops/employer-verification.md. They
// use only real signals the platform holds:
//
//   - verified_contact: the workspace recorded a verified email or phone
//     (CreateWorkspace requires one);
//   - company_name: the company profile has a real, plain-text name;
//   - company_website: the company profile has an http(s) website with a
//     public host name;
//   - posting_history: the workspace has created at least one job;
//   - moderation_clear: the catalog reports no confirmed scam flag and no
//     moderator-removed listing for the workspace.
//
// A missing/failed standing lookup fails the evaluation rather than
// assuming the history is clean.
const verificationSaveAttempts = 3

// EvaluateEmployerVerification runs the deterministic checks for one company
// workspace and persists the result idempotently. A revoked workspace stays
// revoked. The bool reports whether the status changed.
func (s *Service) EvaluateEmployerVerification(ctx context.Context, workspaceID string) (*models.EmployerVerification, bool, error) {
	ws, err := s.Workspaces.GetByID(ctx, workspaceID)
	if err != nil {
		return nil, false, err
	}
	if ws == nil {
		return nil, false, fmt.Errorf("%w: workspace not found", models.ErrNotFound)
	}
	if isPersonalWorkspace(ws) {
		return nil, false, fmt.Errorf("%w: employer verification is for company workspaces", models.ErrPrecondition)
	}
	return s.evaluateWorkspaceVerification(ctx, ws)
}

func (s *Service) evaluateWorkspaceVerification(ctx context.Context, ws *models.Workspace) (*models.EmployerVerification, bool, error) {
	if s.Verifications == nil {
		return nil, false, fmt.Errorf("%w: employer verification store not configured", models.ErrUnavailable)
	}
	existing, err := s.Verifications.Get(ctx, ws.ID)
	if err != nil {
		return nil, false, err
	}
	if existing != nil && existing.Status == models.EmployerVerificationRevoked {
		return existing, false, nil
	}

	sysCtx := repository.SystemScope(ctx, "ats employer verification")
	contactOK := s.workspaceContactVerified(ctx, ws)
	nameOK, websiteOK, err := s.companyProfileChecks(ctx, ws)
	if err != nil {
		return nil, false, err
	}
	jobs, err := s.Jobs.CountByStatus(sysCtx, ws.DataTenantID, ws.DataPartitionID, "")
	if err != nil {
		return nil, false, fmt.Errorf("ats: count workspace jobs for verification: %w", err)
	}
	postingOK := jobs > 0
	if s.Standing == nil {
		return nil, false, fmt.Errorf("%w: employer standing reader not configured", models.ErrUnavailable)
	}
	standing, err := s.Standing.EmployerStanding(ctx, ws.DataTenantID, ws.DataPartitionID)
	if err != nil {
		return nil, false, fmt.Errorf("ats: employer standing: %w", err)
	}
	moderationOK := standing.ConfirmedScamFlags == 0 && standing.RemovedListings == 0

	checks := []models.VerificationCheck{
		{Code: models.VerificationCheckContact, Passed: contactOK},
		{Code: models.VerificationCheckCompanyName, Passed: nameOK},
		{Code: models.VerificationCheckCompanyWebsite, Passed: websiteOK},
		{Code: models.VerificationCheckPostingHistory, Passed: postingOK},
		{Code: models.VerificationCheckModerationClear, Passed: moderationOK},
	}
	status := models.EmployerVerificationVerified
	for _, c := range checks {
		if !c.Passed {
			status = models.EmployerVerificationUnverified
			break
		}
	}
	raw, err := json.Marshal(models.VerificationEvidence{
		CriteriaVersion: models.VerificationCriteriaVersion,
		Checks:          checks,
	})
	if err != nil {
		return nil, false, fmt.Errorf("ats: encode verification evidence: %w", err)
	}
	now := time.Now().UTC()
	var verifiedAt *time.Time
	if status == models.EmployerVerificationVerified {
		if existing != nil && existing.Status == models.EmployerVerificationVerified && existing.VerifiedAt != nil {
			verifiedAt = existing.VerifiedAt
		} else {
			verifiedAt = &now
		}
	}
	v := &models.EmployerVerification{
		WorkspaceID: ws.ID, Status: status, EvidenceJSON: string(raw),
		EvaluatedAt: &now, VerifiedAt: verifiedAt,
	}
	var saved *models.EmployerVerification
	for attempt := 0; attempt < verificationSaveAttempts; attempt++ {
		saved, err = s.Verifications.SaveEvaluation(ctx, v)
		if err == nil {
			break
		}
		if !errors.Is(err, models.ErrConflict) {
			return nil, false, err
		}
	}
	if err != nil {
		return nil, false, err
	}
	changed := existing == nil || existing.Status != saved.Status
	return saved, changed, nil
}

// workspaceContactVerified reports whether a verified contact is recorded
// for the workspace. A legacy workspace with no timestamp can establish it
// when its owner, in their own request, proves a verified contact now.
func (s *Service) workspaceContactVerified(ctx context.Context, ws *models.Workspace) bool {
	if ws.ContactVerifiedAt != nil {
		return true
	}
	if s.Emails == nil {
		return false
	}
	sc, err := ScopeFromContext(ctx)
	if err != nil || sc.ProfileID != ws.OwnerProfileID {
		return false
	}
	verified, err := s.Emails.VerifiedContacts(ctx, sc.ProfileID)
	if err != nil {
		util.Log(ctx).WithError(err).Warn("ats: employer contact verification check failed")
		return false
	}
	if len(verified.Emails) == 0 && len(verified.Phones) == 0 {
		return false
	}
	now := time.Now().UTC()
	if err := s.Workspaces.MarkContactVerified(ctx, ws.ID, now); err != nil {
		util.Log(ctx).WithError(err).WithField("workspace_id", ws.ID).Warn("ats: verified employer contact not recorded")
		return false
	}
	ws.ContactVerifiedAt = &now
	return true
}

// companyProfileChecks checks the company name and website on the workspace's
// institution profile. A missing profile simply fails both checks.
func (s *Service) companyProfileChecks(ctx context.Context, ws *models.Workspace) (nameOK, websiteOK bool, err error) {
	if s.Companies == nil || strings.TrimSpace(ws.CompanyProfileID) == "" {
		return false, false, nil
	}
	profile, getErr := s.Companies.GetProfile(ctx, ws.CompanyProfileID)
	if getErr != nil {
		if errors.Is(getErr, models.ErrUnavailable) {
			return false, false, fmt.Errorf("ats: employer company profile: %w", getErr)
		}
		util.Log(ctx).WithError(getErr).WithField("workspace_id", ws.ID).Warn("ats: employer company profile unavailable for verification")
		return false, false, nil
	}
	_, _, nameErr := NormalizeWorkspaceName(profile.Name)
	nameOK = nameErr == nil
	websiteOK = validCompanyWebsite(profile.Website)
	return nameOK, websiteOK, nil
}

// validCompanyWebsite accepts an absolute http(s) URL with a public host
// (a dotted host name, no userinfo). The normaliser already stores websites
// with a scheme; this is the verification rule, kept independent of input
// normalisation.
func validCompanyWebsite(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return false
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.ContainsAny(host, " \t\r\n") || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	parts := strings.Split(host, ".")
	if len(parts) < 2 {
		return false
	}
	for _, label := range parts {
		if label == "" {
			return false
		}
	}
	return len(parts[len(parts)-1]) >= 2
}

// RefreshEmployerVerification re-evaluates one workspace and refreshes its
// public listings when the badge status changed. Used by the admin/ops
// refresh route; no in-process timer is involved.
func (s *Service) RefreshEmployerVerification(ctx context.Context, workspaceID string) (*models.EmployerVerification, bool, error) {
	ws, err := s.Workspaces.GetByID(ctx, workspaceID)
	if err != nil {
		return nil, false, err
	}
	if ws == nil {
		return nil, false, fmt.Errorf("%w: workspace not found", models.ErrNotFound)
	}
	if isPersonalWorkspace(ws) {
		return nil, false, fmt.Errorf("%w: employer verification is for company workspaces", models.ErrPrecondition)
	}
	v, changed, err := s.evaluateWorkspaceVerification(ctx, ws)
	if err != nil {
		return nil, false, err
	}
	if changed {
		if rerr := s.refreshListedJobs(repository.SystemScope(ctx, "ats employer verification refresh"), ws); rerr != nil {
			return v, changed, rerr
		}
	}
	return v, changed, nil
}

// VerificationRefreshResult is one workspace's outcome in a bounded refresh.
type VerificationRefreshResult struct {
	WorkspaceID string `json:"workspace_id"`
	Status      string `json:"status"`
	Changed     bool   `json:"changed"`
}

// RefreshAllEmployerVerifications evaluates up to limit active company
// workspaces (oldest first) and refreshes listings whose badge changed.
func (s *Service) RefreshAllEmployerVerifications(ctx context.Context, limit int) ([]VerificationRefreshResult, error) {
	rows, err := s.Workspaces.ListActiveCompanyWorkspaces(ctx, limit)
	if err != nil {
		return nil, err
	}
	out := make([]VerificationRefreshResult, 0, len(rows))
	for _, ws := range rows {
		v, changed, evalErr := s.evaluateWorkspaceVerification(ctx, ws)
		if evalErr != nil {
			util.Log(ctx).WithError(evalErr).WithField("workspace_id", ws.ID).Warn("ats: employer verification refresh skipped workspace")
			continue
		}
		if changed {
			if rerr := s.refreshListedJobs(repository.SystemScope(ctx, "ats employer verification refresh"), ws); rerr != nil {
				util.Log(ctx).WithError(rerr).WithField("workspace_id", ws.ID).Warn("ats: employer verification listings not refreshed")
			}
		}
		out = append(out, VerificationRefreshResult{WorkspaceID: ws.ID, Status: v.Status, Changed: changed})
	}
	return out, nil
}

// RevokeEmployerVerification records a moderator/operator revocation with
// actor and reason (audited in the same transaction) and re-publishes the
// workspace's listed jobs without the verified badge. It is idempotent and
// remains sticky across later evaluations.
func (s *Service) RevokeEmployerVerification(ctx context.Context, workspaceID, actor, reason string) (*models.EmployerVerification, error) {
	workspaceID = strings.TrimSpace(workspaceID)
	actor = strings.TrimSpace(actor)
	reason = strings.TrimSpace(reason)
	if workspaceID == "" || actor == "" || reason == "" {
		return nil, fmt.Errorf("%w: workspace_id, actor and reason are required", models.ErrInvalid)
	}
	if s.Verifications == nil {
		return nil, fmt.Errorf("%w: employer verification store not configured", models.ErrUnavailable)
	}
	ws, err := s.Workspaces.GetByID(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	if ws == nil {
		return nil, fmt.Errorf("%w: workspace not found", models.ErrNotFound)
	}
	if isPersonalWorkspace(ws) {
		return nil, fmt.Errorf("%w: employer verification is for company workspaces", models.ErrPrecondition)
	}
	v, _, err := s.Verifications.Revoke(ctx, workspaceID, actor, reason, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	// Refresh on every call (also a retry after a failed listing publish):
	// the badge must disappear from every public listing.
	if rerr := s.refreshListedJobs(repository.SystemScope(ctx, "ats employer verification revoke"), ws); rerr != nil {
		return v, fmt.Errorf("ats: revocation saved; listings not refreshed: %w", rerr)
	}
	return v, nil
}

func (s *Service) verificationOf(ctx context.Context, workspaceID string) *models.EmployerVerification {
	if s.Verifications == nil || workspaceID == "" {
		return nil
	}
	v, err := s.Verifications.Get(ctx, workspaceID)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("workspace_id", workspaceID).Warn("ats: employer verification read failed")
		return nil
	}
	return v
}

func (s *Service) applyVerification(profile *CompanyProfile, v *models.EmployerVerification) {
	if profile == nil {
		return
	}
	if v == nil {
		profile.VerificationStatus = models.EmployerVerificationUnverified
		profile.Verified = false
		profile.VerifiedAt = nil
		return
	}
	profile.VerificationStatus = v.Status
	profile.Verified = v.Status == models.EmployerVerificationVerified
	if profile.Verified {
		profile.VerifiedAt = v.VerifiedAt
	} else {
		profile.VerifiedAt = nil
	}
}
