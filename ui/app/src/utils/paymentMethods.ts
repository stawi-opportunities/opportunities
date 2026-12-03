import { getConfig } from '@/utils/config';

// How the pages name the ways to pay, from the methods checkout offers
// (ui/data/plans.json paymentMethods → site-params). Never hard-code
// "card or mobile money": say only what the checkout page will show.

const LABELS: Record<string, string> = {
  card: 'card',
  mobile_money: 'mobile money',
  mpesa: 'mobile money',
  mtn_momo: 'mobile money',
  airtel_money: 'mobile money',
  pawapay: 'mobile money',
};

/** "Pay by card." / "Pay by card or mobile money." for the given method keys. */
export function paymentMethodsSentence(methods: string[] = getConfig().paymentMethods): string {
  const names: string[] = [];
  for (const key of methods) {
    const label = LABELS[key.trim().toLowerCase()];
    if (label && !names.includes(label)) names.push(label);
  }
  // Only unrecognised keys (or none): checkout always offers card today.
  if (names.length === 0) names.push('card');
  const list =
    names.length === 1
      ? names[0]
      : `${names.slice(0, -1).join(', ')} or ${names[names.length - 1]}`;
  return `Pay by ${list}.`;
}
