import { useEffect, useState } from 'react';
import { fetchBillingPlans, type BillingPlan, type BillingPlansResponse } from '@/api/billing';
import { authRuntime } from '@/auth/runtime';
import { isSessionPresent } from '@/auth/session';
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
  /**
   * The currency of display, for checkout to charge exactly what is shown
   * (the signed-in visitor's preferred one where offered); "" for the
   * static fallback price (checkout then charges the country default).
   */
  currency: string;
  /** The checkout methods of that price ("mobile_money", "card"). */
  methods: string[];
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
  const preferred = (plan?.prices ?? []).find((p) => p.preferred);
  const price = preferred ?? plan?.price;
  if (!plan || !price || !price.currency || !(price.amount_minor > 0)) {
    return {
      display: formatMoney(staticUsdCents(id), 'USD'),
      currency: '',
      methods: getConfig().paymentMethods,
    };
  }
  return {
    display: priceText(price),
    currency: price.currency,
    methods: price.methods?.length ? price.methods : getConfig().paymentMethods,
  };
}

/**
 * The card-in-USD price ("US$10") offered beside a local default (KES by
 * mobile money) from a /billing/plans answer; null when the default is
 * already USD, or no USD price is offered.
 */
export function cardInUsdFrom(res: BillingPlansResponse | null, id: PricedProduct): string | null {
  const plan: BillingPlan | undefined =
    id === 'ats_report' ? res?.ats_report : res?.plans?.find((p) => p.id === id);
  const def = productPriceFrom(res, id);
  if (!plan || !def.currency || def.currency === 'USD') return null;
  const usd = (plan.prices ?? []).find((p) => p.currency === 'USD' && p.amount_minor > 0);
  return usd ? priceText(usd) : null;
}

const plansPromises = new Map<boolean, Promise<BillingPlansResponse | null>>();

function signedIn(): boolean {
  try {
    return isSessionPresent(authRuntime().getState());
  } catch {
    return false;
  }
}

/**
 * GET /billing/plans once per page load (once signed out, once signed in:
 * a signed-in visitor's default is their preferred currency); null when it
 * fails.
 */
export function loadBillingPlans(): Promise<BillingPlansResponse | null> {
  const authed = signedIn();
  let p = plansPromises.get(authed);
  if (!p) {
    p = Promise.resolve()
      .then(() => fetchBillingPlans(authed))
      .catch(() => null);
    plansPromises.set(authed, p);
  }
  return p;
}

/** Forget the cached answers (after the preferred currency changes; tests). */
export function resetBillingPlansCache(): void {
  plansPromises.clear();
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
