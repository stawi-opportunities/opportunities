import { describe, expect, it } from 'vitest';
import { islandSearch } from '../../../functions/_lib/build';

describe('list page cache key params', () => {
  it('keeps only the params the islands read, in a fixed order', () => {
    expect(islandSearch(new URL('https://x/jobs/?utm_source=wa&page=2&cursor=abc&fbclid=1'))).toBe(
      '?cursor=abc&page=2'
    );
    expect(islandSearch(new URL('https://x/categories/education/?kind=scholarship&ref=x'))).toBe(
      '?kind=scholarship'
    );
  });

  it('is empty when no island param is present (utm noise shares the page-1 entry)', () => {
    expect(islandSearch(new URL('https://x/jobs/?utm_campaign=launch&r=0.123'))).toBe('');
    expect(islandSearch(new URL('https://x/jobs/'))).toBe('');
  });
});
