import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { describe, expect, it } from 'vitest';
import { COUNTRY_PAGE_CODES } from '../../app/src/utils/countryPage';

// Hugo builds /l/<cc>/ only for the shards in ui/data/locale_shards.yaml; any
// other /l/<cc>/ is a 404. The breadcrumbs (edge and SPA) link /l/<cc>/ only
// for COUNTRY_PAGE_CODES, so the two lists must be the same.
describe('COUNTRY_PAGE_CODES', () => {
  it('equals the shards in ui/data/locale_shards.yaml', () => {
    const yaml = readFileSync(fileURLToPath(new URL('../../data/locale_shards.yaml', import.meta.url)), 'utf8');
    const shards = [...yaml.matchAll(/^\s*-\s*country:\s*([A-Za-z]{2})\s*$/gm)].map((m) => m[1]!.toUpperCase());
    expect(shards.length).toBeGreaterThan(0);
    expect([...COUNTRY_PAGE_CODES].sort()).toEqual([...new Set(shards)].sort());
  });

  it('lists a country without the article only a sentence takes', () => {
    const yaml = readFileSync(fileURLToPath(new URL('../../data/locale_shards.yaml', import.meta.url)), 'utf8');
    expect(yaml).not.toMatch(/^\s*name:\s*the\s/m);
    expect(yaml).toMatch(/name: United States\n\s*sentence: the United States\n/);
  });
});
