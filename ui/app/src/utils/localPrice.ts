import { useEffect, useState } from 'react';
import { fetchBillingPlans, type BillingPrice, type BillingPlansResponse } from '@/api/billing';
import { planById, type PlanId } from '@/utils/plans';

// The server prices each plan for the visitor's country (GET /billing/plans:
// price = the local default, prices = local then USD card). Everything that
// shows a price reads it from here so what the page says is what checkout
// charges; the static US$ catalog in utils/plans.ts is only the fallback
// while the API answers (or when it cannot be reached).

let plansPromise: Promise<BillingPlansResponse | null> | null = null;

/** Fetches /billing/plans once per page load (null when it fails). */
export function loadBillingPlans(): Promise<BillingPlansResponse | null> {
  if (!plansPromise) {
    // Never throws: a missing or failing API leaves the static prices.
    plansPromise = Promise.resolve()
      .then(() => fetchBillingPlans())
      .then((r) => r ?? null)
      .catch(() => null);
  }
  return plansPromise;
}

/** Test hook: forget the cached response. */
export function resetBillingPlansCache(): void {
  plansPromise = null;
}

/**
 * Formats a price: "KES 1,300", "$10", "ZAR 190". Whole amounts show no
 * decimals (KES, UGX and the other prices are whole units).
 */
export function formatPrice(p: Pick<BillingPrice, 'amount' | 'currency'>): string {
  const value = Number.parseFloat(p.amount);
  if (!Number.isFinite(value)) return '';
  const whole = Number.isInteger(value);
  const digits = whole ? 0 : 2;
  if (p.currency === 'USD') {
    return `$${value.toLocaleString('en', { minimumFractionDigits: digits, maximumFractionDigits: digits })}`;
  }
  return `${p.currency} ${value.toLocaleString('en', { minimumFractionDigits: digits, maximumFractionDigits: digits })}`;
}

export interface PlanPrice {
  /** What this visitor is charged by default, formatted. */
  label: string;
  /** The USD card option where the default is a local currency (KE, GH, UG…). */
  usdCard: BillingPrice | null;
  /** True once the server's price is known (not the static fallback). */
  fromServer: boolean;
}

function fallback(plan: PlanId | string): PlanPrice {
  const info = planById(plan as PlanId);
  return { label: `$${info.price}`, usdCard: null, fromServer: false };
}

/** Derives a plan's price from a /billing/plans response. */
export function planPriceFrom(res: BillingPlansResponse | null, plan: PlanId | string): PlanPrice {
  const p = res?.plans.find((x) => x.id === plan);
  if (!p || !p.price) return fallback(plan);
  const usdCard =
    p.price.currency !== 'USD'
      ? ((p.prices ?? []).find((x) => x.currency === 'USD' && x.card_only) ?? null)
      : null;
  return { label: formatPrice(p.price), usdCard, fromServer: true };
}

/** The visitor's price for a plan; the static US$ price until the API answers. */
export function usePlanPrice(plan: PlanId | string | null | undefined): PlanPrice {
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
  return planPriceFrom(res, plan ?? 'starter');
}
