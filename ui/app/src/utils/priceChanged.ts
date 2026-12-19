import {
  cardInUsdFrom,
  loadBillingPlans,
  productPriceFrom,
  type PricedProduct,
} from '@/utils/localPrice';
import { formatMoney } from '@/utils/money';

/**
 * The checkout would charge something other than the price on screen. A
 * monthly plan's payment may already be waiting on the buyer's phone.
 */
export class PriceChangedError extends Error {
  constructor(charged: string, shown: string) {
    super(
      `The price is ${charged}, not the ${shown} shown here. ` +
        `To pay ${charged}, approve the request on your phone if there is one, or tap again.`
    );
    this.name = 'PriceChangedError';
  }
}

/** The price each buyer was already told about, so their next tap goes through. */
const told = new Map<string, string>();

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
  throw new PriceChangedError(charged, shown);
}
