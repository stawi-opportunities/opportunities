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
	applied := false
	err = r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		// Serialise with ApplyFullRefund on the candidate row, so the refund
		// receipt check below sees a refund committed before this change.
		if err := lockCandidate(tx, cand.ID); err != nil {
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
		if ch.Kind == billing.ChangePaid || ch.Kind == billing.ChangePastDue {
			refunded, err := receiptExists(tx, billing.RefundReceiptKey(ch.SubscriptionID))
			if err != nil {
				return err
			}
			if refunded {
				return nil // a refunded subscription is never re-granted
			}
		}
		var err error
		applied, err = applyChange(tx, cand, ch)
		return err
	})
	if err != nil {
		return false, err
	}
	return applied, nil
}

func applyChange(tx *gorm.DB, cand *domain.CandidateProfile, ch billing.SubscriptionChange) (bool, error) {
	switch ch.Kind {
	case billing.ChangePaid:
		return applyPaid(tx, cand, ch)
	case billing.ChangePastDue:
		res := tx.Model(&domain.CandidateProfile{}).
			Where("id = ? AND billing_subscription_id = ? AND subscription IN ?",
				cand.ID, ch.SubscriptionID, billing.EntitledTiers()).
			Updates(map[string]any{"subscription": domain.SubscriptionPastDue})
		if res.Error != nil {
			return false, fmt.Errorf("repository: mark past due %s: %w", cand.ID, res.Error)
		}
		return res.RowsAffected > 0, nil
	case billing.ChangeCancelled:
		return applyCancelled(tx, cand, ch)
	default:
		return false, fmt.Errorf("repository: unknown subscription change %q", ch.Kind)
	}
}

// applyPaid sets the candidate paid on the billing subscription up to
// ch.PeriodEnd. The period end only moves forward (an older event replayed
// late never shortens it); a pass with a later end keeps its end.
func applyPaid(tx *gorm.DB, cand *domain.CandidateProfile, ch billing.SubscriptionChange) (bool, error) {
	if ch.PeriodEnd.IsZero() {
		return false, errors.New("repository: paid subscription change without period end")
	}
	end := ch.PeriodEnd.UTC()
	plan := strings.TrimSpace(ch.PlanCode)
	if plan == "" {
		plan = cand.PlanID
	}
	updates := map[string]any{
		"subscription":            domain.SubscriptionPaid,
		"billing_subscription_id": ch.SubscriptionID,
		"current_period_end": gorm.Expr(
			"CASE WHEN billing_subscription_id = ? THEN GREATEST(COALESCE(current_period_end, ?::timestamptz), ?::timestamptz) "+
				"ELSE GREATEST(COALESCE(current_period_end, ?::timestamptz), ?::timestamptz) END",
			ch.SubscriptionID, end, end, end, end),
		"cancel_at_period_end": ch.CancelAtPeriodEnd,
		"auto_apply":           false,
	}
	if plan != "" {
		updates["plan_id"] = plan
	}
	res := tx.Model(&domain.CandidateProfile{}).Where("id = ?", cand.ID).Updates(updates)
	if res.Error != nil {
		return false, fmt.Errorf("repository: mirror paid subscription for %s: %w", cand.ID, res.Error)
	}
	if res.RowsAffected == 0 {
		return false, nil
	}
	daily, weekly := planCaps(plan)
	if err := syncIndexCaps(tx, matchKeys(cand), daily, weekly); err != nil {
		return false, err
	}
	return true, nil
}

// applyCancelled records that the subscription will not renew. When the
// period is already over (Ended) the row leaves the paid plan now, the
// way the period-end sweep ends a cancelled pass.
func applyCancelled(tx *gorm.DB, cand *domain.CandidateProfile, ch billing.SubscriptionChange) (bool, error) {
	q := tx.Model(&domain.CandidateProfile{}).Where("id = ? AND billing_subscription_id = ?", cand.ID, ch.SubscriptionID)
	if !ch.Ended {
		updates := map[string]any{"cancel_at_period_end": true}
		res := q.Updates(updates)
		if res.Error != nil {
			return false, fmt.Errorf("repository: mirror cancelled subscription for %s: %w", cand.ID, res.Error)
		}
		return res.RowsAffected > 0, nil
	}
	res := q.Where("subscription IN ?", billing.EntitledTiers()).Updates(map[string]any{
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

// ListBillingSubscribers implements billing.SubscriptionMirror.
func (r *CandidateRepository) ListBillingSubscribers(ctx context.Context, limit int) ([]billing.BillingSubscriber, error) {
	if limit <= 0 {
		limit = 100
	}
	var out []billing.BillingSubscriber
	err := r.db(ctx, true).Model(&domain.CandidateProfile{}).
		Select("id AS candidate_id, COALESCE(profile_id, '') AS profile_id, COALESCE(plan_id, '') AS plan_id, billing_subscription_id").
		Where("billing_subscription_id <> ''").
		Order("billing_synced_at ASC NULLS FIRST, id").
		Limit(limit).
		Scan(&out).Error
	if err != nil {
		return nil, fmt.Errorf("repository: list billing subscribers: %w", err)
	}
	return out, nil
}

// TouchBillingSynced implements billing.SubscriptionMirror.
func (r *CandidateRepository) TouchBillingSynced(ctx context.Context, candidateID string) error {
	if err := r.db(ctx, false).Model(&domain.CandidateProfile{}).Where("id = ?", candidateID).
		UpdateColumn("billing_synced_at", time.Now().UTC()).Error; err != nil {
		return fmt.Errorf("repository: touch billing synced %s: %w", candidateID, err)
	}
	return nil
}

// ApplyFullRefund implements billing.SubscriptionMirror. The checkout's
// refund_applied_at is claimed first; only the claimer changes the
// candidate, so concurrent or repeated sweeps apply a refund once. The
// candidate's paid period ends now only when the refunded payment is what
// they hold (the billing subscription it started, or the pass it granted);
// a refund of an older payment superseded by a later one records only.
func (r *CandidateRepository) ApplyFullRefund(ctx context.Context, promptID string) (billing.RefundOutcome, error) {
	var out billing.RefundOutcome
	err := r.db(ctx, false).Transaction(func(tx *gorm.DB) error {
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
		out.BillingSubscriptionID = row.BillingSubscriptionID

		cand, err := r.resolveKeyTx(tx, row.CandidateID)
		if err != nil {
			if errors.Is(err, ErrCandidateNotFound) {
				return nil // the marker records the refund; nothing to end
			}
			return err
		}
		out.CandidateID = cand.ID
		if err := lockCandidate(tx, cand.ID); err != nil {
			return err
		}

		holds := false
		if row.BillingSubscriptionID != "" {
			holds = cand.BillingSubscriptionID == row.BillingSubscriptionID
			// Block every later grant of the refunded subscription
			// (lifecycle replays, the GetSubscription sync).
			if _, err := insertReceipt(tx, billing.Receipt{
				Key: billing.RefundReceiptKey(row.BillingSubscriptionID), Event: "refund",
				SubscriptionID: row.BillingSubscriptionID, InvoiceID: row.BillingInvoiceID, CandidateID: cand.ID,
			}); err != nil {
				return err
			}
		} else {
			holds = cand.SubscriptionID == row.PromptID || (row.SubscriptionID != "" && cand.SubscriptionID == row.SubscriptionID)
		}
		if !holds {
			return nil
		}
		upd := tx.Model(&domain.CandidateProfile{}).Where("id = ? AND subscription IN ?", cand.ID, billing.EntitledTiers()).
			Updates(map[string]any{
				"subscription":         domain.SubscriptionFree,
				"plan_id":              "",
				"current_period_end":   gorm.Expr("now()"),
				"cancel_at_period_end": false,
				"auto_apply":           false,
			})
		if upd.Error != nil {
			return fmt.Errorf("repository: end refunded period for %s: %w", cand.ID, upd.Error)
		}
		if upd.RowsAffected == 0 {
			return nil
		}
		out.EndedAccess = true
		return syncIndexCaps(tx, matchKeys(cand), freeDailyCap, freeWeeklyCap)
	})
	if err != nil {
		return billing.RefundOutcome{}, err
	}
	return out, nil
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

// lockCandidate takes the candidate row lock for the transaction.
func lockCandidate(tx *gorm.DB, id string) error {
	if err := tx.Exec(`SELECT 1 FROM candidate_profiles WHERE id = ? FOR UPDATE`, id).Error; err != nil {
		return fmt.Errorf("repository: lock candidate %s: %w", id, err)
	}
	return nil
}
