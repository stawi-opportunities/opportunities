// Display helpers shared by every listing row and the detail header.
import { daysUntil } from './deadline';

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

/**
 * Human place: "Nairobi, Kenya". Drops repeated parts ("Nairobi, Nairobi"),
 * expands a trailing country code ("KE" → "Kenya") and never shows the
 * country twice ("Kenya, KE").
 */
export function placeLabel(
  locationText: string | null | undefined,
  country?: string | null
): string {
  const parts = (locationText || '')
    .split(',')
    .map((p) => p.trim())
    .filter(Boolean)
    .map((p) => (/^[A-Za-z]{2}$/.test(p) ? countryName(p) : p));
  const cc = countryName(country);
  if (cc) parts.push(cc);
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
  if (deadline) {
    const d = daysUntil(deadline, now);
    if (d !== null) {
      if (d < 0) return { label: 'Closed', tone: 'closed' };
      if (d === 0) return { label: 'Closes today', tone: 'urgent' };
      if (d === 1) return { label: '1 day left', tone: 'urgent' };
      if (d <= 60) return { label: `${d} days left`, tone: d <= 3 ? 'urgent' : 'normal' };
      return { label: `Closes ${shortDate(deadline)}`, tone: 'normal' };
    }
  }
  if (postedAt) {
    const d = daysUntil(postedAt, now);
    if (d !== null) {
      const ago = -d;
      if (ago <= 0) return { label: 'Posted today', tone: 'posted' };
      if (ago === 1) return { label: 'Posted yesterday', tone: 'posted' };
      if (ago < 30) return { label: `Posted ${ago} days ago`, tone: 'posted' };
      return { label: `Posted ${shortDate(postedAt)}`, tone: 'posted' };
    }
  }
  return null;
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
