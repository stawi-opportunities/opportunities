import {
  cardInUsdFrom,
  loadBillingPlans,
  productPriceFrom,
  resetBillingPlansCache,
  type PricedProduct,
} from '@/utils/localPrice';
import { formatMoney } from '@/utils/money';

/**
 * The checkout would charge something other than the price on screen. A
 * monthly plan's payment may already be waiting on the buyer's phone, unless
 * the server started nothing (price_changed).
 */
export class PriceChangedError extends Error {
  constructor(charged: string, shown: string, started: boolean) {
    super(
      (shown === charged
        ? `The price is now ${charged}. `
        : `The price is ${charged}, not the ${shown} shown here. `) +
        (started
          ? `To pay ${charged}, approve the request on your phone if there is one, or tap again.`
          : `You have not been charged. To pay ${charged}, tap again.`)
    );
    this.name = 'PriceChangedError';
  }
}

/** The price each buyer was already told about, so their next tap goes through. */
const told = new Map<string, string>();

/**
 * What a checkout sends to be charged exactly the price on screen: its
 * currency and, for a local amount, the rate it was worked out at. A tap on
 * "pay by card" (requested "USD") has no rate.
 */
export async function shownCharge(
  product: PricedProduct,
  requested?: string
): Promise<{ currency?: string; rate_id?: string }> {
  if (requested === 'USD') return { currency: 'USD' };
  const p = productPriceFrom(await loadBillingPlans(), product);
  const currency = requested || (p.rateId ? p.currency : '');
  return {
    ...(currency ? { currency } : {}),
    ...(p.rateId && currency === p.currency ? { rate_id: p.rateId } : {}),
  };
}

/**
 * Runs a checkout started for the price on screen. When the server answers
 * that this local amount is no longer honoured (price_changed: the page was
 * open for more than a day), nothing has started: the new price is read, every
 * price on the page shows it, and the buyer is told; their next tap pays it.
 */
export async function atShownPrice<T>(product: PricedProduct, start: () => Promise<T>): Promise<T> {
  const before = productPriceFrom(await loadBillingPlans(), product).display;
  try {
    return await start();
  } catch (e) {
    const msg = e instanceof Error ? e.message : String(e);
    if (!/price_changed/i.test(msg)) throw e;
    resetBillingPlansCache();
    const fresh = await loadBillingPlans();
    const answered = /the price is now ((?:US\$|[A-Z]{3} )[\d,.]*\d)/.exec(msg)?.[1];
    const now = answered ?? productPriceFrom(fresh, product).display;
    told.set(product, now);
    throw new PriceChangedError(now, before, false);
  }
}

/**
 * Refuses a started checkout whose amount is not the one the pages show,
 * e.g. while the site and the API are on different releases. The buyer is
 * told the real price; tapping again pays it. A checkout answer without an
 * amount is let through: the pay page shows it.
 */
export async function assertShownPrice(
  product: PricedProduct,
  res: { amount_minor?: number; currency?: string },
  requested?: string
): Promise<void> {
  const currency = (res.currency ?? '').trim().toUpperCase();
  if (!currency || !res.amount_minor || res.amount_minor <= 0) return;
  const plans = await loadBillingPlans();
  const cardUsd = requested === 'USD' ? cardInUsdFrom(plans, product) : null;
  const shown = cardUsd ?? productPriceFrom(plans, product).display;
  const charged = formatMoney(res.amount_minor, currency);
  if (shown === charged || told.get(product) === charged) return;
  told.set(product, charged);
  throw new PriceChangedError(charged, shown, true);
}
