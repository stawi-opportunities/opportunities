import { describe, expect, it } from 'vitest';
import { countryJobsHref, hasCountryPage } from './countryPage';

describe('countryJobsHref', () => {
  it.each([
    ['KE', '/l/ke/'],
    ['ke', '/l/ke/'],
    ['ZA', '/l/za/'],
    ['BR', '/l/br/'],
    // No shard, so /l/<cc>/ is a 404: the filtered job list instead.
    ['SA', '/jobs/?country=SA'],
    ['ae', '/jobs/?country=AE'],
    ['FR', '/jobs/?country=FR'],
    ['CA', '/jobs/?country=CA'],
    ['QA', '/jobs/?country=QA'],
    ['SO', '/jobs/?country=SO'],
    ['SS', '/jobs/?country=SS'],
    ['CD', '/jobs/?country=CD'],
    // Not an ISO-2 code: never build a country URL from it.
    ['', '/jobs/'],
    ['KEN', '/jobs/'],
    ['K1', '/jobs/'],
    ['../', '/jobs/'],
  ])('%j links to %s', (code, href) => {
    expect(countryJobsHref(code)).toBe(href);
  });

  it('hasCountryPage ignores case', () => {
    expect(hasCountryPage('ng')).toBe(true);
    expect(hasCountryPage('NG')).toBe(true);
    expect(hasCountryPage('sa')).toBe(false);
  });
});
