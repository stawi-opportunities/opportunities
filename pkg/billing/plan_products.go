package billing

import (
	"fmt"
	"slices"
	"strings"
)

// PlanProduct names the payment provider that charges a monthly plan and
// the provider's product for it.
type PlanProduct struct {
	Provider  string
	ProductID string
}

// PlanProducts maps "plan:CURRENCY" to the provider product charging it.
// The ids differ per environment, so they come from configuration
// (BILLING_PLAN_PRODUCTS) and are never in code or in the price list.
type PlanProducts map[string]PlanProduct

func planProductKey(plan PlanID, currency string) string {
	return string(plan) + ":" + normCurrency(currency)
}

// For is the product charging plan in currency, if one is configured.
// Without one, billing collects the plan itself.
func (p PlanProducts) For(plan PlanID, currency string) (PlanProduct, bool) {
	product, ok := p[planProductKey(plan, currency)]
	return product, ok
}

// ParsePlanProducts reads "starter:USD=dodo/pdt_1,managed:USD=dodo/pdt_2".
// Empty is no products. An unknown plan or currency is refused: a typo
// would otherwise publish a plan no card can pay for.
func ParsePlanProducts(raw string) (PlanProducts, error) {
	out := PlanProducts{}
	for entry := range strings.SplitSeq(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		key, value, ok := strings.Cut(entry, "=")
		code, currency, okKey := strings.Cut(key, ":")
		provider, productID, okValue := strings.Cut(value, "/")
		provider, productID = strings.ToLower(strings.TrimSpace(provider)), strings.TrimSpace(productID)
		if !ok || !okKey || !okValue || provider == "" || productID == "" {
			return nil, fmt.Errorf("billing: plan product %q: want plan:CURRENCY=provider/product", entry)
		}
		plan, known := PlanByID(PlanID(strings.ToLower(strings.TrimSpace(code))))
		if !known || !plan.Recurring() {
			return nil, fmt.Errorf("billing: plan product %q: unknown monthly plan", entry)
		}
		if normCurrency(currency) != CurrencyUSD || strings.TrimSpace(currency) == "" {
			return nil, fmt.Errorf("billing: plan product %q: plans are published in USD, not %q", entry, strings.TrimSpace(currency))
		}
		k := planProductKey(plan.ID, currency)
		if _, dup := out[k]; dup {
			return nil, fmt.Errorf("billing: plan product %s is listed twice", k)
		}
		out[k] = PlanProduct{Provider: provider, ProductID: productID}
	}
	return out, nil
}

// RequireCard reports the plans sold in USD, which only a card pays, that
// no product can charge. Publishing them would offer a subscription nobody
// can pay for.
func (p PlanProducts) RequireCard(plans []Plan) error {
	var missing []string
	for _, plan := range plans {
		if !slices.Contains(MethodsFor(CurrencyUSD), methodCard) || !plan.Recurring() {
			continue
		}
		if _, ok := p.For(plan.ID, CurrencyUSD); !ok {
			missing = append(missing, planProductKey(plan.ID, CurrencyUSD))
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("billing: no card product for %s", strings.Join(missing, ", "))
	}
	return nil
}
