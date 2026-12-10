/**
 * Countries with a landing page at /l/<cc>/. Hugo builds one page per shard
 * in ui/data/locale_shards.yaml and nothing else, so /l/<cc>/ for any other
 * country is a 404. Keep this list equal to that file: countryPage.test.ts
 * fails when they differ.
 */
export const COUNTRY_PAGE_CODES: ReadonlySet<string> = new Set([
  'KE',
  'UG',
  'TZ',
  'RW',
  'ET',
  'NG',
  'GH',
  'ZA',
  'EG',
  'MA',
  'US',
  'GB',
  'DE',
  'IN',
  'PH',
  'BR',
]);

/** True when /l/<cc>/ exists for this ISO-2 code (any case). */
export function hasCountryPage(code: string): boolean {
  return COUNTRY_PAGE_CODES.has(code.toUpperCase());
}

/**
 * Where to send a visitor for a country's jobs: its landing page when it has
 * one, else the job list filtered to that country. Codes that are not two
 * letters go to the unfiltered job list.
 */
export function countryJobsHref(code: string): string {
  if (!/^[A-Za-z]{2}$/.test(code)) return '/jobs/';
  if (hasCountryPage(code)) return `/l/${code.toLowerCase()}/`;
  return `/jobs/?country=${code.toUpperCase()}`;
}
