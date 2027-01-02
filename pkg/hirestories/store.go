package hirestories

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/applications"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

const maxGrantAttempts = 8

// Store owns the written-consent records and sealed hire stories.
type Store struct {
	db  func(ctx context.Context, readOnly bool) *gorm.DB
	Now func() time.Time
}

// NewStore builds the store over a Frame pool's transaction-aware DB func.
func NewStore(db func(ctx context.Context, readOnly bool) *gorm.DB) *Store {
	return &Store{db: db}
}

func (s *Store) now() time.Time {
	if s != nil && s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// GrantInput is one explicit candidate consent submission.
type GrantInput struct {
	ProfileID     string
	ApplicationID string
	DisplayMode   string
	AllowedFields []string
}

// verifiedHire reports whether a stored outcome projection is a hired
// outcome established by authenticated employer/ATS evidence or stronger.
func verifiedHire(st *applications.OutcomeStateRecord) bool {
	if st == nil || applications.Outcome(st.CurrentOutcome) != applications.OutcomeHired {
		return false
	}
	switch applications.NormalizeOutcomeVerification(applications.OutcomeVerification(st.Verification)) {
	case applications.VerificationATSReported, applications.VerificationCorroborated:
		return true
	default:
		return false
	}
}

func (s *Store) eligibleApplication(ctx context.Context, db *gorm.DB, profileID, applicationID string) (*applications.ApplicationRecord, *applications.OutcomeStateRecord, error) {
	var app applications.ApplicationRecord
	err := db.Where("application_id = ?", applicationID).Take(&app).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, fmt.Errorf("hirestories: load application: %w", err)
	}
	// Another person's application is indistinguishable from one that does
	// not exist, so candidate reads cannot probe ownership.
	if app.CandidateID != profileID {
		return nil, nil, ErrNotFound
	}
	var st applications.OutcomeStateRecord
	err = db.Where("application_id = ? AND candidate_id = ?", applicationID, profileID).Take(&st).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrNotEligible
	}
	if err != nil {
		return nil, nil, fmt.Errorf("hirestories: load outcome state: %w", err)
	}
	if !verifiedHire(&st) {
		return nil, nil, ErrNotEligible
	}
	return &app, &st, nil
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

func sameConsent(c *ConsentRecord, displayMode string, fields []string) bool {
	if c == nil || c.ConsentVersion != ConsentVersion || c.ConsentText != ConsentText {
		return false
	}
	if c.DisplayMode != displayMode || len(c.AllowedFields) != len(fields) {
		return false
	}
	for i := range fields {
		if c.AllowedFields[i] != fields[i] {
			return false
		}
	}
	return true
}

// supersedeOlder withdraws every other active consent for the same
// application and revokes every story built from an older consent. It is
// idempotent and uses conditional updates, never database locks.
func (s *Store) supersedeOlder(ctx context.Context, db *gorm.DB, profileID, applicationID, keepID, actor string, now time.Time) error {
	if err := db.Model(&ConsentRecord{}).
		Where("profile_id = ? AND application_id = ? AND id <> ? AND withdrawn_at IS NULL", profileID, applicationID, keepID).
		Updates(map[string]any{
			"withdrawn_at":      now,
			"withdrawn_by":      actor,
			"withdrawal_reason": "superseded",
			"updated_at":        now,
		}).Error; err != nil {
		return fmt.Errorf("hirestories: supersede prior consent: %w", err)
	}
	if err := db.Model(&StoryRecord{}).
		Where("profile_id = ? AND application_id = ? AND consent_id <> ? AND revoked_at IS NULL", profileID, applicationID, keepID).
		Updates(map[string]any{
			"revoked_at":    now,
			"revoked_by":    actor,
			"revoke_reason": "consent_superseded",
			"updated_at":    now,
		}).Error; err != nil {
		return fmt.Errorf("hirestories: revoke superseded story: %w", err)
	}
	return nil
}

// GrantConsent records explicit written consent for one verified hired
// outcome. Repeating the exact same consent version and preferences returns
// the same record (idempotent). A different preference or a fresh consent
// after withdrawal appends a new version, withdraws the older active consent
// and revokes stories built from it.
func (s *Store) GrantConsent(ctx context.Context, in GrantInput) (*ConsentRecord, error) {
	profileID := strings.TrimSpace(in.ProfileID)
	applicationID := strings.TrimSpace(in.ApplicationID)
	if profileID == "" || applicationID == "" {
		return nil, fmt.Errorf("%w: profile and application are required", ErrInvalidInput)
	}
	if !ValidDisplayMode(in.DisplayMode) {
		return nil, fmt.Errorf("%w: display_mode must be anonymous, initials or first_name", ErrInvalidInput)
	}
	fields, err := NormalizeAllowedFields(in.AllowedFields)
	if err != nil {
		return nil, err
	}
	db := s.db(ctx, false)
	if db == nil {
		return nil, errors.New("hirestories: database unavailable")
	}
	app, _, err := s.eligibleApplication(ctx, db, profileID, applicationID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	for attempt := 0; attempt < maxGrantAttempts; attempt++ {
		var latest ConsentRecord
		err = db.Where("application_id = ?", applicationID).Order("version DESC").Limit(1).Take(&latest).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("hirestories: load latest consent: %w", err)
		}
		if err == nil {
			if latest.ProfileID != profileID {
				return nil, ErrNotFound
			}
			if latest.WithdrawnAt == nil && sameConsent(&latest, in.DisplayMode, fields) {
				if err := s.supersedeOlder(ctx, db, profileID, applicationID, latest.ID, profileID, now); err != nil {
					return nil, err
				}
				return &latest, nil
			}
		}
		version := 1
		if err == nil {
			version = latest.Version + 1
		}
		rec := &ConsentRecord{
			BaseModel: domain.BaseModel{ID: domain.NewID(), CreatedAt: now, UpdatedAt: now},
			ProfileID: profileID, CandidateID: app.CandidateID, ApplicationID: applicationID,
			Version: version, Outcome: "hired", ConsentVersion: ConsentVersion,
			ConsentText: ConsentText, ConsentAt: now, DisplayMode: in.DisplayMode,
			AllowedFields: append([]string(nil), fields...), Actor: profileID,
		}
		if err := db.Create(rec).Error; err != nil {
			if isUniqueViolation(err) {
				continue
			}
			return nil, fmt.Errorf("hirestories: create consent: %w", err)
		}
		if err := s.supersedeOlder(ctx, db, profileID, applicationID, rec.ID, profileID, now); err != nil {
			return nil, err
		}
		return rec, nil
	}
	return nil, errors.New("hirestories: could not record consent due to concurrent updates; please retry")
}

// WithdrawConsent revokes the seeker's active consent for one application
// and immediately revokes any stories built from it. Repeating a withdrawal
// is a no-op that returns the latest consent record.
func (s *Store) WithdrawConsent(ctx context.Context, profileID, applicationID, actor string) (*ConsentRecord, bool, error) {
	profileID = strings.TrimSpace(profileID)
	applicationID = strings.TrimSpace(applicationID)
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = profileID
	}
	if profileID == "" || applicationID == "" {
		return nil, false, fmt.Errorf("%w: profile and application are required", ErrInvalidInput)
	}
	db := s.db(ctx, false)
	if db == nil {
		return nil, false, errors.New("hirestories: database unavailable")
	}
	now := s.now()
	res := db.Model(&ConsentRecord{}).
		Where("profile_id = ? AND application_id = ? AND withdrawn_at IS NULL", profileID, applicationID).
		Updates(map[string]any{
			"withdrawn_at":      now,
			"withdrawn_by":      actor,
			"withdrawal_reason": "candidate_withdrawn",
			"updated_at":        now,
		})
	if res.Error != nil {
		return nil, false, fmt.Errorf("hirestories: withdraw consent: %w", res.Error)
	}
	storyRes := db.Model(&StoryRecord{}).
		Where("profile_id = ? AND application_id = ? AND revoked_at IS NULL", profileID, applicationID).
		Updates(map[string]any{
			"revoked_at":    now,
			"revoked_by":    actor,
			"revoke_reason": "consent_withdrawn",
			"updated_at":    now,
		})
	if storyRes.Error != nil {
		return nil, false, fmt.Errorf("hirestories: revoke withdrawn story: %w", storyRes.Error)
	}
	var latest ConsentRecord
	err := db.Where("profile_id = ? AND application_id = ?", profileID, applicationID).
		Order("version DESC").Limit(1).Take(&latest).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, ErrNotFound
	}
	if err != nil {
		return nil, false, fmt.Errorf("hirestories: load consent after withdrawal: %w", err)
	}
	return &latest, res.RowsAffected > 0 || storyRes.RowsAffected > 0, nil
}

// ConsentState returns the current consent statement and the seeker's
// eligible verified hired outcomes with their latest consent record.
func (s *Store) ConsentState(ctx context.Context, profileID string) (*ConsentState, error) {
	profileID = strings.TrimSpace(profileID)
	if profileID == "" {
		return nil, fmt.Errorf("%w: profile is required", ErrInvalidInput)
	}
	db := s.db(ctx, true)
	if db == nil {
		return nil, errors.New("hirestories: database unavailable")
	}
	var apps []applications.ApplicationRecord
	if err := db.Where("candidate_id = ?", profileID).Order("created_at DESC").Find(&apps).Error; err != nil {
		return nil, fmt.Errorf("hirestories: list seeker applications: %w", err)
	}
	appByID := make(map[string]applications.ApplicationRecord, len(apps))
	for _, a := range apps {
		appByID[a.ApplicationID] = a
	}
	var states []applications.OutcomeStateRecord
	if err := db.Where("candidate_id = ? AND current_outcome = ?", profileID, string(applications.OutcomeHired)).
		Order("updated_at DESC").Find(&states).Error; err != nil {
		return nil, fmt.Errorf("hirestories: list seeker outcomes: %w", err)
	}
	var consents []ConsentRecord
	if err := db.Where("profile_id = ?", profileID).Order("version DESC").Find(&consents).Error; err != nil {
		return nil, fmt.Errorf("hirestories: list seeker consents: %w", err)
	}
	latestByApp := make(map[string]*ConsentRecord, len(consents))
	for i := range consents {
		c := &consents[i]
		if _, ok := latestByApp[c.ApplicationID]; !ok {
			latestByApp[c.ApplicationID] = c
		}
	}
	out := &ConsentState{
		ConsentVersion: ConsentVersion, ConsentText: ConsentText,
		AllowedFields: append([]string(nil), AllowedStoryFields...),
		DisplayModes:  append([]string(nil), DisplayModes...),
		Outcomes:      []EligibleOutcome{},
	}
	for i := range states {
		st := &states[i]
		if !verifiedHire(st) {
			continue
		}
		app, ok := appByID[st.ApplicationID]
		if !ok || app.CandidateID != profileID {
			continue
		}
		item := EligibleOutcome{
			ApplicationID: app.ApplicationID, JobTitle: app.JobTitle, Employer: app.EmployerName,
			Outcome:             "hired",
			OutcomeVerification: string(applications.NormalizeOutcomeVerification(applications.OutcomeVerification(st.Verification))),
		}
		if c, ok := latestByApp[app.ApplicationID]; ok {
			v := c.View()
			item.Consent = &v
		}
		out.Outcomes = append(out.Outcomes, item)
	}
	return out, nil
}

// PublishStory seals and publishes one public story from a recorded active
// consent. Admin callers must pass a consent id; there is no path to create
// a story without an active consent record.
func (s *Store) PublishStory(ctx context.Context, consentID, actor string) (*StoryRecord, error) {
	consentID = strings.TrimSpace(consentID)
	actor = strings.TrimSpace(actor)
	if actor == "" {
		actor = "admin"
	}
	if consentID == "" {
		return nil, fmt.Errorf("%w: consent_id is required", ErrInvalidInput)
	}
	db := s.db(ctx, false)
	if db == nil {
		return nil, errors.New("hirestories: database unavailable")
	}
	var consent ConsentRecord
	err := db.Where("id = ?", consentID).Take(&consent).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("hirestories: load consent: %w", err)
	}
	if consent.WithdrawnAt != nil {
		return nil, ErrNotActive
	}
	var existing StoryRecord
	err = db.Where("consent_id = ?", consent.ID).Take(&existing).Error
	if err == nil {
		return &existing, nil
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("hirestories: load existing story: %w", err)
	}
	app, _, err := s.eligibleApplication(ctx, db, consent.ProfileID, consent.ApplicationID)
	if err != nil {
		return nil, err
	}
	if app.CandidateID != consent.ProfileID {
		return nil, ErrNotFound
	}
	name := ""
	var profile domain.CandidateProfile
	pErr := db.Where("profile_id = ? AND deleted_at IS NULL", consent.ProfileID).
		Order("created_at").Limit(1).Take(&profile).Error
	if pErr == nil {
		name = profile.Name
	} else if !errors.Is(pErr, gorm.ErrRecordNotFound) {
		return nil, fmt.Errorf("hirestories: load seeker profile: %w", pErr)
	}
	allowed := allowedFieldSet([]string(consent.AllowedFields))
	jobTitle, employer := "", ""
	if allowed["job_title"] {
		jobTitle = truncateRunes(strings.TrimSpace(app.JobTitle), 200)
	}
	if allowed["employer"] {
		employer = truncateRunes(strings.TrimSpace(app.EmployerName), 200)
	}
	now := s.now()
	story := &StoryRecord{
		BaseModel: domain.BaseModel{ID: domain.NewID(), CreatedAt: now, UpdatedAt: now},
		ConsentID: consent.ID, ProfileID: consent.ProfileID, CandidateID: consent.CandidateID,
		ApplicationID: consent.ApplicationID, Outcome: consent.Outcome,
		DisplayName: publicDisplayName(consent.DisplayMode, name),
		DisplayMode: consent.DisplayMode, AllowedFields: append([]string(nil), consent.AllowedFields...),
		JobTitle: jobTitle, Employer: employer, PublishedAt: now, PublishedBy: actor,
	}
	if err := db.Create(story).Error; err != nil {
		if isUniqueViolation(err) {
			var raced StoryRecord
			if lErr := db.Where("consent_id = ?", consent.ID).Take(&raced).Error; lErr == nil {
				return &raced, nil
			}
		}
		return nil, fmt.Errorf("hirestories: create story: %w", err)
	}
	return story, nil
}

// PublicStories returns only published stories whose consent record exists
// and is still active. The join is the revocation barrier: withdrawing
// consent removes the story from the public read immediately, even before
// the story's denormalised revoked_at is written.
func (s *Store) PublicStories(ctx context.Context, limit int) ([]PublicStory, error) {
	if limit <= 0 || limit > 500 {
		limit = DefaultPublicLimit
	}
	db := s.db(ctx, true)
	if db == nil {
		return nil, errors.New("hirestories: database unavailable")
	}
	type row struct {
		DisplayName string
		JobTitle    string
		Employer    string
		Outcome     string
		PublishedAt time.Time
	}
	var rows []row
	err := db.Table("hire_stories AS s").
		Select("s.display_name, s.job_title, s.employer, s.outcome, s.published_at").
		Joins("JOIN hire_story_consents AS c ON c.id = s.consent_id AND c.deleted_at IS NULL").
		Where("s.deleted_at IS NULL AND s.revoked_at IS NULL AND c.withdrawn_at IS NULL").
		Where("c.profile_id = s.profile_id AND c.application_id = s.application_id").
		Order("s.published_at DESC, s.id DESC").
		Limit(limit).
		Scan(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("hirestories: list public stories: %w", err)
	}
	out := make([]PublicStory, 0, len(rows))
	for _, r := range rows {
		out = append(out, PublicStory{
			DisplayName: r.DisplayName, JobTitle: r.JobTitle, Employer: r.Employer,
			Outcome: r.Outcome, PublishedAt: r.PublishedAt.UTC(),
		})
	}
	return out, nil
}
