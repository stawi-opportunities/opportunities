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

// SeekerCatalogID is the logical service-billing catalog the USD seeker
// plans are published in. Each currency has its own catalog (CatalogIDFor):
// a billing catalog version has one currency, and a subscription renews in
// the currency of the catalog version it started on. Each published version
// holds one plan per recurring seeker plan priced in that currency
// (external_id = plan code).
const SeekerCatalogID = "stawi-cv-seekers"

// CatalogIDFor is the billing catalog of the seeker plans in currency:
// SeekerCatalogID for USD (the catalog published before local prices),
// "stawi-cv-seekers-kes" for KES.
func CatalogIDFor(currency string) string {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == "" || currency == CurrencyUSD {
		return SeekerCatalogID
	}
	return SeekerCatalogID + "-" + strings.ToLower(currency)
}

// subscriptionFeeMetric is the metric key of a plan's flat monthly fee
// component (FLAT components are rated from their tier's flat fee, not
// from usage).
const subscriptionFeeMetric = "subscription_fee"

// ErrPlanNotBound means no billing plan is published for a seeker plan
// yet: the matching setup Job has not synced the catalog.
var ErrPlanNotBound = errors.New("billing: seeker plan is not published to service-billing (run the matching setup Job)")

// PlanBindings persists the seeker plan to billing plan mapping.
// *BindingStore implements it.
// Bindings are per currency: each currency has its own catalog version and
// so its own billing plan ids.
type PlanBindings interface {
	CurrentBindings(ctx context.Context, currency string) ([]PlanBinding, error)
	ReplaceCurrent(ctx context.Context, currency string, bindings []PlanBinding) error
	BindingFor(ctx context.Context, planCode, currency string) (PlanBinding, error)
	PlanCodeFor(ctx context.Context, billingPlanID string) (string, error)
	// BindingOf is the binding of a billing plan id (any catalog version,
	// current or not), or ErrPlanNotBound.
	BindingOf(ctx context.Context, billingPlanID string) (PlanBinding, error)
}

// pricedPlan is a seeker plan priced in one currency, and the provider
// product that charges it there (zero: billing collects it).
type pricedPlan struct {
	Plan
	Price   Price
	Product PlanProduct
}

// specHash is what a binding records: PlanSpecHash, plus the provider
// product when the plan has one.
func (p pricedPlan) specHash() string {
	base := PlanSpecHash(p.Plan, p.Price)
	if p.Product == (PlanProduct{}) {
		return base
	}
	sum := sha256.Sum256([]byte(base + "|" + p.Product.Provider + "|" + p.Product.ProductID))
	return hex.EncodeToString(sum[:8])
}

// pricedIn prices plans in currency, dropping those without a price in it.
func pricedIn(plans []Plan, products PlanProducts, currency string) []pricedPlan {
	out := make([]pricedPlan, 0, len(plans))
	for _, p := range plans {
		if price, ok := PriceInCurrency(p, currency); ok {
			product, _ := products.For(p.ID, currency)
			out = append(out, pricedPlan{Plan: p, Price: price, Product: product})
		}
	}
	return out
}

// PlanSpecHash fingerprints what a billing plan sells (code, name, amount,
// currency, interval): when it changes, a new catalog version of that
// currency must be published. The USD hash is the one published before
// local prices, so existing USD bindings stay current.
func PlanSpecHash(p Plan, price Price) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%s|%s|%s",
		p.ID, p.Name, price.AmountMinor, strings.ToUpper(price.Currency), p.Interval, p.Recurrence)))
	return hex.EncodeToString(sum[:8])
}

// SyncResult reports what SyncCatalog did for one currency.
type SyncResult struct {
	Currency         string
	CatalogVersionID string
	// Created is true when a new catalog version was published.
	Created bool
}

// SyncCatalogs runs SyncCatalog for every charge currency a recurring plan
// is priced in (ChargeCurrencies), so a seeker subscribes, and renews, in
// their own currency. products names the plans a payment provider charges.
func SyncCatalogs(ctx context.Context, admin CatalogAdmin, bindings PlanBindings, plans []Plan, products PlanProducts, now time.Time) ([]SyncResult, error) {
	var out []SyncResult
	for _, currency := range ChargeCurrencies() {
		if len(pricedIn(plans, products, currency)) == 0 {
			continue
		}
		res, err := SyncCatalog(ctx, admin, bindings, currency, plans, products, now)
		if err != nil {
			return out, err
		}
		out = append(out, res)
	}
	return out, nil
}

// SyncCatalog ensures service-billing has a published catalog version of
// currency's catalog (CatalogIDFor) with one plan per recurring seeker plan
// priced in currency (a FLAT monthly fee component at the plan's monthly
// price in that currency) and that bindings records its ids by plan code.
// Idempotent: when the current bindings already describe plans and their
// version exists, it only (re)publishes that version if needed. A run cut
// short leaves an unpublished, unbound version that is never sold; the next
// run builds a fresh one.
func SyncCatalog(ctx context.Context, admin CatalogAdmin, bindings PlanBindings, currency string, plans []Plan, products PlanProducts, now time.Time) (SyncResult, error) {
	if admin == nil || bindings == nil {
		return SyncResult{}, fmt.Errorf("%w: catalog sync needs the billing client and the binding store", ErrGatewayUnavailable)
	}
	currency = strings.ToUpper(strings.TrimSpace(currency))
	priced := pricedIn(plans, products, currency)
	if len(priced) == 0 {
		return SyncResult{}, fmt.Errorf("billing: catalog sync: no recurring plans priced in %q", currency)
	}
	catalogID := CatalogIDFor(currency)
	log := util.Log(ctx).WithField("catalog_id", catalogID).WithField("currency", currency)

	current, err := bindings.CurrentBindings(ctx, currency)
	if err != nil {
		return SyncResult{}, fmt.Errorf("billing: catalog sync: %w", err)
	}
	if versionID, ok := bindingsMatch(current, priced); ok {
		resp, getErr := admin.GetCatalogVersion(ctx, &billingv1.GetCatalogVersionRequest{Id: versionID})
		switch {
		case getErr == nil:
			if resp.GetData().GetPublishedAt() == nil {
				if err := publish(ctx, admin, versionID, now); err != nil {
					return SyncResult{}, err
				}
				log.WithField("catalog_version_id", versionID).Info("billing: catalog version republished")
			}
			return SyncResult{Currency: currency, CatalogVersionID: versionID}, nil
		case connect.CodeOf(getErr) == connect.CodeNotFound:
			log.WithField("catalog_version_id", versionID).Warn("billing: bound catalog version is gone; publishing a new one")
		default:
			return SyncResult{}, fmt.Errorf("billing: catalog sync: get version %s: %w", versionID, getErr)
		}
	}

	versionID, created, err := buildVersion(ctx, admin, catalogID, currency, priced)
	if err != nil {
		return SyncResult{}, err
	}
	if err := publish(ctx, admin, versionID, now); err != nil {
		return SyncResult{}, err
	}
	if err := bindings.ReplaceCurrent(ctx, currency, created); err != nil {
		return SyncResult{}, fmt.Errorf("billing: catalog sync: record bindings: %w", err)
	}
	log.WithField("catalog_version_id", versionID).WithField("plans", len(created)).
		Info("billing: seeker plans published to service-billing")
	return SyncResult{Currency: currency, CatalogVersionID: versionID, Created: true}, nil
}

// bindingsMatch reports whether current binds exactly plans, unchanged, in
// one catalog version (returned).
func bindingsMatch(current []PlanBinding, plans []pricedPlan) (string, bool) {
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
		if !ok || b.SpecHash != p.specHash() {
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

func buildVersion(ctx context.Context, admin CatalogAdmin, catalogID, currency string, plans []pricedPlan) (string, []PlanBinding, error) {
	hashes := make([]string, 0, len(plans))
	for _, p := range plans {
		hashes = append(hashes, p.specHash())
	}
	sort.Strings(hashes)
	cv, err := admin.CreateCatalogVersion(ctx, &billingv1.CreateCatalogVersionRequest{
		CatalogId: catalogID,
		Name:      "Stawi CV seeker plans (" + currency + ")",
		Currency:  currency,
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
		data := map[string]string{
			"plan_code":  string(p.ID),
			"interval":   "month",
			"recurrence": string(RecurrenceMonthly),
		}
		if p.Product != (PlanProduct{}) {
			// Billing hands the plan's charges to this provider product.
			data["paymentProvider"] = p.Product.Provider
			data["providerProductId"] = p.Product.ProductID
		}
		plan, err := admin.CreatePlan(ctx, &billingv1.CreatePlanRequest{
			CatalogVersionId: versionID,
			ExternalId:       string(p.ID),
			Name:             p.Name,
			Description:      p.Description,
			Data:             structOf(data),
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
			// Billing stores tiers with NOT NULL lower_bound and unit_price
			// (its pricing engine dereferences both): the only tier starts at
			// 0 and a FLAT component is priced by its flat fee alone.
			LowerBound: minorMoney(currency, 0),
			UnitPrice:  minorMoney(currency, 0),
			FlatFee:    minorMoney(currency, p.Price.AmountMinor),
		}); err != nil {
			return "", nil, fmt.Errorf("billing: catalog sync: create fee tier %s: %w", p.ID, err)
		}
		out = append(out, PlanBinding{
			BillingPlanID:    planID,
			PlanCode:         string(p.ID),
			CatalogID:        catalogID,
			CatalogVersionID: versionID,
			SpecHash:         p.specHash(),
			AmountCents:      p.Price.AmountMinor,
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

// minorMoney converts ledger units (hundredths) to a Money amount.
func minorMoney(currency string, minor int64) *commonv1.Money {
	return &commonv1.Money{
		CurrencyCode: currency,
		Units:        minor / minorPerMajor,
		Nanos:        int32(minor%minorPerMajor) * 10_000_000, //nolint:gosec // 0..99
	}
}
