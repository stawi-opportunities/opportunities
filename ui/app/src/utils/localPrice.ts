import { useEffect, useState } from 'react';
import { fetchBillingPlans, type BillingPlan, type BillingPlansResponse } from '@/api/billing';
import { getConfig } from '@/utils/config';
import { formatMoney } from '@/utils/money';
import { ATS_REPORT_USD_CENTS, planById, type PlanId } from '@/utils/plans';

// GET /billing/plans prices every seeker product for the visitor's country
// (price: the local default; prices: then card in USD where offered).
// Everything that shows a seeker price reads it from here, so the page says
// what checkout charges; the static US$ catalog (utils/plans.ts) is only the
// fallback until the API answers, or when it cannot be reached.

/** A seeker product with a price: a plan or the CV ATS report. */
export type PricedProduct = PlanId | 'ats_report';

export interface ProductPrice {
  /** What the visitor is charged by default: "KES 1,300", "US$10". */
  display: string;
  /** The checkout methods of that price ("mobile_money", "card"). */
  methods: string[];
  /** "US$10" where the visitor may pay by card in USD instead; else "". */
  usdCard: string;
}

function staticUsdCents(id: PricedProduct): number {
  return id === 'ats_report' ? ATS_REPORT_USD_CENTS : planById(id).price * 100;
}

const priceText = (p: { display?: string; amount_minor: number; currency: string }) =>
  p.display || formatMoney(p.amount_minor, p.currency);

/** A product's price from a /billing/plans answer; the static US$ price without one. */
export function productPriceFrom(
  res: BillingPlansResponse | null,
  id: PricedProduct
): ProductPrice {
  const plan: BillingPlan | undefined =
    id === 'ats_report' ? res?.ats_report : res?.plans?.find((p) => p.id === id);
  const price = plan?.price;
  if (!price || !price.currency || !(price.amount_minor > 0)) {
    return {
      display: formatMoney(staticUsdCents(id), 'USD'),
      methods: getConfig().paymentMethods,
      usdCard: '',
    };
  }
  const usd =
    price.currency !== 'USD' ? (plan.prices ?? []).find((p) => p.currency === 'USD') : undefined;
  return {
    display: priceText(price),
    methods: price.methods?.length ? price.methods : getConfig().paymentMethods,
    usdCard: usd ? priceText(usd) : '',
  };
}

let plansPromise: Promise<BillingPlansResponse | null> | null = null;

/** GET /billing/plans once per page load; null when it fails. */
export function loadBillingPlans(): Promise<BillingPlansResponse | null> {
  plansPromise ??= Promise.resolve()
    .then(() => fetchBillingPlans())
    .catch(() => null);
  return plansPromise;
}

/** Test hook: forget the cached answer. */
export function resetBillingPlansCache(): void {
  plansPromise = null;
}

/** The /billing/plans answer; null until it arrives (or when it fails). */
export function useBillingPlans(): BillingPlansResponse | null {
  const [res, setRes] = useState<BillingPlansResponse | null>(null);
  useEffect(() => {
    let live = true;
    void loadBillingPlans().then((r) => {
      if (live) setRes(r);
    });
    return () => {
      live = false;
    };
  }, []);
  return res;
}

/** The visitor's price for a product: the static US$ price until the API answers. */
export function useProductPrice(id: PricedProduct): ProductPrice {
  return productPriceFrom(useBillingPlans(), id);
}
