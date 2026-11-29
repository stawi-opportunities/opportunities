package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"

	"github.com/stawi-opportunities/opportunities/pkg/billing"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

// CandidateRepository wraps GORM operations for candidate profiles.
type CandidateRepository struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewCandidateRepository creates a new CandidateRepository.
func NewCandidateRepository(db func(ctx context.Context, readOnly bool) *gorm.DB) *CandidateRepository {
	return &CandidateRepository{db: db}
}

// Create inserts a new candidate profile.
func (r *CandidateRepository) Create(ctx context.Context, c *domain.CandidateProfile) error {
	return r.db(ctx, false).Create(c).Error
}

// GetByID retrieves a candidate profile by primary key.
// Returns nil, nil if no record is found.
func (r *CandidateRepository) GetByID(ctx context.Context, id string) (*domain.CandidateProfile, error) {
	var c domain.CandidateProfile
	err := r.db(ctx, true).Where("id = ?", id).First(&c).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &c, nil
}

// GetByProfileID retrieves a candidate profile by platform profile_id
// (JWT sub for a logged-in user). Returns nil, nil if no record is found.
func (r *CandidateRepository) GetByProfileID(ctx context.Context, profileID string) (*domain.CandidateProfile, error) {
	var c domain.CandidateProfile
	err := r.db(ctx, true).Where("profile_id = ?", profileID).First(&c).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil
		}
		return nil, err
	}
	return &c, nil
}

// ResolveByProfileID looks up the job-seeker candidate for a platform
// profile. profile_id is JWT sub (person). candidate_profiles.id is a
// separate product-local job-seeker id — the same profile may also act
// as a hiring manager without a candidate row (or with other roles).
//
// Lookup order: profile_id column, then legacy rows where id was wrongly
// set equal to the JWT sub.
func (r *CandidateRepository) ResolveByProfileID(ctx context.Context, profileID string) (*domain.CandidateProfile, error) {
	if profileID == "" {
		return nil, nil
	}
	c, err := r.GetByProfileID(ctx, profileID)
	if err != nil {
		return nil, err
	}
	if c != nil {
		return c, nil
	}
	// Legacy rows created before id/profile_id were separated.
	c, err = r.GetByID(ctx, profileID)
	if err != nil {
		return nil, err
	}
	if c != nil && strings.TrimSpace(c.ProfileID) == "" {
		_ = r.db(ctx, false).Model(&domain.CandidateProfile{}).
			Where("id = ?", c.ID).
			Update("profile_id", profileID).Error
		c.ProfileID = profileID
	}
	return c, nil
}

// EnsureByProfileID returns the job-seeker candidate for this platform
// profile, creating one if needed. New rows get a product-local xid as
// id and profile_id = JWT sub. Never invents a second row when one
// already exists for the profile.
func (r *CandidateRepository) EnsureByProfileID(ctx context.Context, profileID string) (*domain.CandidateProfile, error) {
	if profileID == "" {
		return nil, fmt.Errorf("repository: profile_id required")
	}
	c, err := r.ResolveByProfileID(ctx, profileID)
	if err != nil {
		return nil, err
	}
	if c != nil {
		return c, nil
	}
	// id left empty → BaseModel.BeforeCreate assigns xid (product-local).
	c = &domain.CandidateProfile{
		ProfileID: profileID,
	}
	if err := r.Create(ctx, c); err != nil {
		// Race: another request created the row — re-resolve.
		if existing, rerr := r.ResolveByProfileID(ctx, profileID); rerr == nil && existing != nil {
			return existing, nil
		}
		return nil, fmt.Errorf("repository: create job seeker for profile %s: %w", profileID, err)
	}
	return c, nil
}

// Update saves all fields of the given candidate profile.
func (r *CandidateRepository) Update(ctx context.Context, c *domain.CandidateProfile) error {
	return r.db(ctx, false).Save(c).Error
}

// UpdateStatus changes only the status field for the given candidate ID.
func (r *CandidateRepository) UpdateStatus(ctx context.Context, id string, status domain.CandidateStatus) error {
	return r.db(ctx, false).
		Model(&domain.CandidateProfile{}).
		Where("id = ?", id).
		Update("status", status).Error
}

// IncrementMatchesSent increments the matches_sent counter and updates last_contacted_at.
func (r *CandidateRepository) IncrementMatchesSent(ctx context.Context, id string) error {
	now := time.Now()
	return r.db(ctx, false).
		Model(&domain.CandidateProfile{}).
		Where("id = ?", id).
		Updates(map[string]interface{}{
			"matches_sent":      gorm.Expr("matches_sent + 1"),
			"last_contacted_at": now,
		}).Error
}

// ListActive returns active candidate profiles up to the given limit.
func (r *CandidateRepository) ListActive(ctx context.Context, limit int) ([]*domain.CandidateProfile, error) {
	var candidates []*domain.CandidateProfile
	err := r.db(ctx, true).
		Where("status = ?", domain.CandidateActive).
		Order("id ASC").
		Limit(limit).
		Find(&candidates).Error
	return candidates, err
}

// ListPaidActive returns ACTIVE candidates entitled to match digests:
// paid, past_due (dunning grace), and trial. Free/cancelled are excluded —
// they use the unpaid weekly jobs digest instead.
func (r *CandidateRepository) ListPaidActive(ctx context.Context, limit int) ([]*domain.CandidateProfile, error) {
	if limit <= 0 {
		limit = 5000
	}
	var candidates []*domain.CandidateProfile
	err := r.db(ctx, true).
		Where("status = ?", domain.CandidateActive).
		// The entitlement rule of every free-tier limit (billing.Entitled).
		Where("subscription IN ?", billing.EntitledTiers()).
		Order("id ASC").
		Limit(limit).
		Find(&candidates).Error
	return candidates, err
}

// UpdateNotificationPrefs persists digest/notification settings for a candidate.
func (r *CandidateRepository) UpdateNotificationPrefs(ctx context.Context, candidateID, emailDigest string, matchAlerts, weeklySummary, marketingEmails bool) error {
	return r.db(ctx, false).Model(&domain.CandidateProfile{}).
		Where("id = ?", candidateID).
		Updates(map[string]any{
			"email_digest":     emailDigest,
			"match_alerts":     matchAlerts,
			"weekly_summary":   weeklySummary,
			"marketing_emails": marketingEmails,
		}).Error
}

// TouchLastDigestAt records when a summary digest was successfully emitted.
func (r *CandidateRepository) TouchLastDigestAt(ctx context.Context, candidateID string, at time.Time) error {
	return r.db(ctx, false).Model(&domain.CandidateProfile{}).
		Where("id = ?", candidateID).
		Update("last_digest_at", at).Error
}

// ListAll returns all candidate profiles with pagination.
func (r *CandidateRepository) ListAll(ctx context.Context, limit, offset int) ([]*domain.CandidateProfile, error) {
	var candidates []*domain.CandidateProfile
	err := r.db(ctx, true).
		Order("id ASC").
		Limit(limit).
		Offset(offset).
		Find(&candidates).Error
	return candidates, err
}

// Count returns the total number of candidate profile records.
func (r *CandidateRepository) Count(ctx context.Context) (int64, error) {
	var count int64
	err := r.db(ctx, true).Model(&domain.CandidateProfile{}).Count(&count).Error
	return count, err
}

// ActivateSubscription flips a candidate to the paid tier on a confirmed
// payment. Idempotent: it only writes when the row is not already
// (subscription=paid, subscription_id=subID) so a webhook + the
// reconciler can both fire for the same payment without double-effects.
// Returns whether the row was changed. planID, when non-empty, confirms
// the persisted plan; subID links the candidate to the billing
// subscription.
//
// AutoApply is set from plan entitlements (Pro/Managed true, Starter false)
// so higher tiers unlock automated apply without a separate flag write.
// Match-index daily/weekly caps are synced from billing.EntitlementsFor
// when an index row already exists.
func (r *CandidateRepository) ActivateSubscription(ctx context.Context, candidateID, subID, planID string) (bool, error) {
	periodEnd := time.Now().UTC().AddDate(0, 1, 0) // monthly period
	updates := map[string]interface{}{
		"subscription":         domain.SubscriptionPaid,
		"subscription_id":      subID,
		"current_period_end":   periodEnd,
		"cancel_at_period_end": false,
	}
	if planID != "" {
		updates["plan_id"] = planID
	}
	// Auto-apply remains off until a real automation product ships (all plans).
	updates["auto_apply"] = false
	res := r.db(ctx, false).
		Model(&domain.CandidateProfile{}).
		// Activation may key on product candidate_id or legacy profile_id=sub.
		Where("(id = ? OR profile_id = ?) AND NOT (subscription = ? AND subscription_id = ? AND cancel_at_period_end = ?)",
			candidateID, candidateID, domain.SubscriptionPaid, subID, false).
		Updates(updates)
	if res.Error != nil {
		return false, res.Error
	}
	// Sync match-index caps to plan entitlements (best-effort; no index yet is fine).
	daily, weekly := planCaps(planID)
	_ = r.db(ctx, false).Exec(`
UPDATE candidate_match_indexes
SET daily_cap = ?, weekly_cap = ?, updated_at = now()
WHERE candidate_id = ?`, daily, weekly, candidateID).Error
	return res.RowsAffected > 0, nil
}

// HoldsSubscription reports whether the candidate (by id or legacy
// profile_id) is currently paid on exactly subID.
func (r *CandidateRepository) HoldsSubscription(ctx context.Context, candidateID, subID string) (bool, error) {
	if subID == "" {
		return false, nil
	}
	var n int64
	err := r.db(ctx, false).Model(&domain.CandidateProfile{}).
		Where("(id = ? OR profile_id = ?) AND subscription = ? AND subscription_id = ?",
			candidateID, candidateID, domain.SubscriptionPaid, subID).
		Count(&n).Error
	return n > 0, err
}

// planCaps maps plan_id → daily/weekly match caps (Starter-safe defaults).
// Managed (and legacy pro) = unlimited weekly discovery.
func planCaps(planID string) (daily, weekly int) {
	switch planID {
	case "managed", "pro":
		return 50, 0 // 0 = uncapped weekly
	default: // starter / empty
		return 2, 5
	}
}

// ScheduleCancelAtPeriodEnd marks a paid subscription to end at current_period_end
// without immediate entitlement loss. Returns the effective end time.
func (r *CandidateRepository) ScheduleCancelAtPeriodEnd(ctx context.Context, candidateID string) (time.Time, error) {
	cand, err := r.GetByID(ctx, candidateID)
	if err != nil {
		return time.Time{}, err
	}
	if cand.Subscription != domain.SubscriptionPaid {
		return time.Time{}, fmt.Errorf("no active paid subscription")
	}
	end := time.Now().UTC().AddDate(0, 1, 0)
	if cand.CurrentPeriodEnd != nil && cand.CurrentPeriodEnd.After(time.Now().UTC()) {
		end = cand.CurrentPeriodEnd.UTC()
	}
	res := r.db(ctx, false).
		Model(&domain.CandidateProfile{}).
		Where("id = ?", candidateID).
		Updates(map[string]interface{}{
			"cancel_at_period_end": true,
			"current_period_end":   end,
		})
	if res.Error != nil {
		return time.Time{}, res.Error
	}
	return end, nil
}

// ChangePlan updates plan_id + entitlements for an active subscriber.
// Downgrades take effect at period end (pending_plan stored via plan_id now for
// simplicity after end; upgrades apply immediately).
func (r *CandidateRepository) ChangePlan(ctx context.Context, candidateID, newPlanID string, immediate bool) error {
	updates := map[string]interface{}{
		"plan_id": newPlanID,
	}
	if immediate {
		updates["cancel_at_period_end"] = false
		switch newPlanID {
		case "managed", "pro":
			updates["auto_apply"] = true
		default:
			updates["auto_apply"] = false
		}
	}
	res := r.db(ctx, false).
		Model(&domain.CandidateProfile{}).
		Where("id = ? AND subscription = ?", candidateID, domain.SubscriptionPaid).
		Updates(updates)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected == 0 {
		return fmt.Errorf("no active paid subscription")
	}
	if immediate {
		daily, weekly := planCaps(newPlanID)
		_ = r.db(ctx, false).Exec(`
UPDATE candidate_match_indexes
SET daily_cap = ?, weekly_cap = ?, updated_at = now()
WHERE candidate_id = ?`, daily, weekly, candidateID).Error
	}
	return nil
}

// FinalizeExpiredCancellations flips paid→cancelled when cancel_at_period_end
// and current_period_end are past. Safe for cron/reconcile.
func (r *CandidateRepository) FinalizeExpiredCancellations(ctx context.Context, limit int) (int64, error) {
	if limit <= 0 {
		limit = 100
	}
	now := time.Now().UTC()
	res := r.db(ctx, false).
		Model(&domain.CandidateProfile{}).
		Where("subscription = ? AND cancel_at_period_end = ? AND current_period_end IS NOT NULL AND current_period_end < ?",
			domain.SubscriptionPaid, true, now).
		Limit(limit).
		Updates(map[string]interface{}{
			"subscription":         domain.SubscriptionCancelled,
			"cancel_at_period_end": false,
			"auto_apply":           false,
		})
	n := res.RowsAffected
	if res.Error != nil {
		return n, res.Error
	}
	// No rebill product yet: paid/past_due past current_period_end without
	// soft-cancel still lose paid access (honest monthly entitlements).
	n2, err2 := r.FinalizeExpiredPaidAccess(ctx, limit)
	return n + n2, err2
}

// FinalizeExpiredPaidAccess demotes paid/past_due to free when the paid period
// ended and no rebill extended it. Resets plan_id and free-proof match caps.
func (r *CandidateRepository) FinalizeExpiredPaidAccess(ctx context.Context, limit int) (int64, error) {
	if limit <= 0 {
		limit = 100
	}
	now := time.Now().UTC()
	// Collect IDs first so we can reset index caps.
	var ids []string
	if err := r.db(ctx, true).
		Model(&domain.CandidateProfile{}).
		Where("subscription IN ? AND cancel_at_period_end = ? AND current_period_end IS NOT NULL AND current_period_end < ?",
			[]string{string(domain.SubscriptionPaid), string(domain.SubscriptionPastDue)}, false, now).
		Limit(limit).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := r.db(ctx, false).
		Model(&domain.CandidateProfile{}).
		Where("id IN ?", ids).
		Updates(map[string]interface{}{
			"subscription":         domain.SubscriptionFree,
			"plan_id":              "",
			"cancel_at_period_end": false,
			"auto_apply":           false,
		})
	if res.Error != nil {
		return 0, res.Error
	}
	// Free-proof caps (1/day, 3/week).
	_ = r.db(ctx, false).Exec(`
UPDATE candidate_match_indexes
SET daily_cap = 1, weekly_cap = 3, updated_at = now()
WHERE candidate_id IN ?`, ids).Error
	return res.RowsAffected, nil
}

// MarkPastDue sets subscription=past_due for dunning UX after rebill failures.
// Idempotent for an already past_due row with the same subscription_id.
func (r *CandidateRepository) MarkPastDue(ctx context.Context, candidateID, subID string) error {
	updates := map[string]interface{}{
		"subscription": domain.SubscriptionPastDue,
	}
	if subID != "" {
		updates["subscription_id"] = subID
	}
	res := r.db(ctx, false).
		Model(&domain.CandidateProfile{}).
		Where("id = ?", candidateID).
		Updates(updates)
	return res.Error
}

// ExtendPaidPeriod refreshes current_period_end after a successful rebill
// (lifecycle subscription.billed). Keeps subscription=paid.
func (r *CandidateRepository) ExtendPaidPeriod(ctx context.Context, candidateID, subID, planID string, periodEnd *time.Time) error {
	updates := map[string]interface{}{
		"subscription":         domain.SubscriptionPaid,
		"cancel_at_period_end": false,
	}
	if subID != "" {
		updates["subscription_id"] = subID
	}
	if planID != "" {
		updates["plan_id"] = planID
	}
	if periodEnd != nil {
		updates["current_period_end"] = periodEnd.UTC()
	} else {
		updates["current_period_end"] = time.Now().UTC().AddDate(0, 1, 0)
	}
	res := r.db(ctx, false).
		Model(&domain.CandidateProfile{}).
		Where("id = ?", candidateID).
		Updates(updates)
	return res.Error
}

// ListPendingSubscriptions returns candidates with a SubscriptionID
// that are not yet marked as paid. The billing reconciler uses this
// to poll service_billing for state transitions so the candidate row
// reflects the authoritative lifecycle state even when webhooks drop.
func (r *CandidateRepository) ListPendingSubscriptions(ctx context.Context, limit int) ([]*domain.CandidateProfile, error) {
	var candidates []*domain.CandidateProfile
	err := r.db(ctx, true).
		Where("subscription_id <> '' AND subscription <> ?", domain.SubscriptionPaid).
		Order("id ASC").
		Limit(limit).
		Find(&candidates).Error
	return candidates, err
}

// ListUnpaidWithProfile returns candidates who completed signup +
// onboarding but have not finished checkout — i.e. their effective
// subscription is not 'paid'. Used by the weekly jobs digest cron to
// re-engage these users with a non-personalised "new jobs this week"
// email.
//
// "Unpaid" is defined as one of:
//   - Subscription IN (free, trial, cancelled)
//   - Subscription = paid BUT SubscriptionID = ” (the candidate row
//     was set to 'paid' optimistically without a backing subscription;
//     the reconciler will eventually correct this)
//
// We exclude rows where Status='unverified' since those candidates
// haven't gone through onboarding yet and don't have country / opt-in
// signal to personalise on. Result is ordered by id so the sweep is
// deterministic across runs.
func (r *CandidateRepository) ListUnpaidWithProfile(ctx context.Context, limit int) ([]*domain.CandidateProfile, error) {
	var out []*domain.CandidateProfile
	err := r.db(ctx, true).
		Where("status <> ? AND (subscription IN ? OR subscription_id = '')",
			domain.CandidateUnverified,
			[]domain.SubscriptionTier{
				domain.SubscriptionFree,
				domain.SubscriptionTrial,
				domain.SubscriptionCancelled,
			}).
		Order("id ASC").
		Limit(limit).
		Find(&out).Error
	return out, err
}

// ListInactiveSince returns active candidates whose `updated_at` is
// older than cutoff, up to limit rows. Used by the daily stale-nudge
// cron as a proxy for "no recent activity".
func (r *CandidateRepository) ListInactiveSince(ctx context.Context, cutoff time.Time, limit int) ([]*domain.CandidateProfile, error) {
	var out []*domain.CandidateProfile
	err := r.db(ctx, true).
		Where("status = ? AND updated_at < ?", domain.CandidateActive, cutoff).
		Order("updated_at ASC").
		Limit(limit).
		Find(&out).Error
	return out, err
}

// GetOnboardingDraft returns the candidate's persisted wizard draft as
// raw JSON. Unknown candidates return `{}` rather than an error — the
// onboarding handler treats "no draft" identically to "candidate
// doesn't exist yet"; a fresh user has the same empty wizard either
// way.
// GetOnboardingDraft returns the draft for a job-seeker row.
// id may be candidate_profiles.id or platform profile_id (JWT sub).
func (r *CandidateRepository) GetOnboardingDraft(ctx context.Context, id string) ([]byte, error) {
	var result struct {
		OnboardingDraft []byte `gorm:"column:onboarding_draft"`
	}
	err := r.db(ctx, true).
		Raw(`SELECT onboarding_draft FROM candidate_profiles
		     WHERE id = ? OR profile_id = ? LIMIT 1`, id, id).
		Scan(&result).Error
	if err != nil {
		return nil, err
	}
	if len(result.OnboardingDraft) == 0 {
		return []byte("{}"), nil
	}
	return result.OnboardingDraft, nil
}

// SetOnboardingDraft writes the wizard draft for the job-seeker linked
// to this platform profile_id (or legacy candidate id). Ensures a
// product-local candidate row exists (id ≠ profile_id for new rows).
func (r *CandidateRepository) SetOnboardingDraft(ctx context.Context, profileOrCandidateID string, draft []byte) error {
	cand, err := r.EnsureByProfileID(ctx, profileOrCandidateID)
	if err != nil {
		// If caller passed a product candidate id that is not a profile_id,
		// EnsureByProfileID may create a wrong row — try resolve as id first.
		if byID, idErr := r.GetByID(ctx, profileOrCandidateID); idErr == nil && byID != nil {
			cand = byID
		} else {
			return err
		}
	}
	res := r.db(ctx, false).
		Exec(`UPDATE candidate_profiles SET onboarding_draft = ?::jsonb, updated_at = NOW() WHERE id = ?`,
			string(draft), cand.ID)
	if res.Error != nil {
		return res.Error
	}
	return nil
}

// ClearOnboardingDraft resets the draft to '{}'. id may be candidate id
// or profile_id.
func (r *CandidateRepository) ClearOnboardingDraft(ctx context.Context, id string) error {
	return r.db(ctx, false).
		Exec(`UPDATE candidate_profiles SET onboarding_draft = '{}'::jsonb, updated_at = NOW()
		      WHERE id = ? OR profile_id = ?`, id, id).Error
}

// Transaction runs fn inside a single database transaction. The
// closure receives a CandidateRepository scoped to the transaction —
// any write methods called on it (Update, ClearOnboardingDraft, etc.)
// commit or rollback atomically with each other. Used by the
// /candidates/onboard handler to promote the wizard draft into the
// canonical profile columns and clear the draft in one atomic step.
func (r *CandidateRepository) Transaction(ctx context.Context, fn func(txRepo *CandidateRepository) error) error {
	return r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		txRepo := &CandidateRepository{db: func(_ context.Context, _ bool) *gorm.DB { return tx }}
		return fn(txRepo)
	})
}
