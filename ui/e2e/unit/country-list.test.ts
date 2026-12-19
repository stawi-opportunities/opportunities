import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';
import { nearBucket } from '../../app/src/components/listing/listingState';
import { allCountries } from '../../app/src/constants/countries';

const read = (path: string) => readFileSync(resolve(__dirname, '../../..', path), 'utf8');

// The site orders lists by the visitor's country (nearBucket) and offers
// countries from the UI list; the API knows the countries of
// regionByCountry. A code on one list only would be offered and then not
// understood, or the reverse.
describe('countries', () => {
  it('are the same on the site and in the API (pkg/locale/regions.go)', () => {
    const block = read('pkg/locale/regions.go').match(/var regionByCountry = map\[string\]Region\{([\s\S]*?)\n\}/);
    expect(block).not.toBeNull();
    const goCodes = [...block![1]!.matchAll(/"([A-Z]{2})":/g)].map((m) => m[1]!).sort();
    expect(goCodes.length).toBeGreaterThan(230);
    expect(allCountries().map((c) => c.code).sort()).toEqual(goCodes);
    for (const cc of goCodes) expect(nearBucket(cc)).toBe(cc);
  });
});
