// Package business is the ATS domain orchestration layer (handlers → business → repository).
package business

import (
	"context"
	"fmt"

	"github.com/pitabwire/frame/v3/security"

	"github.com/stawi-opportunities/opportunities/apps/ats/service/models"
	"github.com/stawi-opportunities/opportunities/apps/ats/service/repository"
	"github.com/stawi-opportunities/opportunities/pkg/billing"
)

// Scope is tenant+partition+actor from JWT claims.
type Scope struct {
	TenantID    string
	PartitionID string
	ProfileID   string
}

func securityClaims(ctx context.Context) *security.AuthenticationClaims {
	return security.ClaimsFromContext(ctx)
}

// ScopeFromContext extracts tenancy + actor.
func ScopeFromContext(ctx context.Context) (Scope, error) {
	c := security.ClaimsFromContext(ctx)
	if c == nil {
		return Scope{}, fmt.Errorf("%w: missing claims", models.ErrForbidden)
	}
	s := Scope{
		TenantID:    c.GetTenantID(),
		PartitionID: c.GetPartitionID(),
		ProfileID:   c.GetProfileID(),
	}
	if s.ProfileID == "" {
		s.ProfileID = c.Subject
	}
	if s.TenantID == "" || s.PartitionID == "" || s.ProfileID == "" {
		return Scope{}, fmt.Errorf("%w: tenant_id, partition_id, and profile_id required", models.ErrForbidden)
	}
	return s, nil
}

// Deps are repository + peer ports.
type Deps struct {
	Jobs         repository.JobRepository
	Applications repository.ApplicationRepository
	StageEvents  repository.StageEventRepository
	Availability repository.AvailabilityRepository
	Interviews   repository.InterviewRepository
	Hires        repository.HireOutcomeRepository
	Outbox       repository.OutboxRepository
	AiRuns       repository.AiRunRepository
	Idempotency  repository.IdempotencyRepository

	Matching MatchingTalent
	// Portfolios reads an applicant's "My work" from matching (nil: none).
	Portfolios ApplicantPortfolios
	Billing    BillingEmitter
	// Workspaces stores employer workspaces, members and invites.
	Workspaces repository.WorkspaceRepository
	// Verifications stores employer verification state, evidence, revocation
	// reason/actor and audits revocations.
	Verifications repository.VerificationRepository
	// Standing reads an employer's catalog moderation history (confirmed
	// scam flags and removed listings) for verification. Nil fails closed
	// (an employer is not verified without it).
	Standing EmployerStandingReader
	// Partitions creates workspace tenancy partitions.
	Partitions PartitionProvisioner
	// Emails reads a profile's verified email addresses (invite binding).
	Emails EmailVerifier
	// Companies stores company profiles in service-profile as institution
	// profiles (one per company workspace, reused by its jobs).
	Companies CompanyProfiles
	// Logos stores company logos in public files media and fetches remote
	// logo URLs (nil: logo URLs are stored as-is / uploads unavailable).
	Logos CompanyLogos
	// WorkspaceDailyCap caps new workspaces a day across all employers
	// (0: DefaultWorkspaceDailyCap).
	WorkspaceDailyCap int64
	// WorkspacePerOwnerDaily caps one owner's new workspaces a day
	// (0: WorkspaceCreateLimit).
	WorkspacePerOwnerDaily int64
	// WorkspaceOwnedMax caps the workspaces one person owns
	// (0: WorkspaceOwnedLimit).
	WorkspaceOwnedMax int64
	// Catalog says whether a listing is live; required to take
	// applications to free posts (nil: posts take none).
	Catalog CatalogListings
	// Posts stores free job posts (nil: posting off).
	Posts repository.PostRepository
	// Drafts stores job posts sent by WhatsApp/SMS until confirmed (nil:
	// intake off).
	Drafts repository.PostDraftRepository
	// DraftLimits bound drafts from messages (zero fields: the defaults).
	DraftLimits repository.DraftLimits
	// PostLimits bound new posts (zero fields: the defaults).
	PostLimits repository.PostLimits
	// PostCheckout opens the hosted checkout for posting products and
	// polls it; PostLedger records those checkouts. Both nil: only the
	// free post can be posted (paid posts answer UNAVAILABLE).
	PostCheckout billing.Gateway
	PostLedger   *billing.Store
	// PostBilling confirms posting checkouts invoiced in service-billing
	// (billing settles the invoice and issues its receipt). nil: posts
	// are paid on sessions opened on the checkout service directly.
	PostBilling billing.CollectionClient
	// Markets says what a poster can be charged beside card in USD: the
	// day's exchange rates and where mobile money collects now. The zero
	// value charges everyone in USD by card.
	Markets billing.Markets
	Notify  Notifier
	AI      AIAssistant
	// Calendar is required: all availability, slots, and bookings go through service_calendar.
	Calendar InterviewCalendar
	// HireProfiles resolves hired candidates' profile display details for
	// the internal hire import endpoint (nil: name/contact omitted).
	HireProfiles HireProfileReader

	SlotWindowDays int
	// SiteBaseURL is the public site origin (listing apply links).
	SiteBaseURL string
}

// Service is the ATS business layer.
type Service struct {
	Deps
	// activator applies posting checkouts (with the Service as fulfiller).
	activator *billing.Activator
}

// NewService constructs business with production-safe default peer ports.
// Matching defaults to EmptyTalent. Calendar must be set by the process (required for scheduling).
func NewService(d Deps) *Service {
	if d.Matching == nil {
		d.Matching = EmptyTalent{}
	}
	if d.Portfolios == nil {
		d.Portfolios = EmptyPortfolios{}
	}
	if d.Billing == nil {
		d.Billing = LedgerBillingEmitter{Prefix: "result_hire"}
	}
	if d.Notify == nil {
		d.Notify = NotificationNotifier{Outbox: d.Outbox}
	}
	if d.AI == nil {
		d.AI = HeuristicAI{}
	}
	if d.SlotWindowDays <= 0 {
		d.SlotWindowDays = 14
	}
	s := &Service{Deps: d}
	if d.PostCheckout != nil && d.PostLedger != nil {
		s.activator = billing.NewActivator(d.PostLedger, refuseSubscriptions{}).WithOneTimeFulfiller(s)
		if d.PostBilling != nil {
			s.activator = s.activator.WithInvoices(d.PostBilling)
		}
	}
	return s
}

func (s *Service) requireCalendar() error {
	if s.Calendar == nil {
		return fmt.Errorf("%w: calendar service required (set CALENDAR_SERVICE_URI)", models.ErrUnavailable)
	}
	return nil
}

// SetAvailabilityInput updates interviewer windows.
type SetAvailabilityInput struct {
	Timezone   string
	Rules      []models.WeekRule
	Exceptions []models.ExceptionDay
}

func (s *Service) SetAvailability(ctx context.Context, in SetAvailabilityInput) (*models.Availability, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.requireCalendar(); err != nil {
		return nil, err
	}
	tz := in.Timezone
	if tz == "" {
		tz = "UTC"
	}
	// Source of truth: service_calendar.
	if err := s.Calendar.SyncProfileAvailability(ctx, sc.ProfileID, tz, in.Rules, in.Exceptions); err != nil {
		return nil, err
	}
	// Local mirror for dashboard/cache only (not used for slot compute).
	rj, ej := marshalRules(in.Rules, in.Exceptions)
	a := &models.Availability{
		ProfileID: sc.ProfileID, Timezone: tz,
		RulesJSON: rj, ExceptionsJSON: ej,
	}
	a.TenantID = sc.TenantID
	a.PartitionID = sc.PartitionID
	if s.Availability != nil {
		// The mirror is how ProposeInterview recognises panel members of
		// this partition: a failure to write it is an error.
		if err := s.Availability.UpsertForProfile(ctx, a); err != nil {
			return nil, fmt.Errorf("ats: record availability: %w", err)
		}
	}
	return a, nil
}

func (s *Service) GetMyAvailability(ctx context.Context) (*models.Availability, error) {
	sc, err := ScopeFromContext(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.requireCalendar(); err != nil {
		return nil, err
	}
	tz, rules, ex, err := s.Calendar.GetProfileAvailability(ctx, sc.ProfileID)
	if err != nil {
		return nil, err
	}
	rj, ej := marshalRules(rules, ex)
	a := &models.Availability{
		ProfileID: sc.ProfileID, Timezone: tz,
		RulesJSON: rj, ExceptionsJSON: ej,
	}
	a.TenantID = sc.TenantID
	a.PartitionID = sc.PartitionID
	return a, nil
}
