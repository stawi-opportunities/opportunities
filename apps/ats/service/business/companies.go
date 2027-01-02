package business

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"unicode"

	"github.com/pitabwire/util"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/pkg/locale"
)

const (
	maxCompanyDescription = 2000
	maxCompanyField       = 100
	maxCompanyLogoURL     = 500
	maxCompanyWebsite     = 300
)

// companyExternalRef is the stable profile-service external reference for a
// company workspace. It depends only on the owner and the workspace's
// original/settled name key, so a retry of workspace creation after a lost
// response reuses the same institution profile instead of duplicating it.
func companyExternalRef(ws *models.Workspace) string {
	sum := sha256.Sum256([]byte(ws.NameKey))
	return fmt.Sprintf("opportunities-ats:company:%s:%s", ws.OwnerProfileID, hex.EncodeToString(sum[:]))
}

// companyWorkspace returns the active bound company workspace. Personal
// workspaces (free job posts) have no company profile.
func (s *Service) companyWorkspace(ctx context.Context) (*models.Workspace, error) {
	id, err := s.currentWorkspaceID(ctx)
	if err != nil {
		return nil, err
	}
	ws, err := s.Workspaces.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if ws == nil {
		return nil, fmt.Errorf("%w: workspace not found", models.ErrNotFound)
	}
	if isPersonalWorkspace(ws) {
		return nil, fmt.Errorf("%w: company profiles are for company workspaces", models.ErrPrecondition)
	}
	return ws, nil
}

func isPersonalWorkspace(ws *models.Workspace) bool {
	return ws != nil && ws.Kind == models.WorkspaceKindPersonal
}

// provisionCompanyProfile creates the workspace's institution profile in
// service-profile. It is safe to retry: service-profile returns the profile
// with the same external_ref.
func (s *Service) provisionCompanyProfile(
	ctx context.Context, ws *models.Workspace, in CompanyProfileInput,
) (string, error) {
	if s.Companies == nil {
		return "", fmt.Errorf("%w: company profile service not configured", models.ErrUnavailable)
	}
	if strings.TrimSpace(in.Name) == "" {
		in.Name = ws.Name
	}
	return s.Companies.CreateProfile(ctx, companyExternalRef(ws), in)
}

// ensureCompanyProfile returns the workspace's company profile id, creating
// the profile for a workspace from before company profiles when needed.
func (s *Service) ensureCompanyProfile(ctx context.Context, ws *models.Workspace) (string, error) {
	if ws.CompanyProfileID != "" {
		return ws.CompanyProfileID, nil
	}
	id, err := s.provisionCompanyProfile(ctx, ws, CompanyProfileInput{Name: ws.Name})
	if err != nil {
		return "", err
	}
	if err := s.Workspaces.SetCompanyProfileID(ctx, ws.ID, id); err != nil {
		return "", err
	}
	ws.CompanyProfileID = id
	return id, nil
}

// GetCompanyProfile returns the bound company workspace's profile. A
// workspace created before company profiles gets its (name-only) profile
// here, once.
func (s *Service) GetCompanyProfile(ctx context.Context) (*CompanyProfile, error) {
	ws, err := s.companyWorkspace(ctx)
	if err != nil {
		return nil, err
	}
	if s.Companies == nil {
		return nil, fmt.Errorf("%w: company profile service not configured", models.ErrUnavailable)
	}
	if ws.CompanyProfileID == "" {
		if _, err := s.ensureCompanyProfile(ctx, ws); err != nil {
			return nil, err
		}
	}
	profile, err := s.Companies.GetProfile(ctx, ws.CompanyProfileID)
	if err != nil {
		return nil, err
	}
	if profile.ProfileID == "" {
		profile.ProfileID = ws.CompanyProfileID
	}
	if profile.Name == "" {
		profile.Name = ws.Name
	}
	s.applyVerification(&profile, s.verificationOf(ctx, ws.ID))
	return &profile, nil
}

// UpdateCompanyProfile validates and saves the bound workspace's company
// profile, renames the workspace when the name changed, and refreshes every
// listed job so its public brand is current.
func (s *Service) UpdateCompanyProfile(ctx context.Context, in CompanyProfileInput) (*CompanyProfile, error) {
	normalized, err := normalizeCompanyProfile(in)
	if err != nil {
		return nil, err
	}
	ws, err := s.companyWorkspace(ctx)
	if err != nil {
		return nil, err
	}
	if s.Companies == nil {
		return nil, fmt.Errorf("%w: company profile service not configured", models.ErrUnavailable)
	}
	normalized, err = s.resolveCompanyLogo(ctx, normalized)
	if err != nil {
		return nil, err
	}

	profileID := ws.CompanyProfileID
	nameChanged := normalized.Name != ws.Name
	if nameChanged {
		_, newKey, keyErr := NormalizeWorkspaceName(normalized.Name)
		if keyErr != nil {
			return nil, keyErr
		}
		existing, lookupErr := s.Workspaces.GetByOwnerName(ctx, ws.OwnerProfileID, newKey)
		if lookupErr != nil {
			return nil, lookupErr
		}
		if existing != nil && existing.ID != ws.ID {
			return nil, fmt.Errorf("%w: you already have a workspace named %q", models.ErrConflict, normalized.Name)
		}
	}

	if profileID == "" {
		profileID, err = s.provisionCompanyProfile(ctx, ws, normalized)
		if err != nil {
			return nil, err
		}
		if err = s.Workspaces.SetCompanyProfileID(ctx, ws.ID, profileID); err != nil {
			return nil, err
		}
	} else if err = s.Companies.UpdateProfile(ctx, profileID, normalized); err != nil {
		return nil, err
	}
	ws.CompanyProfileID = profileID

	if nameChanged {
		_, newKey, _ := NormalizeWorkspaceName(normalized.Name)
		if err := s.Workspaces.Rename(ctx, ws.ID, normalized.Name, newKey); err != nil {
			return nil, err
		}
		ws.Name, ws.NameKey = normalized.Name, newKey
		if err := s.Jobs.UpdateEmployerName(ctx, ws.DataTenantID, ws.DataPartitionID, normalized.Name); err != nil {
			return nil, err
		}
	}
	// Refresh the deterministic employer-verification checks after a profile
	// change, before refreshing the listings so the badge state in the
	// listing events is current. A standing lookup failure keeps the profile
	// save successful and the previous badge state.
	var verification *models.EmployerVerification
	if s.Verifications != nil {
		if v, _, evalErr := s.evaluateWorkspaceVerification(ctx, ws); evalErr != nil {
			util.Log(ctx).WithError(evalErr).WithField("workspace_id", ws.ID).
				Warn("ats: employer verification evaluation failed after profile update")
			verification = s.verificationOf(ctx, ws.ID)
		} else {
			verification = v
		}
	}
	if err := s.refreshListedJobs(ctx, ws); err != nil {
		util.Log(ctx).WithError(err).WithField("workspace_id", ws.ID).
			Warn("ats: listed jobs not refreshed after company profile update")
	}
	out := &CompanyProfile{ProfileID: profileID, CompanyProfileInput: normalized}
	s.applyVerification(out, verification)
	return out, nil
}

// UploadCompanyLogo validates and stores a logo image in public files media,
// saves its URL on the company profile, and refreshes listed jobs.
func (s *Service) UploadCompanyLogo(ctx context.Context, data []byte) (*CompanyProfile, error) {
	ct, err := validateCompanyLogo(data, "")
	if err != nil {
		return nil, err
	}
	if s.Logos == nil {
		return nil, fmt.Errorf("%w: logo storage not configured", models.ErrUnavailable)
	}
	current, err := s.GetCompanyProfile(ctx)
	if err != nil {
		return nil, err
	}
	stored, err := s.Logos.Store(ctx, companyLogoFilename(ct), ct, data)
	if err != nil {
		return nil, err
	}
	in := current.CompanyProfileInput
	in.LogoURL = stored
	return s.UpdateCompanyProfile(ctx, in)
}

// resolveCompanyLogo turns an external image URL into a stored public files
// URL. A URL already under our public media base is kept as-is (no re-fetch).
func (s *Service) resolveCompanyLogo(ctx context.Context, in CompanyProfileInput) (CompanyProfileInput, error) {
	if strings.TrimSpace(in.LogoURL) == "" {
		return in, nil
	}
	if s.Logos != nil && s.Logos.StoredURL(in.LogoURL) {
		return in, nil
	}
	if s.Logos == nil {
		return in, fmt.Errorf("%w: logo storage not configured", models.ErrUnavailable)
	}
	data, contentType, err := s.Logos.Fetch(ctx, in.LogoURL)
	if err != nil {
		if errors.Is(err, models.ErrInvalid) {
			return in, err
		}
		util.Log(ctx).WithError(err).Warn("ats: company logo URL fetch failed")
		return in, fmt.Errorf("%w: could not fetch the logo image from that URL; upload the file instead", models.ErrInvalid)
	}
	actualType, err := validateCompanyLogo(data, contentType)
	if err != nil {
		return in, err
	}
	stored, err := s.Logos.Store(ctx, companyLogoFilename(actualType), actualType, data)
	if err != nil {
		return in, err
	}
	in.LogoURL = stored
	return in, nil
}

func (s *Service) refreshListedJobs(ctx context.Context, ws *models.Workspace) error {
	return s.refreshListedJobsExcept(ctx, ws, "")
}

// refreshListedJobsExcept refreshes every open, listed job of ws except
// skipJobID (the job a caller is already publishing in the same request).
func (s *Service) refreshListedJobsExcept(ctx context.Context, ws *models.Workspace, skipJobID string) error {
	jobs, err := s.Jobs.ListListed(ctx, ws.DataTenantID, ws.DataPartitionID)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.ID == skipJobID {
			continue
		}
		if err := s.saveJob(ctx, j, nil, ""); err != nil {
			return fmt.Errorf("ats: refresh listed job %s: %w", j.ID, err)
		}
	}
	return nil
}

// listingCompany returns the company profile for a job's listing event, or
// nil when the job is not in a company workspace. A temporary profile
// service failure leaves the listing publishing with the workspace name.
func (s *Service) listingCompany(ctx context.Context, j *models.Job) *CompanyProfile {
	if s.Companies == nil || s.Workspaces == nil {
		return nil
	}
	ws, err := s.Workspaces.GetByPartition(ctx, j.TenantID, j.PartitionID)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("job_id", j.ID).Warn("ats: company profile lookup failed")
		return nil
	}
	if ws == nil || isPersonalWorkspace(ws) {
		return nil
	}
	if ws.CompanyProfileID == "" {
		if _, err := s.ensureCompanyProfile(ctx, ws); err != nil {
			util.Log(ctx).WithError(err).WithField("workspace_id", ws.ID).Warn("ats: company profile ensure failed")
			return nil
		}
	}
	profile, err := s.Companies.GetProfile(ctx, ws.CompanyProfileID)
	if err != nil {
		util.Log(ctx).WithError(err).WithField("workspace_id", ws.ID).Warn("ats: company profile read failed")
		return nil
	}
	if profile.ProfileID == "" {
		profile.ProfileID = ws.CompanyProfileID
	}
	if profile.Name == "" {
		profile.Name = ws.Name
	}
	s.applyVerification(&profile, s.verificationOf(ctx, ws.ID))
	return &profile
}

// normalizeCompanyProfile validates and canonicalises every company profile
// field; the resulting value is what service-profile and the public listing
// store.
func normalizeCompanyProfile(in CompanyProfileInput) (CompanyProfileInput, error) {
	name, _, err := NormalizeWorkspaceName(in.Name)
	if err != nil {
		return CompanyProfileInput{}, err
	}
	out := CompanyProfileInput{Name: name}

	logo := strings.TrimSpace(in.LogoURL)
	if logo != "" {
		if len(logo) > maxCompanyLogoURL {
			return CompanyProfileInput{}, fmt.Errorf("%w: logo URL is too long", models.ErrInvalid)
		}
		if strings.ContainsAny(logo, " \t\r\n") {
			return CompanyProfileInput{}, fmt.Errorf("%w: logo must be an http(s) image URL", models.ErrInvalid)
		}
		u, parseErr := url.Parse(logo)
		if parseErr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return CompanyProfileInput{}, fmt.Errorf("%w: logo must be an http(s) image URL", models.ErrInvalid)
		}
		out.LogoURL = logo
	}

	website := strings.TrimSpace(in.Website)
	if website != "" {
		if !strings.Contains(website, "://") {
			website = "https://" + website
		}
		if len(website) > maxCompanyWebsite {
			return CompanyProfileInput{}, fmt.Errorf("%w: website URL is too long", models.ErrInvalid)
		}
		if strings.ContainsAny(website, " \t\r\n") {
			return CompanyProfileInput{}, fmt.Errorf("%w: website must be an http(s) URL", models.ErrInvalid)
		}
		u, parseErr := url.Parse(website)
		if parseErr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			return CompanyProfileInput{}, fmt.Errorf("%w: website must be an http(s) URL", models.ErrInvalid)
		}
		u.Scheme = strings.ToLower(u.Scheme)
		out.Website = u.String()
	}

	description, err := companyText(in.Description, "description", maxCompanyDescription, true)
	if err != nil {
		return CompanyProfileInput{}, err
	}
	out.Description = description
	industry, err := companyText(in.Industry, "industry", maxCompanyField, false)
	if err != nil {
		return CompanyProfileInput{}, err
	}
	out.Industry = industry
	city, err := companyText(in.City, "city", maxCompanyField, false)
	if err != nil {
		return CompanyProfileInput{}, err
	}
	out.City = city

	countryInput := strings.TrimSpace(in.Country)
	if countryInput != "" {
		code := locale.CountryCode(countryInput)
		if code == "" {
			return CompanyProfileInput{}, fmt.Errorf("%w: country must be an ISO 3166-1 alpha-2 country code", models.ErrInvalid)
		}
		out.Country = code
	}
	return out, nil
}

func companyText(raw, field string, max int, multiline bool) (string, error) {
	s := strings.TrimSpace(raw)
	if len([]rune(s)) > max {
		return "", fmt.Errorf("%w: %s must be at most %d characters", models.ErrInvalid, field, max)
	}
	for _, r := range s {
		if unicode.IsControl(r) && (!multiline || (r != '\n' && r != '\r' && r != '\t')) {
			return "", fmt.Errorf("%w: %s must not contain control characters", models.ErrInvalid, field)
		}
	}
	return s, nil
}
