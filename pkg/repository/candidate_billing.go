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
	"github.com/stawi-opportunities/opportunities/pkg/dataguard"
	"github.com/stawi-opportunities/opportunities/pkg/domain"
)

var _ billing.SubscriptionMirror = (*CandidateRepository)(nil)

// freeCaps are the match-index caps of the free plan (1/day, 3/week).
const freeDailyCap, freeWeeklyCap = 1, 3

// resolveBillingCandidate finds the candidate a billing change is about:
// by product id or profile id (external_entity_id), else by the billing
// subscription id, else by the billing profile id.
func (r *CandidateRepository) resolveBillingCandidate(ctx context.Context, ch billing.SubscriptionChange) (*domain.CandidateProfile, error) {
	if key := strings.TrimSpace(ch.CandidateKey); key != "" {
		c, err := r.ResolveByProfileID(ctx, key)
		if err != nil {
			return nil, fmt.Errorf("repository: resolve candidate %s: %w", key, err)
		}
		if c != nil {
			return c, nil
		}
	}
	if sub := strings.TrimSpace(ch.SubscriptionID); sub != "" {
		var c domain.CandidateProfile
		err := r.db(ctx, false).Where("billing_subscription_id = ?", sub).Order("updated_at DESC").First(&c).Error
		if err == nil {
			return &c, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("repository: candidate for billing subscription %s: %w", sub, err)
		}
	}
	if p := strings.TrimSpace(ch.ProfileID); p != "" {
		c, err := r.ResolveByProfileID(ctx, p)
		if err != nil {
			return nil, fmt.Errorf("repository: resolve candidate profile %s: %w", p, err)
		}
		if c != nil {
			return c, nil
		}
	}
	return nil, billing.ErrCandidateUnknown
}

// insertReceipt inserts r in tx; false when the key already exists.
func insertReceipt(tx *gorm.DB, r billing.Receipt) (bool, error) {
	res := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&billing.LifecycleReceipt{
		Key:            r.Key,
		Event:          r.Event,
		SubscriptionID: r.SubscriptionID,
		InvoiceID:      r.InvoiceID,
		CandidateID:    r.CandidateID,
	})
	if res.Error != nil {
		return false, fmt.Errorf("repository: insert lifecycle receipt %s: %w", r.Key, res.Error)
	}
	return res.RowsAffected > 0, nil
}

func receiptExists(tx *gorm.DB, key string) (bool, error) {
	var n int64
	if err := tx.Model(&billing.LifecycleReceipt{}).Where("key = ?", key).Count(&n).Error; err != nil {
		return false, fmt.Errorf("repository: read lifecycle receipt %s: %w", key, err)
	}
	return n > 0, nil
}

// ApplySubscriptionChange mirrors one billing subscription change onto the
// candidate row (and its match caps) in one transaction. See
// billing.SubscriptionMirror.
func (r *CandidateRepository) ApplySubscriptionChange(ctx context.Context, ch billing.SubscriptionChange) (bool, error) {
	if strings.TrimSpace(ch.SubscriptionID) == "" {
		return false, errors.New("repository: subscription change without subscription id")
	}
	cand, err := r.resolveBillingCandidate(ctx, ch)
	if err != nil {
		return false, err
	}
	applied, duplicate, heldID := false, false, ""
	err = r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		// Serialise with ApplyFullRefund via the candidate guard, so the
		// refund receipt check below sees a refund committed before this
		// change.
		if err := lockCandidate(tx, cand.ID); err != nil {
			return err
		}
		if err := recordPaidPeriod(tx, ch); err != nil {
			return err
		}
		if ch.Receipt.Key != "" {
			rc := ch.Receipt
			if rc.CandidateID == "" {
				rc.CandidateID = cand.ID
			}
			fresh, err := insertReceipt(tx, rc)
			if err != nil {
				return err
			}
			if !fresh {
				return nil // replay
			}
		}
		if ch.Kind == billing.ChangePaid || ch.Kind == billing.ChangePastDue || ch.Kind == billing.ChangeReinstated {
			refunded, err := receiptExists(tx, billing.RefundReceiptKey(ch.SubscriptionID))
			if err != nil {
				return err
			}
			if refunded {
				return nil // a refunded subscription is never re-granted
			}
		}
		// Re-read under the guard: the row may have moved since it was
		// resolved (another subscription paid, a pass bought).
		var cur domain.CandidateProfile
		if err := tx.Where("id = ?", cand.ID).First(&cur).Error; err != nil {
			return fmt.Errorf("repository: reload candidate %s: %w", cand.ID, err)
		}
		heldID = cur.BillingSubscriptionID
		var err error
		applied, duplicate, err = applyChange(tx, &cur, ch)
		return err
	})
	if err != nil {
		return false, err
	}
	if duplicate {
		return false, fmt.Errorf("%w: candidate %s holds %s, not %s",
			billing.ErrDuplicateSubscription, cand.ID, heldID, ch.SubscriptionID)
	}
	return applied, nil
}

// recordPaidPeriod stores on the checkout rows of ch.PaidInvoiceID the
// period end its payment opened (only forward: billing's first billed of a
// hosted renewal may still carry the old period end). Rows of other
// subscriptions are never touched.
func recordPaidPeriod(tx *gorm.DB, ch billing.SubscriptionChange) error {
	inv := strings.TrimSpace(ch.PaidInvoiceID)
	if ch.Kind != billing.ChangePaid || inv == "" || ch.PeriodEnd.IsZero() {
		return nil
	}
	end := ch.PeriodEnd.UTC()
	if err := tx.Model(&billing.CheckoutRecord{}).
		Where("billing_invoice_id = ? AND billing_subscription_id = ?", inv, ch.SubscriptionID).
		Updates(map[string]any{
			"paid_period_end": gorm.Expr("GREATEST(COALESCE(paid_period_end, ?::timestamptz), ?::timestamptz)", end, end),
			"updated_at":      gorm.Expr("now()"),
		}).Error; err != nil {
		return fmt.Errorf("repository: record paid period of invoice %s: %w", inv, err)
	}
	return nil
}

// applyPaused pauses the row on the subscription billing could not renew,
// only once the paid period is over: billing's (ch.PeriodEnd, when known)
// and the row's own (carried pass days run past billing's). A past_due
// while paid time remains changes nothing; the period-end sweep pauses the
// row when it runs out. An opted-out row is left to the sweep, which
// cancels it. The match caps fall back to the free ones.
func applyPaused(tx *gorm.DB, cand *domain.CandidateProfile, ch billing.SubscriptionChange) (bool, error) {
	now := time.Now()
	if !ch.PeriodEnd.IsZero() && ch.PeriodEnd.After(now) {
		return false, nil
	}
	if cand.CurrentPeriodEnd == nil || cand.CurrentPeriodEnd.After(now) {
		return false, nil
	}
	res := tx.Model(&domain.CandidateProfile{}).
		Where("id = ? AND billing_subscription_id = ? AND subscription IN ? AND cancel_at_period_end = false AND current_period_end <= now()",
			cand.ID, ch.SubscriptionID, billing.EntitledTiers()).
		Updates(map[string]any{"subscription": domain.SubscriptionPastDue, "auto_apply": false})
	if res.Error != nil {
		return false, fmt.Errorf("repository: pause subscription for %s: %w", cand.ID, res.Error)
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	return true, syncIndexCaps(tx, matchKeys(cand), freeDailyCap, freeWeeklyCap)
}

func applyChange(tx *gorm.DB, cand *domain.CandidateProfile, ch billing.SubscriptionChange) (applied, duplicate bool, err error) {
	switch ch.Kind {
	case billing.ChangePaid:
		return applyPaid(tx, cand, ch)
	case billing.ChangePastDue:
		applied, err := applyPaused(tx, cand, ch)
		return applied, false, err
	case billing.ChangeCancelled:
		applied, err := applyCancelled(tx, cand, ch)
		return applied, false, err
	case billing.ChangeGone:
		applied, err := releasePaused(tx, cand, ch.SubscriptionID)
		return applied, false, err
	case billing.ChangeSuspended:
		applied, err := applySuspended(tx, cand, ch)
		return applied, false, err
	case billing.ChangeReinstated:
		applied, err := applyReinstated(tx, cand, ch)
		return applied, false, err
	default:
		return false, false, fmt.Errorf("repository: unknown subscription change %q", ch.Kind)
	}
}

// applyPaid sets the candidate paid on the billing subscription up to
// ch.PeriodEnd plus the row's carried pass time. The period end only moves
// forward (an older event replayed late never shortens it).
//
// cand is the row read under the candidate lock. Three cases:
//   - same subscription: the period moves forward, the carry is kept;
//   - another subscription the row is still entitled on: a second
//     subscription was paid (two pending checkouts). Nothing is granted; its
//     checkout is flagged OutcomeDuplicateSubscription for a refund and
//     duplicate is returned so the caller cancels it in billing;
//   - a paused row on the same subscription: the renewal was paid late;
//     the plan is restored at once with billing's new period end (a full
//     month from payment). The carried days were used before it paused.
//   - no subscription or an ended one: the subscription takes over. An
//     entitled one-month pass it replaces is not lost: the days left on it
//     become the carry, added to every period end of the subscription.
func applyPaid(tx *gorm.DB, cand *domain.CandidateProfile, ch billing.SubscriptionChange) (applied, duplicate bool, err error) {
	if ch.PeriodEnd.IsZero() {
		return false, false, errors.New("repository: paid subscription change without period end")
	}
	entitled := billing.Entitled(string(cand.Subscription))
	// A suspended row still holds its subscription and period: it is
	// treated as entitled here (no takeover, carry kept), and stays
	// suspended while a dispute on the subscription is open.
	holding := entitled || billing.Suspended(string(cand.Subscription))
	held := cand.BillingSubscriptionID
	if held != "" && held != ch.SubscriptionID && holding {
		if err := flagDuplicateSubscription(tx, ch.SubscriptionID); err != nil {
			return false, false, err
		}
		return false, true, nil
	}
	if !entitled && !ch.PeriodEnd.After(time.Now()) {
		// A late replay of an older period (e.g. billing's first billed of
		// a hosted renewal, which still carries the ended period) does not
		// restore a paused or ended row: only a period still to come does.
		return false, false, nil
	}
	carry := cand.BillingCarrySeconds
	if !holding {
		// The carried days were used up when the row lapsed; a late
		// payment of the same subscription does not grant them again.
		carry = 0
	}
	if held != ch.SubscriptionID {
		carry = 0
		if entitled && held == "" && cand.SubscriptionID != "" && cand.CurrentPeriodEnd != nil {
			if left := time.Until(*cand.CurrentPeriodEnd); left > 0 {
				carry = int64(left / time.Second)
			}
		}
	}
	end := ch.PeriodEnd.UTC().Add(time.Duration(carry) * time.Second)
	plan := strings.TrimSpace(ch.PlanCode)
	if plan == "" {
		plan = cand.PlanID
	}
	// Billing's next charge date moves forward on the same subscription
	// only; a subscription taking over starts from its own.
	billingEnd := any(ch.PeriodEnd.UTC())
	if held == ch.SubscriptionID {
		billingEnd = gorm.Expr("GREATEST(COALESCE(billing_period_end, ?::timestamptz), ?::timestamptz)",
			ch.PeriodEnd.UTC(), ch.PeriodEnd.UTC())
	}
	disputed, err := openDisputes(tx, ch.SubscriptionID)
	if err != nil {
		return false, false, err
	}
	tier := domain.SubscriptionPaid
	if disputed > 0 {
		// The period is recorded, but access stays withheld until the
		// dispute is closed (ChangeReinstated).
		tier = domain.SubscriptionSuspended
	}
	updates := map[string]any{
		"subscription":            tier,
		"billing_subscription_id": ch.SubscriptionID,
		"billing_carry_seconds":   carry,
		"billing_period_end":      billingEnd,
		"current_period_end": gorm.Expr(
			"GREATEST(COALESCE(current_period_end, ?::timestamptz), ?::timestamptz)", end, end),
		"cancel_at_period_end": ch.CancelAtPeriodEnd,
		"auto_apply":           false,
	}
	if plan != "" {
		updates["plan_id"] = plan
	}
	res := tx.Model(&domain.CandidateProfile{}).Where("id = ?", cand.ID).Updates(updates)
	if res.Error != nil {
		return false, false, fmt.Errorf("repository: mirror paid subscription for %s: %w", cand.ID, res.Error)
	}
	if res.RowsAffected == 0 {
		return false, false, nil
	}
	daily, weekly := planCaps(plan)
	if tier != domain.SubscriptionPaid {
		daily, weekly = freeDailyCap, freeWeeklyCap
	}
	if err := syncIndexCaps(tx, matchKeys(cand), daily, weekly); err != nil {
		return false, false, err
	}
	return true, false, nil
}

// openDisputes counts the disputes on subscriptionID that are open: opened
// (DisputeOpenedKey receipt) and not closed (no DisputeClosedKey receipt).
func openDisputes(tx *gorm.DB, subscriptionID string) (int, error) {
	var opened []string
	if err := tx.Model(&billing.LifecycleReceipt{}).
		Where("subscription_id = ? AND event = ?", subscriptionID, billing.LifecycleSuspended).
		Pluck("key", &opened).Error; err != nil {
		return 0, fmt.Errorf("repository: read disputes of %s: %w", subscriptionID, err)
	}
	if len(opened) == 0 {
		return 0, nil
	}
	prefix := billing.DisputeOpenedKey(subscriptionID, "")
	closedKeys := make([]string, 0, len(opened))
	for _, k := range opened {
		closedKeys = append(closedKeys, billing.DisputeClosedKey(subscriptionID, strings.TrimPrefix(k, prefix)))
	}
	var closed int64
	if err := tx.Model(&billing.LifecycleReceipt{}).Where("key IN ?", closedKeys).Count(&closed).Error; err != nil {
		return 0, fmt.Errorf("repository: read closed disputes of %s: %w", subscriptionID, err)
	}
	return len(opened) - int(closed), nil
}

// applySuspended withholds paid access while the dispute ch.DisputeID is
// open: an entitled row on the subscription becomes suspended (free tier
// and caps; plan, period, carry and billing ids kept). A dispute whose
// reinstated event was mirrored first is already closed and changes
// nothing; a row that is not entitled on the subscription has no access to
// withhold (the open dispute still blocks every later grant, applyPaid).
func applySuspended(tx *gorm.DB, cand *domain.CandidateProfile, ch billing.SubscriptionChange) (bool, error) {
	if strings.TrimSpace(ch.DisputeID) == "" {
		return false, errors.New("repository: suspended change without dispute id")
	}
	closed, err := receiptExists(tx, billing.DisputeClosedKey(ch.SubscriptionID, ch.DisputeID))
	if err != nil || closed {
		return false, err
	}
	// The disputed payment was already refunded in full (a lost dispute's
	// refund delivered before its suspended event): the refund settled the
	// dispute and no reinstated will follow, so it is closed now and
	// nothing is withheld.
	if inv := strings.TrimSpace(ch.Receipt.InvoiceID); inv != "" {
		refunded, err := receiptExists(tx, billing.ReceiptKey(billing.LifecycleRefunded, ch.SubscriptionID, inv))
		if err != nil {
			return false, err
		}
		if refunded {
			_, err := insertReceipt(tx, billing.Receipt{
				Key:   billing.DisputeClosedKey(ch.SubscriptionID, ch.DisputeID),
				Event: billing.LifecycleRefunded, SubscriptionID: ch.SubscriptionID, InvoiceID: inv, CandidateID: cand.ID,
			})
			return false, err
		}
	}
	res := tx.Model(&domain.CandidateProfile{}).
		Where("id = ? AND billing_subscription_id = ? AND subscription IN ?", cand.ID, ch.SubscriptionID, billing.EntitledTiers()).
		Updates(map[string]any{"subscription": domain.SubscriptionSuspended, "auto_apply": false})
	if res.Error != nil {
		return false, fmt.Errorf("repository: suspend subscription for %s: %w", cand.ID, res.Error)
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	return true, syncIndexCaps(tx, matchKeys(cand), freeDailyCap, freeWeeklyCap)
}

// applyReinstated restores a row suspended on the subscription once its
// last open dispute is closed (the caller has already skipped a refunded
// subscription). While the paid period runs the row is paid again with its
// plan's caps; once it is over the row becomes what the period-end sweep
// makes of an ended period (cancelled when opted out, else paused for the
// renewal), never paid.
func applyReinstated(tx *gorm.DB, cand *domain.CandidateProfile, ch billing.SubscriptionChange) (bool, error) {
	return restoreSuspended(tx, cand, ch.SubscriptionID)
}

// restoreSuspended restores a row suspended on subscriptionID when no
// dispute on it is open (see applyReinstated).
func restoreSuspended(tx *gorm.DB, cand *domain.CandidateProfile, subscriptionID string) (bool, error) {
	if cand.BillingSubscriptionID != subscriptionID || !billing.Suspended(string(cand.Subscription)) {
		return false, nil
	}
	open, err := openDisputes(tx, subscriptionID)
	if err != nil || open > 0 {
		return false, err
	}
	q := tx.Model(&domain.CandidateProfile{}).
		Where("id = ? AND billing_subscription_id = ? AND subscription = ?", cand.ID, subscriptionID, domain.SubscriptionSuspended)
	if cand.CurrentPeriodEnd != nil && cand.CurrentPeriodEnd.After(time.Now()) {
		res := q.Where("current_period_end > now()").Updates(map[string]any{"subscription": domain.SubscriptionPaid})
		if res.Error != nil {
			return false, fmt.Errorf("repository: reinstate subscription for %s: %w", cand.ID, res.Error)
		}
		if res.RowsAffected == 0 {
			return false, nil
		}
		daily, weekly := planCaps(cand.PlanID)
		return true, syncIndexCaps(tx, matchKeys(cand), daily, weekly)
	}
	updates := map[string]any{"subscription": domain.SubscriptionPastDue}
	if cand.CancelAtPeriodEnd {
		updates = map[string]any{"subscription": domain.SubscriptionCancelled, "plan_id": "", "cancel_at_period_end": false}
	}
	res := q.Updates(updates)
	if res.Error != nil {
		return false, fmt.Errorf("repository: end reinstated subscription for %s: %w", cand.ID, res.Error)
	}
	return res.RowsAffected > 0, nil
}

// flagDuplicateSubscription marks the checkout(s) that paid subscriptionID
// as a duplicate owed a refund. It overrides an earlier outcome (the
// checkout may have been activated before the other subscription won).
func flagDuplicateSubscription(tx *gorm.DB, subscriptionID string) error {
	if err := tx.Model(&billing.CheckoutRecord{}).
		Where("billing_subscription_id = ? AND kind = ?", subscriptionID, billing.KindSubscription).
		Updates(map[string]any{
			"activation_outcome": billing.OutcomeDuplicateSubscription,
			"updated_at":         gorm.Expr("now()"),
		}).Error; err != nil {
		return fmt.Errorf("repository: flag duplicate subscription %s: %w", subscriptionID, err)
	}
	return nil
}

// applyCancelled records that the subscription will not renew. When the
// period is already over (Ended) the row leaves the paid plan now, the
// way the period-end sweep ends a cancelled pass (a paused row included:
// billing expired it unpaid, or it was cancelled while suspended); a row
// whose access runs
// on past billing's period end on carried pass days is only flagged, and
// the sweep ends it at its own period end.
//
// A paused row (its period is already over, read under the lock) is
// released instead, on any cancel, soft or not: billing voided its
// renewal, so nothing can restore it and the seeker must be free to start
// a new subscription.
func applyCancelled(tx *gorm.DB, cand *domain.CandidateProfile, ch billing.SubscriptionChange) (bool, error) {
	if billing.Paused(string(cand.Subscription)) && cand.BillingSubscriptionID == ch.SubscriptionID {
		return releasePaused(tx, cand, ch.SubscriptionID)
	}
	q := tx.Model(&domain.CandidateProfile{}).Where("id = ? AND billing_subscription_id = ?", cand.ID, ch.SubscriptionID)
	// cand is the row read under the candidate lock: whether it is paused,
	// and its carried days, are decided from it, not from the caller's
	// earlier read. ch.Ended is billing's state (CANCELLED / EXPIRED with
	// its period over).
	carried := cand.BillingCarrySeconds > 0 && cand.CurrentPeriodEnd != nil && cand.CurrentPeriodEnd.After(time.Now())
	if !ch.Ended || carried {
		res := q.Updates(map[string]any{"cancel_at_period_end": true})
		if res.Error != nil {
			return false, fmt.Errorf("repository: mirror cancelled subscription for %s: %w", cand.ID, res.Error)
		}
		return res.RowsAffected > 0, nil
	}
	res := q.Where("subscription IN ?", billing.HeldTiers()).Updates(map[string]any{
		"subscription":         domain.SubscriptionCancelled,
		"plan_id":              "",
		"cancel_at_period_end": false,
		"auto_apply":           false,
	})
	if res.Error != nil {
		return false, fmt.Errorf("repository: end cancelled subscription for %s: %w", cand.ID, res.Error)
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	return true, syncIndexCaps(tx, matchKeys(cand), freeDailyCap, freeWeeklyCap)
}

// releasePaused ends a paused row on subscriptionID whose subscription
// billing has ended or lost: free plan, plan_id and the billing link
// (subscription id, period end, carried days) cleared, free match caps.
// The checkout rows keep the subscription id for refunds and history.
func releasePaused(tx *gorm.DB, cand *domain.CandidateProfile, subscriptionID string) (bool, error) {
	if strings.TrimSpace(subscriptionID) == "" {
		return false, nil
	}
	res := tx.Model(&domain.CandidateProfile{}).
		Where("id = ? AND billing_subscription_id = ? AND subscription = ?", cand.ID, subscriptionID, domain.SubscriptionPastDue).
		Updates(map[string]any{
			"subscription":            domain.SubscriptionFree,
			"plan_id":                 "",
			"billing_subscription_id": "",
			"billing_period_end":      nil,
			"billing_carry_seconds":   0,
			"billing_not_found_since": nil,
			"cancel_at_period_end":    false,
			"auto_apply":              false,
		})
	if res.Error != nil {
		return false, fmt.Errorf("repository: release paused subscription for %s: %w", cand.ID, res.Error)
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	return true, syncIndexCaps(tx, matchKeys(cand), freeDailyCap, freeWeeklyCap)
}

// ClaimReceipt implements billing.SubscriptionMirror.
func (r *CandidateRepository) ClaimReceipt(ctx context.Context, rc billing.Receipt) (bool, error) {
	return insertReceipt(r.db(ctx, false), rc)
}

// ReleaseReceipt implements billing.SubscriptionMirror.
func (r *CandidateRepository) ReleaseReceipt(ctx context.Context, key string) error {
	if err := r.db(ctx, false).Where("key = ?", key).Delete(&billing.LifecycleReceipt{}).Error; err != nil {
		return fmt.Errorf("repository: release lifecycle receipt %s: %w", key, err)
	}
	return nil
}

// HasReceipt implements billing.SubscriptionMirror.
func (r *CandidateRepository) HasReceipt(ctx context.Context, key string) (bool, error) {
	return receiptExists(r.db(ctx, false), key)
}

// ListBillingSubscribers implements billing.SubscriptionMirror. A paused
// subscription is listed until billing cancels or expires it; one that
// has ended (the row holds no plan and its period ended more than
// billing.BillingSyncAfterEnd ago) is not.
func (r *CandidateRepository) ListBillingSubscribers(ctx context.Context, limit int) ([]billing.BillingSubscriber, error) {
	if limit <= 0 {
		limit = 100
	}
	var out []billing.BillingSubscriber
	err := r.db(ctx, true).Model(&domain.CandidateProfile{}).
		Select("id AS candidate_id, COALESCE(profile_id, '') AS profile_id, COALESCE(plan_id, '') AS plan_id, billing_subscription_id").
		Where("billing_subscription_id <> ''").
		Where("subscription IN ? OR current_period_end IS NULL OR current_period_end > ?",
			billing.HeldTiers(), time.Now().UTC().Add(-billing.BillingSyncAfterEnd)).
		Order("billing_synced_at ASC NULLS FIRST, id").
		Limit(limit).
		Scan(&out).Error
	if err != nil {
		return nil, fmt.Errorf("repository: list billing subscribers: %w", err)
	}
	return out, nil
}

// MarkBillingNotFound implements billing.SubscriptionMirror. The first
// NotFound for the held subscription is kept; a row that moved to another
// subscription meanwhile is only touched.
func (r *CandidateRepository) MarkBillingNotFound(ctx context.Context, candidateID, subscriptionID string) (time.Time, error) {
	var row struct{ BillingNotFoundSince *time.Time }
	err := r.db(ctx, false).Raw(`
UPDATE candidate_profiles
   SET billing_synced_at = now(),
       billing_not_found_since = CASE WHEN billing_subscription_id = ?
                                      THEN COALESCE(billing_not_found_since, now()) ELSE NULL END
 WHERE id = ?
RETURNING billing_not_found_since`, subscriptionID, candidateID).Scan(&row).Error
	if err != nil {
		return time.Time{}, fmt.Errorf("repository: mark billing not found %s: %w", candidateID, err)
	}
	if row.BillingNotFoundSince == nil {
		return time.Now().UTC(), nil
	}
	return row.BillingNotFoundSince.UTC(), nil
}

// TouchBillingSynced implements billing.SubscriptionMirror.
func (r *CandidateRepository) TouchBillingSynced(ctx context.Context, candidateID string) error {
	if err := r.db(ctx, false).Model(&domain.CandidateProfile{}).Where("id = ?", candidateID).
		UpdateColumns(map[string]any{"billing_synced_at": time.Now().UTC(), "billing_not_found_since": nil}).Error; err != nil {
		return fmt.Errorf("repository: touch billing synced %s: %w", candidateID, err)
	}
	return nil
}

// ApplyFullRefund implements billing.SubscriptionMirror. The checkout's
// refund_applied_at is claimed first; only the claimer changes the
// candidate, so concurrent or repeated sweeps apply a refund once. The
// candidate's paid period ends now only when the refunded pass is what
// they hold; a refund of an older pass superseded by a later one records
// only.
//
// A billing subscription checkout (signup or a renewal paid on its hosted
// page) is not applied here: the checkout does not say which period it
// paid for, and a late refund of the signup after a renewal must not end
// the newer period. Its full refund is recorded (refund_state) and left
// to billing's subscription.refunded event (ApplySubscriptionRefund),
// which carries the refunded period and claims the same refund_applied_at.
func (r *CandidateRepository) ApplyFullRefund(ctx context.Context, promptID string) (billing.RefundOutcome, error) {
	var out billing.RefundOutcome
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		// Claim the candidate before touching the checkout, in the same
		// order as ApplySubscriptionRefund (candidate, then checkout), so
		// the refund watch and the refunded event serialise.
		var head struct {
			CandidateID           string
			Kind                  string
			BillingSubscriptionID string
		}
		if err := tx.Raw(`SELECT candidate_id, kind, billing_subscription_id FROM candidate_checkouts WHERE prompt_id = ?`,
			promptID).Scan(&head).Error; err != nil {
			return fmt.Errorf("repository: read refunded checkout %s: %w", promptID, err)
		}
		cand, err := r.resolveKeyTx(tx, head.CandidateID)
		if err != nil && !errors.Is(err, ErrCandidateNotFound) {
			return err
		}
		if cand != nil {
			if err := lockCandidate(tx, cand.ID); err != nil {
				return err
			}
		}
		if head.Kind == billing.KindSubscription || head.BillingSubscriptionID != "" {
			res := tx.Exec(`
UPDATE candidate_checkouts SET refund_state = 'full', refund_checked_at = now(), updated_at = now()
 WHERE prompt_id = ? AND status = 'paid' AND refund_applied_at IS NULL`, promptID)
			if res.Error != nil {
				return fmt.Errorf("repository: record subscription refund %s: %w", promptID, res.Error)
			}
			out.Deferred = res.RowsAffected > 0
			out.BillingSubscriptionID = head.BillingSubscriptionID
			return nil
		}
		var row billing.CheckoutRecord
		res := tx.Raw(`
UPDATE candidate_checkouts
   SET refund_state = 'full', refund_applied_at = now(), updated_at = now()
 WHERE prompt_id = ? AND status = 'paid' AND refund_applied_at IS NULL
RETURNING prompt_id, candidate_id, plan_id, subscription_id, kind, billing_subscription_id, billing_invoice_id`,
			promptID).Scan(&row)
		if res.Error != nil {
			return fmt.Errorf("repository: claim refund %s: %w", promptID, res.Error)
		}
		if res.RowsAffected == 0 || row.PromptID == "" {
			return nil // already applied, or not a paid checkout
		}
		out.Applied = true
		if cand == nil {
			return nil // the marker records the refund; nothing to end
		}
		out.CandidateID = cand.ID
		// Re-read under the guard: the row may have moved since it was resolved.
		if err := tx.Where("id = ?", cand.ID).First(cand).Error; err != nil {
			return fmt.Errorf("repository: reload candidate %s: %w", cand.ID, err)
		}
		if cand.SubscriptionID != row.PromptID && (row.SubscriptionID == "" || cand.SubscriptionID != row.SubscriptionID) {
			return nil
		}
		out.EndedAccess, err = endRefundedPeriod(tx, cand)
		return err
	})
	if err != nil {
		return billing.RefundOutcome{}, err
	}
	return out, nil
}

// ApplySubscriptionRefund implements billing.SubscriptionMirror: the full
// refund of one paid invoice of a billing subscription (an auto-charged
// renewal included). It takes the same path as ApplyFullRefund: a paid
// checkout of that invoice has its refund_applied_at claimed (so the
// refund watch and this event apply it once between them); without one, a
// receipt per invoice makes it once. The claimer blocks every later grant
// of the subscription and ends the paid period when it is the one held.
// This is the only path that ends a subscription payment's period
// (ApplyFullRefund defers subscription checkouts to it).
func (r *CandidateRepository) ApplySubscriptionRefund(ctx context.Context, rf billing.SubscriptionRefund) (billing.RefundOutcome, error) {
	sub, inv := strings.TrimSpace(rf.SubscriptionID), strings.TrimSpace(rf.InvoiceID)
	if sub == "" || inv == "" {
		return billing.RefundOutcome{}, errors.New("repository: subscription refund without subscription or invoice id")
	}
	cand, err := r.resolveBillingCandidate(ctx, billing.SubscriptionChange{
		CandidateKey: rf.CandidateKey, ProfileID: rf.ProfileID, SubscriptionID: sub})
	if err != nil {
		return billing.RefundOutcome{}, err
	}
	out := billing.RefundOutcome{CandidateID: cand.ID, BillingSubscriptionID: sub}
	err = r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := lockCandidate(tx, cand.ID); err != nil {
			return err
		}
		var rows []billing.CheckoutRecord
		if err := tx.Raw(`
SELECT prompt_id, refund_applied_at FROM candidate_checkouts
 WHERE billing_invoice_id = ? AND billing_subscription_id = ? AND status = 'paid'`, inv, sub).Scan(&rows).Error; err != nil {
			return fmt.Errorf("repository: read refunded invoice %s checkout: %w", inv, err)
		}
		claimed := false
		for _, row := range rows {
			if row.RefundAppliedAt != nil {
				return nil // the refund watch applied it
			}
			res := tx.Exec(`
UPDATE candidate_checkouts
   SET refund_state = 'full', refunded_amount = ?, refund_applied_at = now(), updated_at = now()
 WHERE prompt_id = ? AND refund_applied_at IS NULL`, rf.RefundedAmount, row.PromptID)
			if res.Error != nil {
				return fmt.Errorf("repository: claim refund %s: %w", row.PromptID, res.Error)
			}
			if res.RowsAffected > 0 {
				claimed = true
			}
		}
		fresh, err := insertReceipt(tx, billing.Receipt{
			Key:   billing.ReceiptKey(billing.LifecycleRefunded, sub, inv),
			Event: billing.LifecycleRefunded, SubscriptionID: sub, InvoiceID: inv, CandidateID: cand.ID,
		})
		if err != nil {
			return err
		}
		if !fresh && !claimed {
			return nil // replay
		}
		out.Applied = true
		var cur domain.CandidateProfile
		if err := tx.Where("id = ?", cand.ID).First(&cur).Error; err != nil {
			return fmt.Errorf("repository: reload candidate %s: %w", cand.ID, err)
		}
		out.EndedAccess, err = refundBillingSubscription(tx, &cur, sub, inv, rf.PeriodEnd)
		if err != nil {
			return err
		}
		return settleLostDisputes(tx, cand.ID, sub, inv)
	})
	if err != nil {
		return billing.RefundOutcome{}, err
	}
	return out, nil
}

// settleLostDisputes closes the disputes on invoice inv of subscription
// sub, which its full refund settles (a lost dispute is published as the
// refund of the disputed payment). When the refund did not end access (it
// was for an older period than the one held: a renewal paid during the
// dispute) and no other dispute is open, the row suspended for it is
// restored the way a won dispute restores it: paid while the held period
// runs (the refund receipt still stops every later renewal grant), else
// what the period-end sweep makes of it.
func settleLostDisputes(tx *gorm.DB, candidateID, sub, inv string) error {
	var rows []billing.LifecycleReceipt
	if err := tx.Where("subscription_id = ? AND event = ? AND invoice_id = ?", sub, billing.LifecycleSuspended, inv).
		Find(&rows).Error; err != nil {
		return fmt.Errorf("repository: read disputes of invoice %s: %w", inv, err)
	}
	if len(rows) == 0 {
		return nil
	}
	prefix := billing.DisputeOpenedKey(sub, "")
	for _, r := range rows {
		if _, err := insertReceipt(tx, billing.Receipt{
			Key:   billing.DisputeClosedKey(sub, strings.TrimPrefix(r.Key, prefix)),
			Event: billing.LifecycleRefunded, SubscriptionID: sub, InvoiceID: inv, CandidateID: candidateID,
		}); err != nil {
			return err
		}
	}
	var cur domain.CandidateProfile
	if err := tx.Where("id = ?", candidateID).First(&cur).Error; err != nil {
		return fmt.Errorf("repository: reload candidate %s: %w", candidateID, err)
	}
	_, err := restoreSuspended(tx, &cur, sub)
	return err
}

// refundBillingSubscription records a full refund of a billing
// subscription payment on the locked candidate: the refund receipt blocks
// every later grant of the subscription (lifecycle replays, the
// GetSubscription sync), and the paid period ends now when the candidate
// holds that subscription on the refunded period. periodEnd is the
// refunded period's end (zero: unknown, taken as the current one); a
// period that is already over, or one a later renewal has followed, is
// recorded only.
func refundBillingSubscription(tx *gorm.DB, cand *domain.CandidateProfile, sub, invoice string, periodEnd time.Time) (bool, error) {
	if _, err := insertReceipt(tx, billing.Receipt{
		Key: billing.RefundReceiptKey(sub), Event: "refund",
		SubscriptionID: sub, InvoiceID: invoice, CandidateID: cand.ID,
	}); err != nil {
		return false, err
	}
	if cand.BillingSubscriptionID != sub {
		return false, nil
	}
	if !periodEnd.IsZero() {
		pe := periodEnd.UTC().Truncate(time.Second)
		if !pe.After(time.Now()) {
			return false, nil // that period is over
		}
		// Billing's period end; on a row mirrored before it was recorded,
		// the access end less the carried pass days.
		held := cand.BillingPeriodEnd
		if held == nil && cand.CurrentPeriodEnd != nil {
			t := cand.CurrentPeriodEnd.Add(-time.Duration(cand.BillingCarrySeconds) * time.Second)
			held = &t
		}
		if held != nil && held.UTC().Truncate(time.Second).After(pe) {
			return false, nil // a later renewal is what they hold now
		}
	}
	return endRefundedPeriod(tx, cand)
}

// endRefundedPeriod moves a candidate holding a plan (entitled or paused:
// a refunded subscription is never restored, so it is not left paused) to
// the free plan now.
func endRefundedPeriod(tx *gorm.DB, cand *domain.CandidateProfile) (bool, error) {
	upd := tx.Model(&domain.CandidateProfile{}).Where("id = ? AND subscription IN ?", cand.ID, billing.HeldTiers()).
		Updates(map[string]any{
			"subscription":          domain.SubscriptionFree,
			"plan_id":               "",
			"current_period_end":    gorm.Expr("now()"),
			"billing_period_end":    nil,
			"cancel_at_period_end":  false,
			"billing_carry_seconds": 0,
			"auto_apply":            false,
		})
	if upd.Error != nil {
		return false, fmt.Errorf("repository: end refunded period for %s: %w", cand.ID, upd.Error)
	}
	if upd.RowsAffected == 0 {
		return false, nil
	}
	return true, syncIndexCaps(tx, matchKeys(cand), freeDailyCap, freeWeeklyCap)
}

// resolveKeyTx is resolveKey inside a transaction (product id or profile id).
func (r *CandidateRepository) resolveKeyTx(tx *gorm.DB, key string) (*domain.CandidateProfile, error) {
	key = strings.TrimSpace(key)
	var c domain.CandidateProfile
	err := tx.Where("id = ?", key).First(&c).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		err = tx.Where("profile_id = ? AND profile_id <> ''", key).Order("created_at").First(&c).Error
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrCandidateNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("repository: resolve candidate %s: %w", key, err)
	}
	return &c, nil
}

// lockCandidate claims the candidate's optimistic guard for the
// transaction, serialising billing changes for that candidate without a
// row lock.
func lockCandidate(tx *gorm.DB, id string) error {
	if err := dataguard.Claim(tx, "candidate_billing:"+id); err != nil {
		return fmt.Errorf("repository: claim candidate %s: %w", id, err)
	}
	return nil
}
