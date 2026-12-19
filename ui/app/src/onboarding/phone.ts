import parse, { type CountryCode } from 'libphonenumber-js/max';

export interface ReadPhone {
  /** "+254712345678": what is sent. */
  e164: string;
  /** "+254 712 345678": what is shown. */
  display: string;
  /** Country the number is from (ISO-2), '' for one that belongs to none. */
  country: string;
  /** A mobile, or a number that may be one (North America does not tell). */
  mobile: boolean;
}

const MOBILE = new Set(['MOBILE', 'FIXED_LINE_OR_MOBILE']);

/**
 * Reads a phone number as the server does (pkg/phonenumber Normalize): one
 * with "+" or "00" says its country; bare digits are a mobile of
 * `phoneCountry`, else an international number without its plus, else any
 * other number of that country. null when it is none of these.
 */
export function readPhone(raw: string, phoneCountry: string): ReadPhone | null {
  const text = raw.trim().replace(/^\(\s*\+/, '+'); // "(+254) 712 …"
  const digits = text.replace(/\D/g, '');
  const abroad = (d: string) => parse(`+${d}`);
  const found = (n: ReturnType<typeof parse>): ReadPhone | null =>
    n
      ? {
          e164: n.number,
          display: n.formatInternational(),
          country: n.country ?? '',
          mobile: MOBILE.has(n.getType() ?? ''),
        }
      : null;

  if (text.startsWith('+') || digits.startsWith('00')) {
    const n = abroad(text.startsWith('+') ? digits : digits.slice(2));
    return n?.isPossible() ? found(n) : null;
  }
  if (!phoneCountry) return null;
  const parsed = parse(digits, phoneCountry as CountryCode);
  const local = parsed?.isValid() && parsed.country === phoneCountry ? parsed : undefined;
  if (local && MOBILE.has(local.getType() ?? '')) return found(local);
  // Brackets hold an area code: such a number is never international.
  if (!digits.startsWith('0') && !text.includes('(')) {
    const n = abroad(digits);
    if (n?.isValid()) return found(n);
  }
  return found(local);
}
