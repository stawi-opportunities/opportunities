package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"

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
// id and profile_id = JWT sub. The insert is ON CONFLICT DO NOTHING
// against the partial unique index on profile_id, so concurrent first
// requests converge on one row instead of creating duplicates.
func (r *CandidateRepository) EnsureByProfileID(ctx context.Context, profileID string) (*domain.CandidateProfile, error) {
	profileID = strings.TrimSpace(profileID)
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
	c = &domain.CandidateProfile{ProfileID: profileID}
	res := r.db(ctx, false).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "profile_id"}},
		TargetWhere: clause.Where{Exprs: []clause.Expression{
			clause.Expr{SQL: "profile_id <> '' AND deleted_at IS NULL"},
		}},
		DoNothing: true,
	}).Create(c)
	if res.Error != nil {
		return nil, fmt.Errorf("repository: create job seeker for profile %s: %w", profileID, res.Error)
	}
	if res.RowsAffected > 0 {
		return c, nil
	}
	// Another request created the row first: return that one. Read from
	// the primary — a replica may not have it yet.
	var existing domain.CandidateProfile
	if err := r.db(ctx, false).Where("profile_id = ?", profileID).First(&existing).Error; err != nil {
		return nil, fmt.Errorf("repository: load job seeker for profile %s after insert conflict: %w", profileID, err)
	}
	return &existing, nil
}

// SaveOnboarding writes the onboarding wizard's columns of c and nothing
// else. It never writes the billing columns, so a payment activated
// between the caller's read and this write survives. plan_id (the plan
// the seeker picked for checkout) is written only while the row holds no
// plan (entitled or paused) at write time.
func (r *CandidateRepository) SaveOnboarding(ctx context.Context, c *domain.CandidateProfile) error {
	if c == nil || c.ID == "" || strings.TrimSpace(c.ProfileID) == "" {
		return fmt.Errorf("repository: save onboarding: candidate id and profile id required")
	}
	cols := map[string]any{
		"profile_id":          c.ProfileID,
		"status":              c.Status,
		"target_job_title":    c.TargetJobTitle,
		"experience_level":    c.ExperienceLevel,
		"job_search_status":   c.JobSearchStatus,
		"wants_ats_report":    c.WantsATSReport,
		"preferred_regions":   c.PreferredRegions,
		"preferred_timezones": c.PreferredTimezones,
		"languages":           c.Languages,
		"preferred_roles":     c.PreferredRoles,
		"preferred_countries": c.PreferredCountries,
		"salary_min":          c.SalaryMin,
		"salary_max":          c.SalaryMax,
		"us_work_auth":        c.USWorkAuth,
		"needs_sponsorship":   c.NeedsSponsorship,
		"currency":            c.Currency,
		"plan_id": gorm.Expr("CASE WHEN subscription IN ? THEN plan_id ELSE ? END",
			billing.HeldTiers(), c.PlanID),
		"updated_at": time.Now().UTC(),
	}
	// Optional answers only ever add: a resubmit that leaves the town,
	// phone or WhatsApp opt-in blank keeps what the seeker gave before
	// (or set in Settings / the CV hub).
	if strings.TrimSpace(c.PreferredLocations) != "" {
		cols["preferred_locations"] = c.PreferredLocations
	}
	if c.CommWhatsapp {
		cols["comm_whatsapp"] = true
	}
	if c.MatchAlerts {
		// The opt-in is the seeker's choice (domain.MatchAlertsOn).
		cols["match_alerts"] = true
		cols["match_alerts_chosen_at"] = gorm.Expr("COALESCE(match_alerts_chosen_at, ?)", time.Now().UTC())
	}
	if len(c.CVContactIDs) > 0 {
		cols["cv_contact_ids"] = c.CVContactIDs
	}
	// The occupation answers (merged by the caller) and the years they
	// imply, likewise only when given.
	if len(c.WorkDetails) > 0 {
		cols["work_details"] = c.WorkDetails
	}
	if c.YearsExperience > 0 {
		cols["years_experience"] = c.YearsExperience
	}
	res := r.db(ctx, false).Model(&domain.CandidateProfile{}).
		Where("id = ?", c.ID).
		Updates(cols)
	if res.Error != nil {
		return fmt.Errorf("repository: save onboarding %s: %w", c.ID, res.Error)
	}
	if res.RowsAffected == 0 {
		return ErrCandidateNotFound
	}
	return nil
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

// ListPaidActiveAfter returns up to limit ACTIVE candidates entitled to
// match digests (billing.Entitled: paid, trial), ordered by id
// and starting after afterID — a keyset page. Pass the last id of one page
// to read the next; an empty page ends the scan. Free, paused and
// cancelled are excluded — they use the unpaid weekly jobs digest instead.
func (r *CandidateRepository) ListPaidActiveAfter(ctx context.Context, afterID string, limit int) ([]*domain.CandidateProfile, error) {
	if limit <= 0 {
		limit = 500
	}
	var candidates []*domain.CandidateProfile
	err := r.db(ctx, true).
		Where("status = ?", domain.CandidateActive).
		Where("subscription IN ?", billing.EntitledTiers()).
		Where("id > ?", afterID).
		Order("id ASC").
		Limit(limit).
		Find(&candidates).Error
	if err != nil {
		return nil, fmt.Errorf("repository: list paid active after %q: %w", afterID, err)
	}
	return candidates, nil
}

// ClaimDigest atomically takes the right to send candidateID a digest at
// `at`: it stamps last_digest_at = at only when the previous digest is at
// least minGap old (or none was sent), and returns that previous value for
// ReleaseDigest. claimed=false means another run already sent or claimed
// one within the gap. Claiming before sending means an interrupted or
// retried run never sends twice; a failed send is released.
func (r *CandidateRepository) ClaimDigest(ctx context.Context, candidateID string, at time.Time, minGap time.Duration) (prev *time.Time, claimed bool, err error) {
	atDB := dbTime(at)
	cutoff := atDB.Add(-minGap)
	for attempt := 0; attempt < 32; attempt++ {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		var rows []struct {
			Prev *time.Time `gorm:"column:prev"`
		}
		if err := r.db(ctx, false).Raw(`SELECT last_digest_at AS prev FROM candidate_profiles WHERE id = ?`, candidateID).
			Scan(&rows).Error; err != nil {
			return nil, false, fmt.Errorf("repository: read digest claim %s: %w", candidateID, err)
		}
		if len(rows) == 0 {
			return nil, false, nil
		}
		old := rows[0].Prev
		if old != nil && old.After(cutoff) {
			return nil, false, nil
		}
		cond := "last_digest_at IS NULL"
		args := []any{atDB, candidateID}
		if old != nil {
			cond = "last_digest_at = ?"
			args = append(args, dbTime(*old))
		}
		res := r.db(ctx, false).Exec(`UPDATE candidate_profiles SET last_digest_at = ? WHERE id = ? AND `+cond, args...)
		if res.Error != nil {
			return nil, false, fmt.Errorf("repository: claim digest %s: %w", candidateID, res.Error)
		}
		if res.RowsAffected == 1 {
			return old, true, nil
		}
	}
	return nil, false, fmt.Errorf("repository: claim digest %s: contention", candidateID)
}

// dbTime is t as PostgreSQL stores a timestamptz (microseconds), so a
// value written and later matched with = compares equal.
func dbTime(t time.Time) time.Time { return t.UTC().Truncate(time.Microsecond) }

// ReleaseDigest undoes a ClaimDigest whose send failed, restoring the
// previous last_digest_at, unless a later claim has replaced it.
func (r *CandidateRepository) ReleaseDigest(ctx context.Context, candidateID string, at time.Time, prev *time.Time) error {
	if err := r.db(ctx, false).Model(&domain.CandidateProfile{}).
		Where("id = ? AND last_digest_at = ?", candidateID, dbTime(at)).
		Update("last_digest_at", prev).Error; err != nil {
		return fmt.Errorf("repository: release digest %s: %w", candidateID, err)
	}
	return nil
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

// ErrCandidateNotFound means no job-seeker row matches the key.
var ErrCandidateNotFound = errors.New("repository: candidate not found")

// ErrNoActivePass means the candidate holds no entitled pass to act on.
var ErrNoActivePass = errors.New("repository: no active pass")

// PassLength is how long one purchase entitles a candidate. Passes are
// one-off: nothing renews automatically.
const PassLength = "1 month"

// matchKeys returns the candidate_match_indexes keys the candidate's index
// may be stored under: the match key (profile_id) and, for rows written
// before matching keyed on profile_id, the product id.
func matchKeys(c *domain.CandidateProfile) []string {
	keys := []string{c.MatchKey()}
	if id := strings.TrimSpace(c.ID); id != "" && id != keys[0] {
		keys = append(keys, id)
	}
	return keys
}

// syncIndexCaps writes the plan's daily/weekly match caps onto the
// candidate's match index. A candidate without an index row yet is fine:
// the index is created later with caps from the current plan.
func syncIndexCaps(tx *gorm.DB, keys []string, daily, weekly int) error {
	if err := tx.Exec(`
UPDATE candidate_match_indexes
SET daily_cap = ?, weekly_cap = ?, updated_at = now()
WHERE candidate_id IN ?`, daily, weekly, keys).Error; err != nil {
		return fmt.Errorf("repository: sync match index caps: %w", err)
	}
	return nil
}

// resolveKey loads the candidate for key, which is either the product
// candidate id (checkout ledger rows) or the platform profile_id (JWT sub,
// legacy ledger rows).
func (r *CandidateRepository) resolveKey(ctx context.Context, key string) (*domain.CandidateProfile, error) {
	c, err := r.ResolveByProfileID(ctx, strings.TrimSpace(key))
	if err != nil {
		return nil, fmt.Errorf("repository: resolve candidate %s: %w", key, err)
	}
	if c == nil {
		return nil, ErrCandidateNotFound
	}
	return c, nil
}

// ActivateSubscription grants a one-month pass on a confirmed payment.
// candidateID is the product id or the profile_id. The pass runs from
// max(now, current pass end) (now for a row suspended during a card
// dispute), so buying again before the pass ends adds a
// month instead of discarding the remaining days.
//
// A billing subscription id the row is no longer entitled on is cleared
// in the same update, so the pass is not tied to an ended subscription.
//
// Idempotent per subscription id (one per checkout): it only writes when
// the row is not already paid on subID, so a webhook, the status poll and
// the reconciler can all fire for one payment without granting twice.
// Returns whether the row changed. planID, when non-empty, sets the plan.
// The match-index caps move to the plan's caps in the same transaction.
// A missing candidate is an error: the payment must not be recorded as
// applied when nothing was granted.
func (r *CandidateRepository) ActivateSubscription(ctx context.Context, candidateID, subID, planID string) (bool, error) {
	cand, err := r.resolveKey(ctx, candidateID)
	if err != nil {
		return false, err
	}
	plan := planID
	if plan == "" {
		plan = cand.PlanID
	}
	updates := map[string]any{
		"subscription":    domain.SubscriptionPaid,
		"subscription_id": subID,
		// A row suspended during a card dispute holds paid days it has no
		// access to: the pass starts now, never after those disputed days.
		"current_period_end": gorm.Expr(
			"CASE WHEN subscription = ? THEN now() ELSE GREATEST(COALESCE(current_period_end, now()), now()) END + ?::interval",
			domain.SubscriptionSuspended, PassLength),
		"cancel_at_period_end": false,
		// Auto-apply remains off until a real automation product ships (all plans).
		"auto_apply": false,
		// A billing subscription the row is no longer entitled on (cancelled,
		// expired, refunded, demoted after its grace) is let go: left in
		// place its id would let that subscription's late events end or
		// re-flag this pass, hold back the pass reminders and send a cancel
		// of the pass to billing. An entitled one stays (checkout refuses a
		// pass to a subscriber, so this is only a race).
		"billing_subscription_id": gorm.Expr("CASE WHEN subscription IN ? THEN billing_subscription_id ELSE '' END",
			billing.EntitledTiers()),
		"billing_carry_seconds": gorm.Expr("CASE WHEN subscription IN ? THEN billing_carry_seconds ELSE 0 END",
			billing.EntitledTiers()),
		"billing_period_end": gorm.Expr("CASE WHEN subscription IN ? THEN billing_period_end ELSE NULL END",
			billing.EntitledTiers()),
	}
	if planID != "" {
		updates["plan_id"] = planID
	}
	changed := false
	err = r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&domain.CandidateProfile{}).
			Where("id = ? AND NOT (subscription = ? AND COALESCE(subscription_id, '') = ?)",
				cand.ID, domain.SubscriptionPaid, subID).
			Updates(updates)
		if res.Error != nil {
			return fmt.Errorf("repository: activate pass for %s: %w", cand.ID, res.Error)
		}
		if res.RowsAffected == 0 {
			return nil
		}
		changed = true
		daily, weekly := planCaps(plan)
		return syncIndexCaps(tx, matchKeys(cand), daily, weekly)
	})
	if err != nil {
		return false, err
	}
	return changed, nil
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

// ScheduleCancelAtPeriodEnd records that the candidate does not want to be
// reminded to buy another pass. The pass itself stays active until
// current_period_end; nothing is refunded. candidateID is the product id or
// the profile_id. Returns the pass end. ErrCandidateNotFound / ErrNoActivePass
// when there is nothing to cancel.
func (r *CandidateRepository) ScheduleCancelAtPeriodEnd(ctx context.Context, candidateID string) (time.Time, error) {
	cand, err := r.resolveKey(ctx, candidateID)
	if err != nil {
		return time.Time{}, err
	}
	now := time.Now().UTC()
	if cand.Subscription != domain.SubscriptionPaid || cand.CurrentPeriodEnd == nil || !cand.CurrentPeriodEnd.After(now) {
		return time.Time{}, ErrNoActivePass
	}
	end := cand.CurrentPeriodEnd.UTC()
	res := r.db(ctx, false).
		Model(&domain.CandidateProfile{}).
		Where("id = ? AND subscription = ? AND current_period_end > now()", cand.ID, domain.SubscriptionPaid).
		Update("cancel_at_period_end", true)
	if res.Error != nil {
		return time.Time{}, fmt.Errorf("repository: cancel pass for %s: %w", cand.ID, res.Error)
	}
	if res.RowsAffected == 0 {
		return time.Time{}, ErrNoActivePass
	}
	return end, nil
}

// ChangePlan moves an active pass holder to newPlanID (same-price moves
// only; the handler sends upgrades through checkout). candidateID is the
// product id or the profile_id. The match-index caps move in the same
// transaction.
func (r *CandidateRepository) ChangePlan(ctx context.Context, candidateID, newPlanID string, immediate bool) error {
	cand, err := r.resolveKey(ctx, candidateID)
	if err != nil {
		return err
	}
	updates := map[string]any{"plan_id": newPlanID}
	if immediate {
		updates["cancel_at_period_end"] = false
		switch newPlanID {
		case "managed", "pro":
			updates["auto_apply"] = true
		default:
			updates["auto_apply"] = false
		}
	}
	return r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		res := tx.Model(&domain.CandidateProfile{}).
			Where("id = ? AND subscription = ?", cand.ID, domain.SubscriptionPaid).
			Updates(updates)
		if res.Error != nil {
			return fmt.Errorf("repository: change plan for %s: %w", cand.ID, res.Error)
		}
		if res.RowsAffected == 0 {
			return ErrNoActivePass
		}
		if !immediate {
			return nil
		}
		daily, weekly := planCaps(newPlanID)
		return syncIndexCaps(tx, matchKeys(cand), daily, weekly)
	})
}

// FinalizeExpiredCancellations ends up to limit paid periods that are
// over, each sweep in its own transaction with the match caps moved in the
// same one (only for the rows actually changed: a row renewed while the
// sweep ran is left alone):
//   - opted-out passes and subscriptions (and paused subscriptions
//     cancelled since) become cancelled, plan cleared;
//   - FinalizeExpiredPaidAccess: other passes fall back to free, other
//     billing subscriptions are paused;
//   - a paused row whose paid period has not ended (a past_due mirrored
//     before pausing waited for the period end) is paid again.
//
// Safe for cron/reconcile.
func (r *CandidateRepository) FinalizeExpiredCancellations(ctx context.Context, limit int) (int64, error) {
	if limit <= 0 {
		limit = 100
	}
	n, err := r.endExpiredPasses(ctx, true, domain.SubscriptionCancelled, limit)
	if err != nil {
		return n, err
	}
	n2, err := r.FinalizeExpiredPaidAccess(ctx, limit)
	if err != nil {
		return n + n2, err
	}
	n3, err := r.unpauseUnendedPeriods(ctx, limit)
	return n + n2 + n3, err
}

// FinalizeExpiredPaidAccess ends up to limit entitled periods that were
// not opted out once they ended: a one-month pass falls back to free; a
// billing subscription that was not renewed is paused at once (no grace)
// and keeps its plan and billing ids, so the dashboard offers the renewal
// and paying it restores the plan with a full new period.
func (r *CandidateRepository) FinalizeExpiredPaidAccess(ctx context.Context, limit int) (int64, error) {
	if limit <= 0 {
		limit = 100
	}
	n, err := r.endExpiredPasses(ctx, false, domain.SubscriptionFree, limit)
	if err != nil {
		return n, err
	}
	n2, err := r.pauseExpiredSubscriptions(ctx, limit)
	return n + n2, err
}

// endExpiredPasses moves rows with the given opt-out flag whose paid
// period ended to tier, clears their plan, and resets their match caps to
// the free ones. Opted out: every held tier (a paused subscription
// cancelled since included). Not opted out: entitled one-month passes only
// (billing subscriptions are paused by pauseExpiredSubscriptions).
func (r *CandidateRepository) endExpiredPasses(ctx context.Context, optedOut bool, tier domain.SubscriptionTier, limit int) (int64, error) {
	tiers, scope := billing.HeldTiers(), "true"
	if !optedOut {
		tiers, scope = billing.EntitledTiers(), "billing_subscription_id = ''"
	}
	selectSQL := `SELECT id FROM candidate_profiles
		WHERE deleted_at IS NULL
		  AND subscription IN ?
		  AND cancel_at_period_end = ?
		  AND ` + scope + `
		  AND current_period_end IS NOT NULL
		  AND current_period_end <= now()
		ORDER BY current_period_end, id
		LIMIT ?`
	update := func(tx *gorm.DB, id string) ([]*domain.CandidateProfile, error) {
		var rows []*domain.CandidateProfile
		err := tx.Raw(`UPDATE candidate_profiles
   SET subscription = ?, plan_id = '', cancel_at_period_end = false, auto_apply = false, updated_at = now()
 WHERE id = ? AND deleted_at IS NULL AND subscription IN ? AND cancel_at_period_end = ?
   AND `+scope+` AND current_period_end IS NOT NULL AND current_period_end <= now()
RETURNING id, profile_id`, tier, id, tiers, optedOut).Scan(&rows).Error
		return rows, err
	}
	return r.sweepEnded(ctx, limit, selectSQL, []any{tiers, optedOut, limit}, update)
}

// pauseExpiredSubscriptions pauses up to limit entitled billing
// subscriptions that were not cancelled once the row's paid period (with
// any carried pass days) ended: the tier becomes the paused one, plan and
// billing ids stay, and the match caps fall back to the free ones. Billing
// owns the renewal (invoice, pay link, retries); its billed event or the
// reconciler's GetSubscription read restores the row once it is paid.
func (r *CandidateRepository) pauseExpiredSubscriptions(ctx context.Context, limit int) (int64, error) {
	selectSQL := `SELECT id FROM candidate_profiles
		WHERE deleted_at IS NULL
		  AND subscription IN ?
		  AND cancel_at_period_end = false
		  AND billing_subscription_id <> ''
		  AND current_period_end IS NOT NULL
		  AND current_period_end <= now()
		ORDER BY current_period_end, id
		LIMIT ?`
	update := func(tx *gorm.DB, id string) ([]*domain.CandidateProfile, error) {
		var rows []*domain.CandidateProfile
		err := tx.Raw(`UPDATE candidate_profiles
   SET subscription = ?, auto_apply = false, updated_at = now()
 WHERE id = ? AND deleted_at IS NULL AND subscription IN ?
   AND cancel_at_period_end = false AND billing_subscription_id <> ''
   AND current_period_end IS NOT NULL AND current_period_end <= now()
RETURNING id, profile_id`, domain.SubscriptionPastDue, id, billing.EntitledTiers()).Scan(&rows).Error
		return rows, err
	}
	return r.sweepEnded(ctx, limit, selectSQL, []any{billing.EntitledTiers(), limit}, update)
}

// sweepEnded claims up to limit ended rows through conditional updates that
// recheck the ending predicate and resets the match caps of the rows it
// changed to the free ones, in one transaction.
func (r *CandidateRepository) sweepEnded(ctx context.Context, limit int, selectSQL string, selectArgs []any,
	update func(tx *gorm.DB, id string) ([]*domain.CandidateProfile, error),
) (int64, error) {
	var ended []*domain.CandidateProfile
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		for attempt := 0; len(ended) < limit && attempt < 1000; attempt++ {
			var ids []string
			if err := tx.Raw(selectSQL, selectArgs...).Scan(&ids).Error; err != nil {
				return fmt.Errorf("repository: list ended periods: %w", err)
			}
			if len(ids) == 0 {
				break
			}
			for _, id := range ids {
				rows, err := update(tx, id)
				if err != nil {
					return fmt.Errorf("repository: end expired periods: %w", err)
				}
				if len(rows) == 0 {
					continue
				}
				ended = append(ended, rows...)
				if len(ended) >= limit {
					ended = ended[:limit]
					break
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if len(ended) == 0 {
			return nil
		}
		keys := make([]string, 0, 2*len(ended))
		for _, c := range ended {
			keys = append(keys, matchKeys(c)...)
		}
		return syncIndexCaps(tx, keys, freeDailyCap, freeWeeklyCap)
	})
	if err != nil {
		return 0, err
	}
	return int64(len(ended)), nil
}

// unpauseUnendedPeriods makes up to limit paused rows whose paid period
// has not ended paid again, with their plan's match caps. A row is paused
// only once its period ended; this repairs rows a past_due marked before
// that rule (the old dunning tier), so no payer loses paid time.
func (r *CandidateRepository) unpauseUnendedPeriods(ctx context.Context, limit int) (int64, error) {
	var rows []*domain.CandidateProfile
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		for attempt := 0; len(rows) < limit && attempt < 1000; attempt++ {
			var ids []string
			if err := tx.Raw(`SELECT id FROM candidate_profiles
				WHERE deleted_at IS NULL
				  AND subscription = ?
				  AND billing_subscription_id <> ''
				  AND current_period_end > now()
				ORDER BY id
				LIMIT ?`, domain.SubscriptionPastDue, limit).Scan(&ids).Error; err != nil {
				return fmt.Errorf("repository: list unended periods: %w", err)
			}
			if len(ids) == 0 {
				break
			}
			for _, id := range ids {
				var got []*domain.CandidateProfile
				if err := tx.Raw(`
UPDATE candidate_profiles
   SET subscription = ?, updated_at = now()
 WHERE id = ? AND deleted_at IS NULL AND subscription = ?
   AND billing_subscription_id <> '' AND current_period_end > now()
RETURNING id, profile_id, plan_id`, domain.SubscriptionPaid, id, domain.SubscriptionPastDue).Scan(&got).Error; err != nil {
					return fmt.Errorf("repository: unpause unended periods: %w", err)
				}
				if len(got) == 0 {
					continue
				}
				rows = append(rows, got...)
				if len(rows) >= limit {
					rows = rows[:limit]
					break
				}
			}
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		for _, c := range rows {
			daily, weekly := planCaps(c.PlanID)
			if err := syncIndexCaps(tx, matchKeys(c), daily, weekly); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return int64(len(rows)), nil
}

// ClaimPassReminders claims up to limit "your pass ends soon" notices
// (one-month passes only: a billing subscription renews, and billing's
// renewal reminder carries the pay link):
// entitled passes ending in [now, now+lead) whose holder did not opt out
// and that have no reminder for this pass period yet. Each claimed row is
// stamped with its period end in the same conditional update, so concurrent
// or repeated runs claim a pass at most once per period. Release a claim
// whose email failed with ReleasePassReminder.
func (r *CandidateRepository) ClaimPassReminders(ctx context.Context, now time.Time, lead time.Duration, limit int) ([]domain.PassNotice, error) {
	if limit <= 0 {
		limit = 100
	}
	selectSQL := `SELECT id FROM candidate_profiles
		WHERE deleted_at IS NULL
		  AND subscription IN ?
		  AND cancel_at_period_end = false
		  AND billing_subscription_id = ''
		  AND current_period_end >= ?
		  AND current_period_end < ?
		  AND pass_reminder_for IS DISTINCT FROM current_period_end
		ORDER BY current_period_end, id
		LIMIT ?`
	updateSQL := `UPDATE candidate_profiles
   SET pass_reminder_for = current_period_end
 WHERE id = ? AND deleted_at IS NULL AND subscription IN ?
   AND cancel_at_period_end = false AND billing_subscription_id = ''
   AND current_period_end >= ? AND current_period_end < ?
   AND pass_reminder_for IS DISTINCT FROM current_period_end
RETURNING id, COALESCE(profile_id, '') AS profile_id, COALESCE(plan_id, '') AS plan_id, current_period_end,
       COALESCE((SELECT c.country FROM candidate_checkouts c WHERE c.prompt_id = candidate_profiles.subscription_id), '') AS country`
	out, err := r.claimPassNotices(ctx, limit, "claim pass reminders", selectSQL,
		[]any{billing.EntitledTiers(), now.UTC(), now.UTC().Add(lead), limit},
		updateSQL, func(id string) []any {
			return []any{id, billing.EntitledTiers(), now.UTC(), now.UTC().Add(lead)}
		})
	if err != nil {
		return nil, fmt.Errorf("repository: claim pass reminders: %w", err)
	}
	return out, nil
}

// ReleasePassReminder undoes a reminder claim whose email was not sent, so
// the next run retries it.
func (r *CandidateRepository) ReleasePassReminder(ctx context.Context, n domain.PassNotice) error {
	if err := r.db(ctx, false).Model(&domain.CandidateProfile{}).
		Where("id = ? AND pass_reminder_for = ?", n.CandidateID, n.PeriodEnd).
		Update("pass_reminder_for", nil).Error; err != nil {
		return fmt.Errorf("repository: release pass reminder %s: %w", n.CandidateID, err)
	}
	return nil
}

// ClaimPassExpiryNotices claims up to limit "your pass has ended" notices:
// passes that ended in [now-grace, now), were not opted out of reminders,
// were not bought again, and have no notice for this period yet. Same
// claim-per-period contract as ClaimPassReminders.
func (r *CandidateRepository) ClaimPassExpiryNotices(ctx context.Context, now time.Time, grace time.Duration, limit int) ([]domain.PassNotice, error) {
	if limit <= 0 {
		limit = 100
	}
	selectSQL := `SELECT id FROM candidate_profiles
		WHERE deleted_at IS NULL
		  AND subscription <> ?
		  AND cancel_at_period_end = false
		  AND billing_subscription_id = ''
		  AND current_period_end < ?
		  AND current_period_end >= ?
		  AND pass_expired_notice_for IS DISTINCT FROM current_period_end
		ORDER BY current_period_end, id
		LIMIT ?`
	updateSQL := `UPDATE candidate_profiles
   SET pass_expired_notice_for = current_period_end
 WHERE id = ? AND deleted_at IS NULL AND subscription <> ?
   AND cancel_at_period_end = false AND billing_subscription_id = ''
   AND current_period_end < ? AND current_period_end >= ?
   AND pass_expired_notice_for IS DISTINCT FROM current_period_end
RETURNING id, COALESCE(profile_id, '') AS profile_id, COALESCE(plan_id, '') AS plan_id, current_period_end,
       COALESCE((SELECT c.country FROM candidate_checkouts c WHERE c.prompt_id = candidate_profiles.subscription_id), '') AS country`
	out, err := r.claimPassNotices(ctx, limit, "claim pass expiry notices", selectSQL,
		[]any{domain.SubscriptionCancelled, now.UTC(), now.UTC().Add(-grace), limit},
		updateSQL, func(id string) []any {
			return []any{id, domain.SubscriptionCancelled, now.UTC(), now.UTC().Add(-grace)}
		})
	if err != nil {
		return nil, fmt.Errorf("repository: claim pass expiry notices: %w", err)
	}
	return out, nil
}

func (r *CandidateRepository) claimPassNotices(ctx context.Context, limit int, label, selectSQL string, selectArgs []any,
	updateSQL string, updateArgs func(id string) []any,
) ([]domain.PassNotice, error) {
	var out []domain.PassNotice
	db := r.db(ctx, false)
	for attempt := 0; len(out) < limit && attempt < 1000; attempt++ {
		var ids []string
		if err := db.Raw(selectSQL, selectArgs...).Scan(&ids).Error; err != nil {
			return nil, fmt.Errorf("%s: list: %w", label, err)
		}
		if len(ids) == 0 {
			break
		}
		for _, id := range ids {
			var rows []domain.PassNotice
			if err := db.Raw(updateSQL, updateArgs(id)...).Scan(&rows).Error; err != nil {
				return nil, fmt.Errorf("%s %s: %w", label, id, err)
			}
			if len(rows) == 0 {
				continue
			}
			out = append(out, rows...)
			if len(out) >= limit {
				out = out[:limit]
				break
			}
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// ReleasePassExpiryNotice undoes an expiry-notice claim whose email was not
// sent, so the next run retries it.
func (r *CandidateRepository) ReleasePassExpiryNotice(ctx context.Context, n domain.PassNotice) error {
	if err := r.db(ctx, false).Model(&domain.CandidateProfile{}).
		Where("id = ? AND pass_expired_notice_for = ?", n.CandidateID, n.PeriodEnd).
		Update("pass_expired_notice_for", nil).Error; err != nil {
		return fmt.Errorf("repository: release pass expiry notice %s: %w", n.CandidateID, err)
	}
	return nil
}

// ListUnpaidWithProfile returns onboarded candidates without the paid
// product — every tier billing.Entitled rejects (free, cancelled, legacy
// values). The weekly jobs digest uses it to re-engage them with a
// non-personalised "new jobs this week" email. It is the complement of
// ListPaidActiveAfter, so no candidate gets both digests.
//
// Status='unverified' rows are excluded: those candidates haven't gone
// through onboarding and have no country / opt-in signal to personalise
// on. Ordered by id so the sweep is deterministic across runs.
func (r *CandidateRepository) ListUnpaidWithProfile(ctx context.Context, limit int) ([]*domain.CandidateProfile, error) {
	var out []*domain.CandidateProfile
	err := r.db(ctx, true).
		Where("status <> ? AND subscription NOT IN ?",
			domain.CandidateUnverified, billing.EntitledTiers()).
		Order("id ASC").
		Limit(limit).
		Find(&out).Error
	return out, err
}

// ListCVNudgeDue returns active candidates whose updated_at is older than
// staleBefore and who were not nudged to update their CV since
// nudgedBefore, oldest first, up to limit rows. Excluding the recently
// nudged keeps them from filling every run's batch.
func (r *CandidateRepository) ListCVNudgeDue(ctx context.Context, staleBefore, nudgedBefore time.Time, limit int) ([]*domain.CandidateProfile, error) {
	var out []*domain.CandidateProfile
	err := r.db(ctx, true).
		Where("status = ? AND updated_at < ?", domain.CandidateActive, staleBefore).
		Where("cv_nudged_at IS NULL OR cv_nudged_at <= ?", dbTime(nudgedBefore)).
		Order("updated_at ASC").
		Limit(limit).
		Find(&out).Error
	if err != nil {
		return nil, fmt.Errorf("repository: list cv nudges due: %w", err)
	}
	return out, nil
}

// ClaimCVNudge stamps cv_nudged_at = at before the nudge is sent, unless the
// candidate was nudged less than gap before at: of concurrent or repeated
// runs only one claims it. prev is the stamp it replaced, for
// ReleaseCVNudge. updated_at is left alone: it is the "CV last updated"
// signal the nudge is about.
func (r *CandidateRepository) ClaimCVNudge(ctx context.Context, candidateID string, at time.Time, gap time.Duration) (prev *time.Time, claimed bool, err error) {
	var row domain.CandidateProfile
	res := r.db(ctx, false).Select("id", "cv_nudged_at").Where("id = ?", candidateID).Limit(1).Find(&row)
	if res.Error != nil {
		return nil, false, fmt.Errorf("repository: read cv nudge %s: %w", candidateID, res.Error)
	}
	if res.RowsAffected == 0 {
		return nil, false, nil
	}
	upd := r.db(ctx, false).Model(&domain.CandidateProfile{}).
		Where("id = ? AND (cv_nudged_at IS NULL OR cv_nudged_at <= ?)", candidateID, dbTime(at).Add(-gap)).
		UpdateColumn("cv_nudged_at", dbTime(at))
	if upd.Error != nil {
		return nil, false, fmt.Errorf("repository: claim cv nudge %s: %w", candidateID, upd.Error)
	}
	if upd.RowsAffected != 1 {
		return nil, false, nil
	}
	return row.CVNudgedAt, true, nil
}

// ReleaseCVNudge undoes a ClaimCVNudge whose send failed, restoring prev,
// unless a later claim has replaced the stamp.
func (r *CandidateRepository) ReleaseCVNudge(ctx context.Context, candidateID string, at time.Time, prev *time.Time) error {
	if err := r.db(ctx, false).Model(&domain.CandidateProfile{}).
		Where("id = ? AND cv_nudged_at = ?", candidateID, dbTime(at)).
		UpdateColumn("cv_nudged_at", prev).Error; err != nil {
		return fmt.Errorf("repository: release cv nudge %s: %w", candidateID, err)
	}
	return nil
}

// GetOnboardingDraft returns the candidate's persisted wizard draft as
// raw JSON. Unknown candidates return `{}` rather than an error — the
// onboarding handler treats "no draft" identically to "candidate
// doesn't exist yet"; a fresh user has the same empty wizard either
// way.
// GetOnboardingDraft returns the draft for a job-seeker row.
// id may be candidate_profiles.id or platform profile_id (JWT sub).
func (r *CandidateRepository) GetOnboardingDraft(ctx context.Context, id string) ([]byte, error) {
	return r.onboardingDraft(ctx, true, id)
}

// draftRowSQL picks the live candidate row a draft id names: the row whose
// profile_id matches, else the one whose id does. Every draft read and the
// compare-and-set use it, so they address the same row.
const draftRowSQL = `SELECT id FROM candidate_profiles
	WHERE (profile_id = ? OR id = ?) AND deleted_at IS NULL
	ORDER BY CASE WHEN profile_id = ? THEN 0 ELSE 1 END LIMIT 1`

func (r *CandidateRepository) onboardingDraft(ctx context.Context, readOnly bool, id string) ([]byte, error) {
	var result struct {
		OnboardingDraft []byte `gorm:"column:onboarding_draft"`
	}
	err := r.db(ctx, readOnly).
		Raw(`SELECT onboarding_draft FROM candidate_profiles WHERE id = (`+draftRowSQL+`)`, id, id, id).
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

// GetOnboardingDraftPrimary is GetOnboardingDraft read from the primary,
// for read-modify-write loops that compare-and-set what they read.
func (r *CandidateRepository) GetOnboardingDraftPrimary(ctx context.Context, id string) ([]byte, error) {
	return r.onboardingDraft(ctx, false, id)
}

// EnsureOnboardingDraftRow makes sure a candidate row exists for this
// platform profile_id (or candidate id) without touching its draft, so a
// draft merge can compare-and-set against it.
func (r *CandidateRepository) EnsureOnboardingDraftRow(ctx context.Context, profileOrCandidateID string) error {
	if _, err := r.EnsureByProfileID(ctx, profileOrCandidateID); err != nil {
		if byID, idErr := r.GetByID(ctx, profileOrCandidateID); idErr == nil && byID != nil {
			return nil
		}
		return err
	}
	return nil
}

// CompareAndSetOnboardingDraft writes next only while the stored draft
// still equals prev (jsonb equality; a missing draft equals '{}'). It
// reports whether it wrote, so a caller merging into the draft can re-read
// and retry instead of overwriting a concurrent chat turn.
func (r *CandidateRepository) CompareAndSetOnboardingDraft(ctx context.Context, id string, prev, next []byte) (bool, error) {
	res := r.db(ctx, false).Exec(`UPDATE candidate_profiles SET onboarding_draft = ?::jsonb, updated_at = NOW()
		WHERE id = (`+draftRowSQL+`) AND COALESCE(onboarding_draft, '{}'::jsonb) = ?::jsonb`,
		string(next), id, id, id, string(prev))
	if res.Error != nil {
		return false, res.Error
	}
	return res.RowsAffected > 0, nil
}

// ClearOnboardingDraft resets the draft to '{}'. id may be candidate id
// or profile_id.
func (r *CandidateRepository) ClearOnboardingDraft(ctx context.Context, id string) error {
	return r.db(ctx, false).
		Exec(`UPDATE candidate_profiles SET onboarding_draft = '{}'::jsonb, updated_at = NOW()
		      WHERE (id = ? OR profile_id = ?) AND deleted_at IS NULL`, id, id).Error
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
