package billing

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	billingv1 "buf.build/gen/go/antinvestor/billing/protocolbuffers/go/v1"
	commonv1 "buf.build/gen/go/antinvestor/common/protocolbuffers/go/common/v1"
	"connectrpc.com/connect/v2"
	"github.com/pitabwire/util"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// SeekerCatalogID is the logical service-billing catalog the seeker plans
// are published in. Each published version holds one plan per recurring
// seeker plan (external_id = plan code).
const SeekerCatalogID = "stawi-cv-seekers"

// subscriptionFeeMetric is the metric key of a plan's flat monthly fee
// component (FLAT components are rated from their tier's flat fee, not
// from usage).
const subscriptionFeeMetric = "subscription_fee"

// ErrPlanNotBound means no billing plan is published for a seeker plan
// yet: the matching setup Job has not synced the catalog.
var ErrPlanNotBound = errors.New("billing: seeker plan is not published to service-billing (run the matching setup Job)")

// PlanBindings persists the seeker plan to billing plan mapping.
// *BindingStore implements it.
type PlanBindings interface {
	CurrentBindings(ctx context.Context) ([]PlanBinding, error)
	ReplaceCurrent(ctx context.Context, bindings []PlanBinding) error
	BindingFor(ctx context.Context, planCode string) (PlanBinding, error)
	PlanCodeFor(ctx context.Context, billingPlanID string) (string, error)
}

// PlanSpecHash fingerprints what a billing plan sells: when it changes,
// a new catalog version must be published.
func PlanSpecHash(p Plan) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%s|%s|%s",
		p.ID, p.Name, p.USDCents, strings.ToUpper(p.Currency), p.Interval, p.Recurrence)))
	return hex.EncodeToString(sum[:8])
}

// SyncResult reports what SyncCatalog did.
type SyncResult struct {
	CatalogVersionID string
	// Created is true when a new catalog version was published.
	Created bool
}

// SyncCatalog ensures service-billing has a published catalog version with
// one plan per recurring seeker plan (a FLAT monthly fee component priced at
// the plan's monthly price) and that bindings records its ids by plan code.
// Idempotent: when the current bindings already describe plans and their
// version exists, it only (re)publishes that version if needed. A run cut
// short leaves an unpublished, unbound version that is never sold; the next
// run builds a fresh one.
func SyncCatalog(ctx context.Context, admin CatalogAdmin, bindings PlanBindings, plans []Plan, now time.Time) (SyncResult, error) {
	if admin == nil || bindings == nil {
		return SyncResult{}, fmt.Errorf("%w: catalog sync needs the billing client and the binding store", ErrGatewayUnavailable)
	}
	if len(plans) == 0 {
		return SyncResult{}, errors.New("billing: catalog sync: no recurring plans")
	}
	log := util.Log(ctx).WithField("catalog_id", SeekerCatalogID)

	current, err := bindings.CurrentBindings(ctx)
	if err != nil {
		return SyncResult{}, fmt.Errorf("billing: catalog sync: %w", err)
	}
	if versionID, ok := bindingsMatch(current, plans); ok {
		resp, getErr := admin.GetCatalogVersion(ctx, &billingv1.GetCatalogVersionRequest{Id: versionID})
		switch {
		case getErr == nil:
			if resp.GetData().GetPublishedAt() == nil {
				if err := publish(ctx, admin, versionID, now); err != nil {
					return SyncResult{}, err
				}
				log.WithField("catalog_version_id", versionID).Info("billing: catalog version republished")
			}
			return SyncResult{CatalogVersionID: versionID}, nil
		case connect.CodeOf(getErr) == connect.CodeNotFound:
			log.WithField("catalog_version_id", versionID).Warn("billing: bound catalog version is gone; publishing a new one")
		default:
			return SyncResult{}, fmt.Errorf("billing: catalog sync: get version %s: %w", versionID, getErr)
		}
	}

	versionID, created, err := buildVersion(ctx, admin, plans)
	if err != nil {
		return SyncResult{}, err
	}
	if err := publish(ctx, admin, versionID, now); err != nil {
		return SyncResult{}, err
	}
	if err := bindings.ReplaceCurrent(ctx, created); err != nil {
		return SyncResult{}, fmt.Errorf("billing: catalog sync: record bindings: %w", err)
	}
	log.WithField("catalog_version_id", versionID).WithField("plans", len(created)).
		Info("billing: seeker plans published to service-billing")
	return SyncResult{CatalogVersionID: versionID, Created: true}, nil
}

// bindingsMatch reports whether current binds exactly plans, unchanged, in
// one catalog version (returned).
func bindingsMatch(current []PlanBinding, plans []Plan) (string, bool) {
	if len(current) != len(plans) {
		return "", false
	}
	byCode := make(map[string]PlanBinding, len(current))
	for _, b := range current {
		byCode[b.PlanCode] = b
	}
	version := ""
	for _, p := range plans {
		b, ok := byCode[string(p.ID)]
		if !ok || b.SpecHash != PlanSpecHash(p) {
			return "", false
		}
		if version == "" {
			version = b.CatalogVersionID
		}
		if b.CatalogVersionID != version {
			return "", false
		}
	}
	return version, version != ""
}

func buildVersion(ctx context.Context, admin CatalogAdmin, plans []Plan) (string, []PlanBinding, error) {
	hashes := make([]string, 0, len(plans))
	for _, p := range plans {
		hashes = append(hashes, PlanSpecHash(p))
	}
	sort.Strings(hashes)
	cv, err := admin.CreateCatalogVersion(ctx, &billingv1.CreateCatalogVersionRequest{
		CatalogId: SeekerCatalogID,
		Name:      "Stawi CV seeker plans",
		Currency:  "USD",
		Data: structOf(map[string]string{
			"product":     "stawi_cv",
			"spec_hashes": strings.Join(hashes, ","),
		}),
	})
	if err != nil {
		return "", nil, fmt.Errorf("billing: catalog sync: create version: %w", err)
	}
	versionID := cv.GetData().GetId()
	if versionID == "" {
		return "", nil, errors.New("billing: catalog sync: create version returned no id")
	}

	out := make([]PlanBinding, 0, len(plans))
	for _, p := range plans {
		currency := strings.ToUpper(strings.TrimSpace(p.Currency))
		plan, err := admin.CreatePlan(ctx, &billingv1.CreatePlanRequest{
			CatalogVersionId: versionID,
			ExternalId:       string(p.ID),
			Name:             p.Name,
			Description:      p.Description,
			Data: structOf(map[string]string{
				"plan_code":  string(p.ID),
				"interval":   "month",
				"recurrence": string(RecurrenceMonthly),
			}),
		})
		if err != nil {
			return "", nil, fmt.Errorf("billing: catalog sync: create plan %s: %w", p.ID, err)
		}
		planID := plan.GetData().GetId()
		comp, err := admin.CreateComponent(ctx, &billingv1.CreateComponentRequest{
			PlanId:       planID,
			ExternalId:   string(p.ID) + "_monthly_fee",
			Name:         p.Name + " monthly fee",
			MetricKey:    subscriptionFeeMetric,
			PricingModel: billingv1.PricingModel_FLAT,
			UnitName:     "month",
		})
		if err != nil {
			return "", nil, fmt.Errorf("billing: catalog sync: create fee component %s: %w", p.ID, err)
		}
		if _, err := admin.CreateTier(ctx, &billingv1.CreateTierRequest{
			ComponentId: comp.GetData().GetId(),
			SortOrder:   0,
			FlatFee:     usdMoney(currency, p.USDCents),
		}); err != nil {
			return "", nil, fmt.Errorf("billing: catalog sync: create fee tier %s: %w", p.ID, err)
		}
		out = append(out, PlanBinding{
			BillingPlanID:    planID,
			PlanCode:         string(p.ID),
			CatalogID:        SeekerCatalogID,
			CatalogVersionID: versionID,
			SpecHash:         PlanSpecHash(p),
			AmountCents:      int64(p.USDCents),
			Currency:         currency,
			Current:          true,
		})
	}
	return versionID, out, nil
}

func publish(ctx context.Context, admin CatalogAdmin, versionID string, now time.Time) error {
	if _, err := admin.PublishCatalogVersion(ctx, &billingv1.PublishCatalogVersionRequest{
		Id:          versionID,
		EffectiveAt: timestamppb.New(now),
	}); err != nil {
		return fmt.Errorf("billing: catalog sync: publish version %s: %w", versionID, err)
	}
	return nil
}

// usdMoney converts minor units (cents) to a Money amount.
func usdMoney(currency string, cents int) *commonv1.Money {
	return &commonv1.Money{
		CurrencyCode: currency,
		Units:        int64(cents / 100),
		Nanos:        int32(cents%100) * 10_000_000,
	}
}
