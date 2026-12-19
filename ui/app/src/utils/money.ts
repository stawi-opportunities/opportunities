/**
 * Hundredths of a currency unit as people read them, matching the server's
 * billing.FormatPrice: "US$11", "US$2.50", "KES 1,433", "UGX 47,770".
 */
export function formatMoney(minor: number, currency: string): string {
  const code = currency.trim().toUpperCase() || 'USD';
  const cents = Math.round(minor);
  const digits = cents % 100 === 0 ? 0 : 2;
  const amount = (cents / 100).toLocaleString('en-US', {
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  });
  return code === 'USD' ? `US$${amount}` : `${code} ${amount}`;
}

/**
 * Roughly what US cents are in another currency ("€10", "KES 1,430"), as the
 * server words it (fx.Table.About): about three digits, two under ten. For a
 * price charged in US dollars; never the amount of a charge.
 */
export function aboutMoney(usdCents: number, rate: { currency: string; micros: number }): string {
  const units = (usdCents * rate.micros) / 1e8;
  if (!(units > 0)) return '';
  const to = units < 1 ? 100 : units < 9.95 ? 10 : 0;
  const rounded = to ? Math.round(units * to) / to : Number(Math.round(units).toPrecision(3));
  return new Intl.NumberFormat('en', {
    style: 'currency',
    currency: rate.currency,
    minimumFractionDigits: 0,
    maximumFractionDigits: 2,
  })
    .format(rounded)
    .replace(/\u00a0/g, ' ');
}

/** Under a card price: "about €10. Card is charged in US dollars." ("" without an amount). */
export function aboutNote(about: string | undefined): string {
  return about ? `about ${about}. Card is charged in US dollars.` : '';
}

/** Under a local price: "US$11 at today's rate". */
export function atTodaysRate(usdCents: number): string {
  return `${formatMoney(usdCents, 'USD')} at today's rate`;
}
