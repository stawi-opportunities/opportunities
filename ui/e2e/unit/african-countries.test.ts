import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import { describe, expect, it } from 'vitest';
import { AFRICAN_COUNTRY_CODES } from '../../app/src/constants/countries';
import { nearBucket } from '../../app/src/components/listing/listingState';

// The site buckets visitors (nearBucket) with the UI list and the API orders
// listings with market.AfricaCountries: a code on one list only would get
// its own cache bucket but the generic order, or the reverse.
describe('African countries match the API list', () => {
  it('is the same set as market.AfricaCountries (pkg/market/market.go)', () => {
    const goSource = readFileSync(resolve(__dirname, '../../../pkg/market/market.go'), 'utf8');
    const block = goSource.match(/var africa = \[\]string\{([^}]*)\}/);
    expect(block).not.toBeNull();
    const goCodes = [...block![1]!.matchAll(/"([A-Z]{2})"/g)].map((m) => m[1]!).sort();
    expect(goCodes.length).toBeGreaterThan(50);
    expect([...AFRICAN_COUNTRY_CODES].sort()).toEqual(goCodes);
    for (const cc of goCodes) expect(nearBucket(cc)).toBe(cc);
  });
});
