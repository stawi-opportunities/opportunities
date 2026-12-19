// Display helpers shared by every listing row and the detail header.
import { daysUntil, isClosed, resolveDeadlineIso } from './deadline';

const regionNames = (() => {
  try {
    return new Intl.DisplayNames(['en'], { type: 'region' });
  } catch {
    return null;
  }
})();

/** "KE" → "Kenya". Unknown or non-ISO values pass through, title-cased. */
export function countryName(code: string | null | undefined): string {
  const c = (code || '').trim();
  if (!c) return '';
  if (/^[A-Za-z]{2}$/.test(c)) {
    try {
      const name = regionNames?.of(c.toUpperCase());
      if (name && name.toUpperCase() !== c.toUpperCase()) return name;
    } catch {
      /* not a region code */
    }
  }
  return c.toLowerCase().replace(/\b\w/g, (m) => m.toUpperCase());
}

/** Labour-market bucket ids older ingest stored as a region (pkg/locale). */
const GEO_BUCKETS = new Set([
  'east_africa',
  'west_africa',
  'southern_africa',
  'north_africa',
  'central_africa',
  'north_america',
  'latin_america',
  'western_europe',
  'northern_europe',
  'southern_europe',
  'eastern_europe',
  'middle_east',
  'south_asia',
  'southeast_asia',
  'east_asia',
  'central_asia',
  'oceania',
  'europe',
  'americas',
  'asia',
  'africa',
  'unknown',
]);

/**
 * A labour-market bucket id ("southern_africa", "east-africa", "americas"):
 * not a place. Only the lower-case ids: a board's own "Southern Africa" or
 * "Europe" is its text.
 */
export function isGeoBucket(value: string): boolean {
  return GEO_BUCKETS.has(value.trim().replace(/-/g, '_'));
}

/**
 * A bare subdivision code ("LA", "GP", "C", "09", "ESYE21"), not a name.
 * Codes are upper-case; a short mixed-case value ("Oyo", "Imo") is a name.
 */
function isSubdivisionCode(value: string): boolean {
  const v = value.trim();
  return /^[A-Z0-9]{1,3}$/.test(v) || (/^[A-Z0-9]{1,8}$/.test(v) && /\d/.test(v));
}

/**
 * Human place: "Nairobi, Kenya". Drops repeated parts ("Nairobi, Nairobi"),
 * expands the country code ("KE" → "Kenya") and never shows the country
 * twice ("Kenya, KE"). Only the country is a country: with a country
 * given, an upper-case two-letter segment that is not it is a subdivision code ("LA"
 * in "Lagos, LA, NG" is Lagos State, not Laos) and is dropped, like any
 * other bare code after the first part and any labour-market bucket.
 * Without a country, a trailing two-letter segment is read as one.
 */
export function placeLabel(
  locationText: string | null | undefined,
  country?: string | null
): string {
  const cc = (country || '').trim();
  const segs = (locationText || '')
    .split(',')
    .map((p) => p.trim())
    .filter(Boolean);
  const parts: string[] = [];
  segs.forEach((p, i) => {
    if (isGeoBucket(p)) return;
    if (/^[A-Za-z]{2}$/.test(p)) {
      if (cc ? p.toUpperCase() === cc.toUpperCase() : i === segs.length - 1) {
        parts.push(countryName(p));
        return;
      }
      if (/^[A-Z]{2}$/.test(p) && (cc || i > 0)) return;
    }
    if (i > 0 && isSubdivisionCode(p)) return;
    parts.push(p);
  });
  const name = countryName(cc);
  if (name) parts.push(name);
  const seen = new Set<string>();
  const out: string[] = [];
  for (const p of parts) {
    const k = p.toLowerCase();
    if (seen.has(k)) continue;
    seen.add(k);
    out.push(p);
  }
  return out.join(', ');
}

export type RowDateTone = 'closed' | 'urgent' | 'normal' | 'posted';

/**
 * The one date a row shows. A real deadline wins ("12 days left",
 * "Closes today", "Closes 29 Dec"); without one, the posting age
 * ("Posted today", "Posted 3 days ago"). Never a made-up deadline.
 */
export function rowDate(
  deadline: string | null | undefined,
  postedAt: string | null | undefined,
  now = Date.now()
): { label: string; tone: RowDateTone } | null {
  const end = resolveDeadlineIso({ deadline });
  if (end) {
    const d = daysUntil(end, now);
    if (d !== null) {
      if (isClosed(end, now)) return { label: 'Closed', tone: 'closed' };
      if (d === 0) return { label: 'Closes today', tone: 'urgent' };
      if (d === 1) return { label: '1 day left', tone: 'urgent' };
      if (d <= 60) return { label: `${d} days left`, tone: d <= 3 ? 'urgent' : 'normal' };
      return { label: `Closes ${shortDate(end, now)}`, tone: 'normal' };
    }
  }
  if (postedAt) {
    const d = daysUntil(postedAt, now);
    if (d !== null) {
      const ago = -d;
      if (ago <= 0) return { label: 'Posted today', tone: 'posted' };
      if (ago === 1) return { label: 'Posted yesterday', tone: 'posted' };
      if (ago < 30) return { label: `Posted ${ago} days ago`, tone: 'posted' };
      return { label: `Posted ${shortDate(postedAt, now)}`, tone: 'posted' };
    }
  }
  return null;
}

/**
 * How long ago a job was posted, whatever its deadline ("Posted today",
 * "Posted 3 days ago"). `added` is for a listing whose source gave no date:
 * the day we first saw it, so "Added", not "Posted".
 */
export function postedAge(
  postedAt: string | null | undefined,
  added = false,
  now = Date.now()
): string {
  const label = rowDate(null, postedAt, now)?.label ?? '';
  return added ? label.replace(/^Posted/, 'Added') : label;
}

const THE = new Set(['AE', 'BS', 'CF', 'DO', 'GB', 'GM', 'KM', 'MV', 'NL', 'PH', 'US']);

/** A country as it reads in a sentence: "the United States", "Kenya". */
export function countryInSentence(code: string): string {
  return `${THE.has(code.toUpperCase()) ? 'the ' : ''}${countryName(code)}`;
}

/** "29 Dec" (adds the year when it is not this year). */
export function shortDate(iso: string, now = Date.now()): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  const sameYear = d.getUTCFullYear() === new Date(now).getUTCFullYear();
  return d.toLocaleDateString('en-GB', {
    day: 'numeric',
    month: 'short',
    ...(sameYear ? {} : { year: 'numeric' }),
    timeZone: 'UTC',
  });
}

/** Host of an apply URL without "www.", for "Apply on brightermonday.co.ke". */
/**
 * An employer link we may open: absolute http(s) only, so a listing can
 * never hand the browser a javascript:, data: or relative URL. '' otherwise.
 */
export function safeExternalUrl(url: string | null | undefined): string {
  const raw = url?.trim();
  if (!raw) return '';
  try {
    const u = new URL(raw);
    return u.protocol === 'https:' || u.protocol === 'http:' ? u.href : '';
  } catch {
    return '';
  }
}

/** The credit a source's terms require on its listings' pages (API source_credit). */
export interface SourceCredit {
  name: string;
  url: string;
}

/**
 * The listing's source credit, or null: a name and an http(s) link to the
 * listing on the source's site. Shown as a plain, followed link (RemoteOK's
 * terms ask for a followed link back; never rel="nofollow").
 */
export function sourceCredit(snap: { source_credit?: unknown }): SourceCredit | null {
  const c = snap.source_credit as { name?: unknown; url?: unknown } | null | undefined;
  if (!c || typeof c !== 'object' || typeof c.name !== 'string' || typeof c.url !== 'string')
    return null;
  const name = c.name.trim();
  const url = safeExternalUrl(c.url);
  return name && url ? { name, url } : null;
}

export function applyHost(url: string | null | undefined): string {
  const safe = safeExternalUrl(url);
  if (!safe) return '';
  try {
    return new URL(safe).hostname.replace(/^www\./, '');
  } catch {
    return '';
  }
}

/** First letter for the company monogram. */
export function monogram(name: string | null | undefined): string {
  const m = (name || '').trim().match(/[\p{L}\p{N}]/u);
  return m ? m[0].toUpperCase() : '?';
}

/**
 * Display-case a SHOUTING title ("IT OFFICER – SOFTWARE") for reading,
 * keeping short acronyms (IT, HR, QA, NGO). Mixed-case titles are left alone.
 */
export function displayTitle(title: string | null | undefined): string {
  const t = (title || '').trim();
  const letters = t.replace(/[^A-Za-z]/g, '');
  if (letters.length < 6 || letters !== letters.toUpperCase()) return t;
  const small = new Set([
    'and',
    'or',
    'of',
    'the',
    'in',
    'for',
    'to',
    'at',
    'on',
    'a',
    'an',
    'with',
  ]);
  return t
    .toLowerCase()
    .split(/(\s+|[-–/()&])/)
    .map((w, i) => {
      if (!/[a-z]/.test(w)) return w;
      const upper = w.toUpperCase();
      if (w.length <= 3 && /^(it|hr|qa|ngo|ceo|cfo|cto|ict|ui|ux|ai|sql|erp|crm|bi)$/.test(w))
        return upper;
      if (i > 0 && small.has(w)) return w;
      return w.charAt(0).toUpperCase() + w.slice(1);
    })
    .join('');
}
