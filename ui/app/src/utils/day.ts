/**
 * Which calendar day a date is, for every label that names or counts days.
 *
 * A date with no time of day ("2026-12-27", or midnight UTC, which is how the
 * API stores a date a source gave without a time) is that day for everyone: a
 * reader in New York and one in Auckland both see 27 Dec. A real time is an
 * instant, so it falls on the reader's own day. "Today" is always the
 * reader's. (The Pages Functions run in UTC: there the reader's day is the
 * UTC day until the page's script takes over.)
 */

const MS_DAY = 86_400_000;

/** A date with no time of day; as a deadline it means "through that day". */
export function isDateOnly(iso: string): boolean {
  const ms = Date.parse(iso);
  return !Number.isNaN(ms) && ms % MS_DAY === 0;
}

/**
 * Whether a date names a calendar day rather than a moment: no time of day, or
 * the end of the day (23:59 or 23:59:59 UTC), as many sites write "through 27
 * December". To a reader in Nairobi that moment is already the 28th.
 */
function namesDay(ms: number): boolean {
  const left = MS_DAY - (ms % MS_DAY);
  return left === MS_DAY || left === 60_000 || left <= 1000;
}

/** Number of the reader's own calendar day at ms (days since 1 Jan 1970). */
function localDay(ms: number): number {
  const d = new Date(ms);
  return Date.UTC(d.getFullYear(), d.getMonth(), d.getDate()) / MS_DAY;
}

/** Calendar days from the reader's today to the date (negative = past, null = not a date). */
export function daysFromToday(iso: string, now = Date.now()): number | null {
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return null;
  return (namesDay(ms) ? Math.floor(ms / MS_DAY) : localDay(ms)) - localDay(now);
}

/** The date's day in words, "" when it cannot be read. */
export function formatDay(
  iso: string,
  locale?: string,
  options: Intl.DateTimeFormatOptions = { month: 'short', day: 'numeric', year: 'numeric' }
): string {
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleDateString(
    locale,
    namesDay(d.getTime()) ? { ...options, timeZone: 'UTC' } : options
  );
}
