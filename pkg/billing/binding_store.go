package billing

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
)

// BindingStore persists PlanBinding rows (billing_plan_bindings).
type BindingStore struct {
	db func(ctx context.Context, readOnly bool) *gorm.DB
}

// NewBindingStore builds a BindingStore over a Frame pool's DB function.
func NewBindingStore(db func(ctx context.Context, readOnly bool) *gorm.DB) *BindingStore {
	return &BindingStore{db: db}
}

var _ PlanBindings = (*BindingStore)(nil)

// CurrentBindings returns the bindings of the catalog version on sale.
func (s *BindingStore) CurrentBindings(ctx context.Context) ([]PlanBinding, error) {
	var out []PlanBinding
	if err := s.db(ctx, false).Where("current").Order("plan_code").Find(&out).Error; err != nil {
		return nil, fmt.Errorf("billing: current plan bindings: %w", err)
	}
	return out, nil
}

// ReplaceCurrent makes bindings the current ones, keeping older rows (not
// current) so existing subscribers' billing plan ids still resolve.
func (s *BindingStore) ReplaceCurrent(ctx context.Context, bindings []PlanBinding) error {
	return s.db(ctx, false).Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&PlanBinding{}).Where("current").Update("current", false).Error; err != nil {
			return fmt.Errorf("billing: retire plan bindings: %w", err)
		}
		for i := range bindings {
			b := bindings[i]
			b.Current = true
			if err := tx.Save(&b).Error; err != nil {
				return fmt.Errorf("billing: save plan binding %s: %w", b.PlanCode, err)
			}
		}
		return nil
	})
}

// BindingFor returns the current binding of a seeker plan, or
// ErrPlanNotBound.
func (s *BindingStore) BindingFor(ctx context.Context, planCode string) (PlanBinding, error) {
	var b PlanBinding
	err := s.db(ctx, true).Where("current AND plan_code = ?", planCode).Order("created_at DESC").First(&b).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return PlanBinding{}, fmt.Errorf("%w: %s", ErrPlanNotBound, planCode)
	}
	if err != nil {
		return PlanBinding{}, fmt.Errorf("billing: plan binding %s: %w", planCode, err)
	}
	return b, nil
}

// PlanCodeFor maps a billing plan id (any catalog version) back to the
// seeker plan code; "" when unknown.
func (s *BindingStore) PlanCodeFor(ctx context.Context, billingPlanID string) (string, error) {
	if billingPlanID == "" {
		return "", nil
	}
	var b PlanBinding
	err := s.db(ctx, true).Where("billing_plan_id = ?", billingPlanID).First(&b).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("billing: plan code for %s: %w", billingPlanID, err)
	}
	return b.PlanCode, nil
}
