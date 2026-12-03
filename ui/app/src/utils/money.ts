/**
 * Hundredths of a currency unit as people read them, matching the server's
 * billing.FormatPrice: "US$10", "US$2.50", "KES 1,300", "UGX 37,000".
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
