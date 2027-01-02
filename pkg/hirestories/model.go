// Package hirestories stores written candidate consent for sealed hire
// stories and the sealed public stories built only from an active consent
// record. No story can exist without a consent record, and the public read
// joins the two tables so a withdrawal removes a story immediately.
package hirestories

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lib/pq"

	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// ConsentVersion identifies the exact written consent statement shown to the
// seeker. Bump it when ConsentText changes so a stale client cannot record
// consent to text the seeker did not read.
const ConsentVersion = "2027-01-02"

// ConsentText is the exact written consent statement stored on every consent
// record and shown by the candidate UI before the seeker agrees. It is the
// only text accepted for ConsentVersion.
const ConsentText = "I agree that Stawi CV may publish a short, factual hire story " +
	"about this hire on its public website and share it as described here. I choose " +
	"whether my name is hidden, shown as initials, or shown as my first name, and " +
	"I choose whether my job title and employer are shown. Stawi CV will never " +
	"publish my full name, contact details, CV, application message, or anything " +
	"an employer wrote about me. I can withdraw this consent at any time from " +
	"Settings, Privacy & data, and the published story will be removed."

// Public display-name preferences. An anonymous story is the default safe
// choice; the seeker must choose one explicitly.
const (
	DisplayAnonymous = "anonymous"
	DisplayInitials  = "initials"
	DisplayFirstName = "first_name"
)

// DisplayModes are the accepted public display-name preferences.
var DisplayModes = []string{DisplayAnonymous, DisplayInitials, DisplayFirstName}

// AllowedStoryFields are the candidate-visible fields a seeker may allow to
// be shown in their public story. Nothing else is copied to a public story.
var AllowedStoryFields = []string{"job_title", "employer"}

// DefaultPublicLimit bounds the public stories response.
const DefaultPublicLimit = 100

var (
	// ErrNotFound covers a missing record and a record owned by another
	// seeker: candidate-facing reads must not reveal which exists.
	ErrNotFound = errors.New("hirestories: not found")
	// ErrNotEligible means the application is not a verified hired outcome.
	ErrNotEligible = errors.New("hirestories: outcome is not an eligible verified hire")
	// ErrNotActive means the consent record is withdrawn or superseded.
	ErrNotActive = errors.New("hirestories: consent is not active")
	// ErrInvalidInput means a consent preference or version is invalid.
	ErrInvalidInput = errors.New("hirestories: invalid input")
)

// ConsentRecord is one append-only written consent version for a sealed hire
// story. Identity is scoped to the candidate profile and the tracker
// application; no employer-private field is stored here.
type ConsentRecord struct {
	domain.BaseModel `gorm:"embedded"`
	ProfileID        string         `gorm:"type:varchar(255);not null;index:hire_story_consents_profile_idx"`
	CandidateID      string         `gorm:"type:varchar(255);not null;default:'';index:hire_story_consents_candidate_idx"`
	ApplicationID    string         `gorm:"type:text;not null;uniqueIndex:hire_story_consents_app_version_idx,priority:1"`
	Version          int            `gorm:"not null;uniqueIndex:hire_story_consents_app_version_idx,priority:2"`
	Outcome          string         `gorm:"type:text;not null;default:'hired'"`
	ConsentVersion   string         `gorm:"type:text;not null"`
	ConsentText      string         `gorm:"type:text;not null"`
	ConsentAt        time.Time      `gorm:"not null;default:now()"`
	WithdrawnAt      *time.Time     `gorm:"index:hire_story_consents_active_idx,where:withdrawn_at IS NULL"`
	WithdrawnBy      string         `gorm:"type:varchar(255);not null;default:''"`
	WithdrawalReason string         `gorm:"type:text;not null;default:''"`
	DisplayMode      string         `gorm:"type:varchar(20);not null"`
	AllowedFields    pq.StringArray `gorm:"type:text[];not null;default:'{}'"`
	Actor            string         `gorm:"type:varchar(255);not null"`
}

func (ConsentRecord) TableName() string { return "hire_story_consents" }

// StoryRecord is a sealed public hire story built from one consent record.
// The foreign key to ConsentRecord enforces the invariant at the database
// level: a story cannot be inserted without its consent record. The public
// read also requires the consent to still be active.
type StoryRecord struct {
	domain.BaseModel `gorm:"embedded"`
	ConsentID        string         `gorm:"type:varchar(20);not null;uniqueIndex:hire_stories_consent_idx"`
	Consent          *ConsentRecord `gorm:"foreignKey:ConsentID;references:ID;constraint:OnDelete:RESTRICT" json:"-"`
	ProfileID        string         `gorm:"type:varchar(255);not null;index:hire_stories_profile_idx"`
	CandidateID      string         `gorm:"type:varchar(255);not null;default:''"`
	ApplicationID    string         `gorm:"type:text;not null;index:hire_stories_application_idx"`
	Outcome          string         `gorm:"type:text;not null;default:'hired'"`
	DisplayName      string         `gorm:"type:text;not null"`
	DisplayMode      string         `gorm:"type:varchar(20);not null"`
	AllowedFields    pq.StringArray `gorm:"type:text[];not null;default:'{}'"`
	JobTitle         string         `gorm:"type:text;not null;default:''"`
	Employer         string         `gorm:"type:text;not null;default:''"`
	PublishedAt      time.Time      `gorm:"not null;default:now()"`
	PublishedBy      string         `gorm:"type:varchar(255);not null"`
	RevokedAt        *time.Time     `gorm:"index:hire_stories_active_idx,where:revoked_at IS NULL"`
	RevokedBy        string         `gorm:"type:varchar(255);not null;default:''"`
	RevokeReason     string         `gorm:"type:text;not null;default:''"`
}

func (StoryRecord) TableName() string { return "hire_stories" }

// Schema returns the models for AutoMigrate.
func Schema() []any { return []any{&ConsentRecord{}, &StoryRecord{}} }

// ConsentView is the candidate-facing consent record; it never includes the
// candidate's internal candidate id or any employer-private field.
type ConsentView struct {
	ConsentID      string     `json:"consent_id"`
	Version        int        `json:"version"`
	ConsentVersion string     `json:"consent_version"`
	ConsentText    string     `json:"consent_text"`
	ConsentAt      time.Time  `json:"consent_at"`
	WithdrawnAt    *time.Time `json:"withdrawn_at,omitempty"`
	DisplayMode    string     `json:"display_mode"`
	AllowedFields  []string   `json:"allowed_fields"`
	Outcome        string     `json:"outcome"`
	ApplicationID  string     `json:"application_id"`
}

// View converts a consent record to its candidate-facing shape.
func (c *ConsentRecord) View() ConsentView {
	fields := []string(c.AllowedFields)
	if fields == nil {
		fields = []string{}
	}
	var withdrawn *time.Time
	if c.WithdrawnAt != nil {
		t := c.WithdrawnAt.UTC()
		withdrawn = &t
	}
	return ConsentView{
		ConsentID: c.ID, Version: c.Version, ConsentVersion: c.ConsentVersion,
		ConsentText: c.ConsentText, ConsentAt: c.ConsentAt.UTC(), WithdrawnAt: withdrawn,
		DisplayMode: c.DisplayMode, AllowedFields: fields, Outcome: c.Outcome,
		ApplicationID: c.ApplicationID,
	}
}

// EligibleOutcome is one of the seeker's verified hired outcomes, with the
// latest consent record for that application when one exists.
type EligibleOutcome struct {
	ApplicationID       string       `json:"application_id"`
	JobTitle            string       `json:"job_title"`
	Employer            string       `json:"employer,omitempty"`
	Outcome             string       `json:"outcome"`
	OutcomeVerification string       `json:"outcome_verification"`
	Consent             *ConsentView `json:"consent,omitempty"`
}

// ConsentState is the candidate's hire-story consent page payload.
type ConsentState struct {
	ConsentVersion string            `json:"consent_version"`
	ConsentText    string            `json:"consent_text"`
	AllowedFields  []string          `json:"allowed_fields"`
	DisplayModes   []string          `json:"display_modes"`
	Outcomes       []EligibleOutcome `json:"outcomes"`
}

// PublicStory is the only shape exposed to the public stories page.
type PublicStory struct {
	DisplayName string    `json:"display_name"`
	JobTitle    string    `json:"job_title,omitempty"`
	Employer    string    `json:"employer,omitempty"`
	Outcome     string    `json:"outcome"`
	PublishedAt time.Time `json:"published_at"`
}

// NormalizeAllowedFields validates and canonicalises the seeker's allowed
// public story fields.
func NormalizeAllowedFields(in []string) ([]string, error) {
	allowed := make(map[string]bool, len(AllowedStoryFields))
	for _, f := range AllowedStoryFields {
		allowed[f] = true
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		f := strings.ToLower(strings.TrimSpace(raw))
		if f == "" {
			continue
		}
		if !allowed[f] {
			return nil, fmt.Errorf("%w: unknown allowed field %q", ErrInvalidInput, raw)
		}
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out, nil
}

// ValidDisplayMode reports whether mode is an accepted display preference.
func ValidDisplayMode(mode string) bool {
	switch mode {
	case DisplayAnonymous, DisplayInitials, DisplayFirstName:
		return true
	default:
		return false
	}
}

// publicDisplayName derives the only name text a story may show from the
// seeker's display preference. It never returns the seeker's full name.
func publicDisplayName(mode, name string) string {
	const anonymous = "A Stawi CV seeker"
	tokens := strings.Fields(strings.TrimSpace(name))
	if len(tokens) == 0 {
		return anonymous
	}
	switch mode {
	case DisplayInitials:
		first := firstRuneUpper(tokens[0])
		if len(tokens) == 1 {
			return first + "."
		}
		last := firstRuneUpper(tokens[len(tokens)-1])
		return first + ". " + last + "."
	case DisplayFirstName:
		return truncateRunes(tokens[0], 80)
	default:
		return anonymous
	}
}

func firstRuneUpper(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) == 0 {
		return ""
	}
	// strings.ToUpper handles multi-byte Unicode safely.
	return strings.ToUpper(string(runes[0]))
}

func truncateRunes(s string, max int) string {
	if max <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max])
}

func allowedFieldSet(fields []string) map[string]bool {
	out := make(map[string]bool, len(fields))
	for _, f := range fields {
		out[f] = true
	}
	return out
}
