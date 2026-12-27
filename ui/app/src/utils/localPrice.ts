import { useEffect, useState } from 'react';
import { fetchBillingPlans, type BillingPlan, type BillingPlansResponse } from '@/api/billing';
import { authRuntime } from '@/auth/runtime';
import { isSessionPresent } from '@/auth/session';
import { getConfig } from '@/utils/config';
import { aboutNote, atTodaysRate, formatMoney } from '@/utils/money';
import { paymentMethodsSentence } from '@/utils/paymentMethods';
import { ATS_REPORT_USD_CENTS, planById, type PlanId } from '@/utils/plans';

// GET /billing/plans prices every seeker product for the visitor's country
// (price: the local default; prices: then card in USD where offered).
// Everything that shows a seeker price reads it from here, so the page says
// what checkout charges; the static US$ catalog (utils/plans.ts) is only the
// fallback until the API answers, or when it cannot be reached.

/** A seeker product with a price: a plan or the CV ATS report. */
export type PricedProduct = PlanId | 'ats_report';

export interface ProductPrice {
  /** What the visitor is charged by default: "KES 1,433", "US$11". */
  display: string;
  /**
   * The currency of display, for checkout to charge exactly what is shown
   * (the signed-in visitor's preferred one where offered); "" for the
   * static fallback price (checkout then charges the country default).
   */
  currency: string;
  /** The checkout methods of that price ("mobile_money", "card"). */
  methods: string[];
  /** The price in US cents, the only one kept: a local price is this at the day's rate. */
  usdCents: number;
  /** Roughly the US$ price in the visitor's own currency ("€10"); "" when not shown. */
  about: string;
  /** The rate of a local amount, for checkout to charge exactly it; "" for US dollars. */
  rateId: string;
}

/** Whether the price is a local amount by mobile money (card is always in US dollars). */
export const isLocalPrice = (p: ProductPrice) => p.currency !== '' && p.currency !== 'USD';

/**
 * The line under a price: the US$ price of a local amount, or roughly what a
 * card price is in the visitor's own currency; "" in dollar countries and
 * when there is no rate to use. short leaves out that a card is charged in US
 * dollars, where planTerms says it.
 */
export function priceNote(p: ProductPrice, short = false): string {
  if (isLocalPrice(p)) return atTodaysRate(p.usdCents);
  return short && p.about ? `about ${p.about}` : aboutNote(p.about);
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
  const usdCents = plan && plan.usd_cents > 0 ? plan.usd_cents : staticUsdCents(id);
  const preferred = (plan?.prices ?? []).find((p) => p.preferred);
  let price = preferred ?? plan?.price;
  // A local amount without a rate is an API from before day rates: its fixed
  // price renews by itself, which no page says any more. Card in US dollars.
  if (price?.currency && price.currency !== 'USD' && !price.rate_id) {
    price = { amount_minor: usdCents, currency: 'USD', display: '', methods: ['card'] };
  }
  if (!plan || !price || !price.currency || !(price.amount_minor > 0)) {
    return {
      display: formatMoney(staticUsdCents(id), 'USD'),
      currency: '',
      methods: getConfig().paymentMethods,
      usdCents: staticUsdCents(id),
      about: '',
      rateId: '',
    };
  }
  return {
    display: priceText(price),
    currency: price.currency,
    methods: price.methods?.length ? price.methods : getConfig().paymentMethods,
    usdCents,
    about: plan.about ?? '',
    rateId: price.rate_id ?? '',
  };
}

/**
 * The card-in-USD price ("US$11") offered beside a local default (KES by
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

/**
 * How a plan is paid at this price, beside the button that buys it. Mobile
 * money pays one month at a time; only a card renews by itself.
 */
export function planTerms(p: ProductPrice, cardUsd: string | null): string {
  if (!isLocalPrice(p)) {
    return `Renews every month until you cancel. ${paymentMethodsSentence(p.methods)}${p.about ? ' Card is charged in US dollars.' : ''}`;
  }
  return (
    `${paymentMethodsSentence(p.methods)} You pay one month at a time and nothing renews by itself: ` +
    `each month is ${formatMoney(p.usdCents, 'USD')} at that day's rate, shown before you pay.` +
    (cardUsd ? ' By card, in US dollars, the plan renews every month until you cancel.' : '')
  );
}

const plansPromises = new Map<boolean, Promise<BillingPlansResponse | null>>();
/** The pages showing a price, told when it is read again. */
const listeners = new Set<() => void>();

declare global {
  interface Window {
    /** The answer the pricing pages' own script asked for (layouts/partials/local-prices.html). */
    stawiPlans?: Promise<BillingPlansResponse | null>;
  }
}

/** The answer already on screen on a pricing page, once: checkout charges what it shows. */
function takePagePlans(): Promise<BillingPlansResponse> | null {
  const p = typeof window === 'undefined' ? undefined : window.stawiPlans;
  if (!p) return null;
  delete window.stawiPlans;
  return p.then((res) => res ?? fetchBillingPlans(false));
}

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
      .then(() => (authed ? null : takePagePlans()) ?? fetchBillingPlans(authed))
      .catch(() => {
        plansPromises.delete(authed); // read again next time
        return null;
      });
    plansPromises.set(authed, p);
    // The pricing pages' own cards follow what checkout will charge.
    void p.then((res) => {
      if (res) window.dispatchEvent(new CustomEvent('stawi:prices', { detail: res }));
    });
  }
  return p;
}

/** Forget the cached answers and read them again wherever a price is on screen. */
export function resetBillingPlansCache(): void {
  plansPromises.clear();
  listeners.forEach((l) => l());
}

/** The /billing/plans answer; null until it arrives (or when it fails). */
export function useBillingPlans(): BillingPlansResponse | null {
  const [res, setRes] = useState<BillingPlansResponse | null>(null);
  useEffect(() => {
    let live = true;
    const read = () =>
      void loadBillingPlans().then((r) => {
        // A failed second read keeps the prices on screen.
        if (live) setRes((shown) => r ?? shown);
      });
    read();
    listeners.add(read);
    return () => {
      live = false;
      listeners.delete(read);
    };
  }, []);
  return res;
}

/** The visitor's price for a product: the static US$ price until the API answers. */
export function useProductPrice(id: PricedProduct): ProductPrice {
  return productPriceFrom(useBillingPlans(), id);
}
