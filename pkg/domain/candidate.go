package domain

import (
	"strings"
	"time"

	"github.com/lib/pq"
)

// CandidateStatus tracks the lifecycle state of a candidate profile.
type CandidateStatus string

const (
	CandidateUnverified CandidateStatus = "unverified"
	CandidateActive     CandidateStatus = "active"
	CandidatePaused     CandidateStatus = "paused"
	CandidateHired      CandidateStatus = "hired"
)

// SubscriptionTier represents the billing tier for a candidate.
type SubscriptionTier string

const (
	SubscriptionFree      SubscriptionTier = "free"
	SubscriptionTrial     SubscriptionTier = "trial"
	SubscriptionPaid      SubscriptionTier = "paid"
	SubscriptionCancelled SubscriptionTier = "cancelled"
	// SubscriptionPastDue is the paused tier: a billing subscription whose
	// paid period ended without a renewal (free tier until it is renewed;
	// plan and billing ids kept). billing.Paused.
	SubscriptionPastDue SubscriptionTier = "past_due"
	// SubscriptionSuspended: a card dispute is open on a payment of the
	// billing subscription (free tier until it is reinstated; plan, period
	// and billing ids kept). billing.Suspended.
	SubscriptionSuspended SubscriptionTier = "suspended"
)

// MatchStatus tracks the delivery and engagement state of a job match.
type MatchStatus string

const (
	MatchNew      MatchStatus = "new"
	MatchSent     MatchStatus = "sent"
	MatchViewed   MatchStatus = "viewed"
	MatchApplied  MatchStatus = "applied"
	MatchRejected MatchStatus = "rejected"
	MatchHired    MatchStatus = "hired"
)

// CandidateProfile stores all data for a registered job seeker.
type CandidateProfile struct {
	BaseModel
	// ProfileID is the platform person (JWT sub). One live job-seeker row
	// per profile: the partial unique index lets EnsureByProfileID insert
	// with ON CONFLICT DO NOTHING instead of racing a read-then-insert.
	// Legacy rows with an empty profile_id and soft-deleted rows are exempt.
	ProfileID    string           `gorm:"type:varchar(255);index;uniqueIndex:uq_candidate_profiles_profile_id,where:profile_id <> '' AND deleted_at IS NULL" json:"profile_id"`
	Status       CandidateStatus  `gorm:"type:varchar(20);not null;default:'unverified'" json:"status"`
	Subscription SubscriptionTier `gorm:"type:varchar(20);not null;default:'free'" json:"subscription"`
	AutoApply    bool             `gorm:"not null;default:false" json:"auto_apply"`

	// CV storage — binary in the platform files service; we keep only a
	// reference here. CVStorageURI is the files media id (preferred) or
	// archive key fallback; CVUrl is the content URI for download/display;
	// CVContentHash is sha256 of the uploaded bytes for change detection.
	// Extracted text is not stored on the profile — it is folded into the
	// placement summary (candidate_placement_profiles) for matching/chat.
	CVUrl         string `gorm:"type:text" json:"cv_url"`
	CVStorageURI  string `gorm:"type:text" json:"-"` // file id
	CVContentHash string `gorm:"type:varchar(64)" json:"-"`

	// Display name on the job-seeker product row (not identity login).
	Name string `gorm:"type:varchar(255)" json:"name"`

	// CVContactIDs are standalone ProfileService contact_ids from the CV
	// (CreateContact — not attached to the person profile). No phone/email
	// plaintext is stored here. Checkout/notify use profile-attached contacts only.
	CVContactIDs pq.StringArray `gorm:"type:text[];not null;default:'{}'" json:"cv_contact_ids,omitempty"`

	// AI-extracted profile fields
	CurrentTitle     string         `gorm:"type:text" json:"current_title"`
	Seniority        string         `gorm:"type:varchar(30)" json:"seniority"`
	YearsExperience  int            `gorm:"type:int" json:"years_experience"`
	Skills           pq.StringArray `gorm:"type:text[]" json:"skills"`
	StrongSkills     pq.StringArray `gorm:"type:text[]" json:"strong_skills"`
	WorkingSkills    pq.StringArray `gorm:"type:text[]" json:"working_skills"`
	ToolsFrameworks  pq.StringArray `gorm:"type:text[]" json:"tools_frameworks"`
	Certifications   string         `gorm:"type:text" json:"certifications"`
	PreferredRoles   string         `gorm:"type:text" json:"preferred_roles"`
	Industries       string         `gorm:"type:text" json:"industries"`
	Education        string         `gorm:"type:text" json:"education"`
	EducationHistory string         `gorm:"type:jsonb;default:'[]'" json:"education_history"`

	// Job preferences
	PreferredLocations string  `gorm:"type:text" json:"preferred_locations"`
	PreferredCountries string  `gorm:"type:text" json:"preferred_countries"`
	RemotePreference   string  `gorm:"type:varchar(20)" json:"remote_preference"`
	SalaryMin          float32 `gorm:"type:real" json:"salary_min"`
	SalaryMax          float32 `gorm:"type:real" json:"salary_max"`
	Currency           string  `gorm:"type:varchar(10)" json:"currency"`

	// ActiveJobLimit is how many jobs the seeker may have active at once
	// (saved or with a non-terminal application). Default 1; the server cap
	// is configured by ACTIVE_JOB_LIMIT_MAX. Lowering it never removes an
	// active job; it only pauses new automated recommendations until the
	// active count falls below the limit.
	ActiveJobLimit int `gorm:"not null;default:1" json:"active_job_limit"`

	// Onboarding domain fields
	TargetJobTitle     string `gorm:"type:text" json:"target_job_title"`
	ExperienceLevel    string `gorm:"type:varchar(30)" json:"experience_level"`
	JobSearchStatus    string `gorm:"type:varchar(30)" json:"job_search_status"`
	PreferredRegions   string `gorm:"type:text" json:"preferred_regions"`
	PreferredTimezones string `gorm:"type:text" json:"preferred_timezones"`
	USWorkAuth         *bool  `gorm:"type:bool" json:"us_work_auth"`
	NeedsSponsorship   *bool  `gorm:"type:bool" json:"needs_sponsorship"`
	WantsATSReport     bool   `gorm:"not null;default:false" json:"wants_ats_report"`
	// WorkDetails are the occupation answers the simple (no-CV) onboarding
	// asks instead of office fields: years doing the work, live-in for a
	// house help, a driving licence or own motorbike for a driver or rider.
	// Only WorkDetailKeys with their allowed values are ever stored
	// (CleanWorkDetails).
	WorkDetails WorkDetails `gorm:"type:jsonb;not null;default:'{}'" json:"work_details"`

	// Subscription billing (links to service-payment / product ledger).
	// SubscriptionID is the grant key of a one-month pass (its checkout's
	// prompt id). BillingSubscriptionID is the service-billing subscription
	// of a monthly plan; billing is the source of truth for it and this row
	// mirrors its state (tier, period end, cancel at period end).
	SubscriptionID        string `gorm:"type:varchar(255)" json:"subscription_id"`
	BillingSubscriptionID string `gorm:"type:varchar(64);not null;default:'';index:candidate_profiles_billing_sub_idx,where:billing_subscription_id <> ''" json:"billing_subscription_id,omitempty"`
	// BillingSyncedAt is when the reconciler last read the billing
	// subscription (rotates the GetSubscription sweep).
	BillingSyncedAt *time.Time `json:"-"`
	// BillingNotFoundSince is when the reconciler first read billing's
	// NotFound for BillingSubscriptionID (nil once a read succeeds). A
	// paused row is released only after NotFound persists
	// (billing.BillingNotFoundGrace), never on a single answer.
	BillingNotFoundSince *time.Time `json:"-"`
	PlanID               string     `gorm:"type:varchar(100)" json:"plan_id"`
	// CurrentPeriodEnd is when the paid period ends: the end of a one-month
	// pass (a new pass checkout extends it from max(now, CurrentPeriodEnd)),
	// or the billing subscription's current period end (renews monthly).
	CurrentPeriodEnd *time.Time `json:"current_period_end,omitempty"`
	// CancelAtPeriodEnd means the subscription will not renew (cancelled
	// in billing) or, for a pass, the holder opted out of reminders; access
	// stays until CurrentPeriodEnd either way.
	CancelAtPeriodEnd bool `gorm:"not null;default:false" json:"cancel_at_period_end"`
	// BillingCarrySeconds is unused pass time carried onto the billing
	// subscription: a pass holder who subscribes keeps the rest of the
	// pass, so the subscription's access ends this long after billing's
	// period end on every period (set when the subscription replaces the
	// pass, reset when a pass or another subscription takes over).
	BillingCarrySeconds int64 `gorm:"not null;default:0" json:"-"`
	// BillingPeriodEnd is the billing subscription's own current period
	// end: when billing charges the next renewal. It differs from
	// CurrentPeriodEnd (access until) by the carried pass days.
	BillingPeriodEnd *time.Time `gorm:"type:timestamptz" json:"-"`
	// PassReminderFor is the CurrentPeriodEnd the "pass ends soon" email
	// was sent for, and PassExpiredNoticeFor the one the "pass ended"
	// email was sent for: one of each per pass period.
	PassReminderFor      *time.Time `json:"-"`
	PassExpiredNoticeFor *time.Time `json:"-"`
	// CVNudgedAt is when the "update your CV" nudge was last sent: at most
	// one per seeker every CVNudgeGap.
	CVNudgedAt *time.Time `gorm:"type:timestamptz" json:"-"`

	// Additional profile fields
	Languages   string `gorm:"type:text" json:"languages"`
	Bio         string `gorm:"type:text" json:"bio"`
	WorkHistory string `gorm:"type:jsonb;default:'[]'" json:"work_history"`

	// Communication channel preferences (not contact details)
	CommEmail    bool `gorm:"not null;default:true" json:"comm_email"`
	CommWhatsapp bool `gorm:"not null;default:false" json:"comm_whatsapp"`
	CommTelegram bool `gorm:"not null;default:false" json:"comm_telegram"`
	CommSMS      bool `gorm:"not null;default:false" json:"comm_sms"`
	// MessageChannelsChosenAt is when the seeker last set the phone channels
	// (CommWhatsapp, CommSMS) in Settings; nil means they never chose, so
	// CommWhatsapp is only the onboarding opt-in and CommSMS is unset
	// (notify.DecideRoute).
	MessageChannelsChosenAt *time.Time `json:"message_channels_chosen_at,omitempty"`

	// Notification / digest preferences (settings UI + Trustage digest cron).
	// EmailDigest: daily | weekly | off. WeeklySummary gates the summary email;
	// MatchAlerts gates real-time match push; MarketingEmails is promotional.
	EmailDigest string `gorm:"type:varchar(20);not null;default:'weekly'" json:"email_digest"`
	// MatchAlerts and MatchAlertsChosenAt hold the seeker's own choice about
	// every-match alerts; MatchAlertsOn is the setting in effect (on for a
	// subscriber until they turn it off). MatchAlertsChosenAt is when they
	// last chose; nil means they never did.
	MatchAlerts         bool       `gorm:"not null;default:false" json:"match_alerts"`
	MatchAlertsChosenAt *time.Time `json:"match_alerts_chosen_at,omitempty"`
	WeeklySummary       bool       `gorm:"not null;default:true" json:"weekly_summary"`
	MarketingEmails     bool       `gorm:"not null;default:false" json:"marketing_emails"`
	LastDigestAt        *time.Time `json:"last_digest_at,omitempty"`

	// EmployerDiscoverable is the candidate's opt-in to being suggested to
	// employers in Stawi CV Hire (consented talent); EmployerDiscoverableAt
	// is when they opted in (nil while not discoverable). Default off.
	EmployerDiscoverable   bool       `gorm:"not null;default:false;index:candidate_profiles_discoverable_idx,where:employer_discoverable" json:"employer_discoverable"`
	EmployerDiscoverableAt *time.Time `json:"employer_discoverable_at,omitempty"`

	// MatchSeniorityWiden is the seeker's "include roles one level
	// below/above" choice from the empty shortlist: "", "below", "above" or
	// "both" (matching.SeekerProfile.AcceptBelow/AcceptAbove).
	MatchSeniorityWiden string `gorm:"type:varchar(10);not null;default:''" json:"match_seniority_widen,omitempty"`
	// MatchAvoidCountries are countries whose on-site listings the seeker
	// keeps rejecting as "wrong location" (matching.FeedbackAvoidCountries
	// derives it from their feedback; matching.SeekerProfile.AvoidCountries).
	// Never edited by hand; stated preferences always win over it.
	MatchAvoidCountries pq.StringArray `gorm:"type:text[];not null;default:'{}'" json:"-"`
	// MatchAvoidUntil is when MatchAvoidCountries stops holding (its votes
	// leave the window); readers ignore the list after it.
	MatchAvoidUntil *time.Time `json:"-"`
	// MatchAvoidResetAt is when the seeker last reset the nudge; only
	// wrong-location votes cast after it count again.
	MatchAvoidResetAt *time.Time `json:"-"`
	// MatchAvoidDirtyAt is set whenever the nudge changes and cleared once
	// the seeker's matches follow it (matching.Store.ApplyAvoidToMatches);
	// the hourly feedback sweep re-applies any left set (a failed rematch).
	MatchAvoidDirtyAt *time.Time `gorm:"index:candidate_profiles_avoid_dirty_idx,where:match_avoid_dirty_at IS NOT NULL" json:"-"`
	// MatchAvoidVersion is the optimistic concurrency token for the avoid
	// fields above: every write to them increments it, and a writer that
	// read an older version retries against the current votes/list.
	MatchAvoidVersion int64 `gorm:"not null;default:0" json:"-"`
	// FirstMatchOwedAt is set when the seeker saw the empty shortlist and was
	// promised an email for their first match; fan-out clears it when it
	// sends that email. NULL (the default, and every pre-existing row) means
	// no first-match email is owed.
	FirstMatchOwedAt *time.Time `json:"first_match_owed_at,omitempty"`
	// FirstMatchAlertedAt is when fan-out last claimed a promised
	// first-match email for sending (audit only; FirstMatchOwedAt decides).
	FirstMatchAlertedAt *time.Time `json:"first_match_alerted_at,omitempty"`

	// Matching metadata
	MatchesSent     int        `gorm:"not null;default:0" json:"matches_sent"`
	LastMatchedAt   *time.Time `json:"last_matched_at"`
	LastContactedAt *time.Time `json:"last_contacted_at"`

	// CV Strength Report cache. Populated on every CV upload/update
	// and re-scoring round, so the dashboard's "Your CV Strength"
	// panel has an authoritative number without a fresh LLM round
	// trip on each page load. Empty CVReportJSON means the candidate
	// has never been scored (or the CV couldn't be parsed).
	CVScore         int        `gorm:"not null;default:0" json:"cv_score"`
	CVReportJSON    string     `gorm:"type:jsonb;default:'{}'" json:"-"`
	CVScoredAt      *time.Time `json:"cv_scored_at"`
	CVScoredVersion string     `gorm:"type:varchar(32)" json:"cv_scored_version"`

	// OnboardingDraft persists the multi-step wizard state between
	// sessions. The wizard writes here on every step; POST
	// /candidates/onboard promotes the draft into the canonical
	// profile columns and resets this to '{}'.
	OnboardingDraft string `gorm:"type:jsonb;not null;default:'{}'" json:"-"`
}

func (CandidateProfile) TableName() string { return "candidate_profiles" }

// HasBillingSubscription reports whether the candidate's plan is a
// service-billing monthly subscription (not a one-month pass).
func (c *CandidateProfile) HasBillingSubscription() bool {
	return c != nil && c.BillingSubscriptionID != ""
}

// PassNotice is one "pass ends soon" or "pass ended" email that is due for
// a candidate's pass period.
type PassNotice struct {
	CandidateID string    `gorm:"column:id"`
	ProfileID   string    `gorm:"column:profile_id"`
	PlanID      string    `gorm:"column:plan_id"`
	PeriodEnd   time.Time `gorm:"column:current_period_end"`
	// Country is where the pass was paid from ("" unknown), which decides
	// whether the next month's price is also stated in mobile money.
	Country string `gorm:"column:country"`
}

// MatchKey is the key the candidate's match index, matches and receipts
// are stored under: the platform profile_id (what upload, fan-out and the
// /me feeds write with). Legacy rows created before id and profile_id were
// separated carry the profile id in id and leave profile_id empty.
func (c *CandidateProfile) MatchKey() string {
	if c == nil {
		return ""
	}
	return MatchKeyFor(c.ID, c.ProfileID)
}

// CandidateKeyWhere is the raw-SQL predicate selecting the candidate_profiles
// row for the key in $1, which may be the platform profile_id (JWT sub,
// match key) or the product candidate id. Single-row reads append
// CandidateKeyPick so a profile_id match wins over a legacy id match.
const (
	CandidateKeyWhere = "(profile_id = $1 OR id = $1) AND deleted_at IS NULL"
	CandidateKeyPick  = "ORDER BY CASE WHEN profile_id = $1 THEN 0 ELSE 1 END LIMIT 1"
)

// MatchKeyFor is MatchKey for callers holding the two columns.
func MatchKeyFor(id, profileID string) string {
	if p := strings.TrimSpace(profileID); p != "" {
		return p
	}
	return strings.TrimSpace(id)
}

// CandidateApplication records a job application submitted by or on behalf of a candidate.
type CandidateApplication struct {
	BaseModel
	CandidateID    string     `gorm:"type:varchar(20);not null;index" json:"candidate_id"`
	MatchID        *string    `gorm:"type:varchar(20);index" json:"match_id"`
	CanonicalJobID string     `gorm:"type:varchar(20);not null;index" json:"canonical_job_id"`
	Method         string     `gorm:"type:varchar(20)" json:"method"`
	Status         string     `gorm:"type:varchar(20);not null;default:'pending'" json:"status"`
	ApplyURL       string     `gorm:"type:text" json:"apply_url"`
	CoverLetter    string     `gorm:"type:text" json:"cover_letter"`
	SubmittedAt    *time.Time `json:"submitted_at"`
	ResponseAt     *time.Time `json:"response_at"`
	ResponseType   string     `gorm:"type:varchar(20)" json:"response_type"`
}

func (CandidateApplication) TableName() string { return "candidate_applications" }
