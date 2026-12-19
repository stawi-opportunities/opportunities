import { describe, expect, it } from 'vitest';
import {
  activeFilterCount,
  isDefaultListing,
  nearBucket,
  readState,
  writeState,
} from './listingState';

describe('listing URL state', () => {
  it('reads query, filters, sort and page', () => {
    const s = readState(
      '?q=nurse&country=ug&employment_type=full_time&cursor=abc&page=3&sort=recent'
    );
    expect(s).toEqual({
      q: 'nurse',
      l: '',
      filters: { country: 'UG', employment_type: 'full_time' },
      sort: 'recent',
      cursor: 'abc',
      page: 3,
    });
  });

  it('defaults: relevance with a query, newest without; bad page and sort ignored', () => {
    expect(readState('?q=x').sort).toBe('relevance');
    expect(readState('').sort).toBe('recent');
    expect(readState('?page=-2&sort=drop%20table').page).toBe(1);
    // No cursor: page numbers alone cannot address a keyset page.
    expect(readState('?page=7').page).toBe(1);
    expect(readState('?cursor=x').page).toBe(2);
    expect(readState('?sort=drop').sort).toBe('recent');
  });

  it('round-trips and omits defaults', () => {
    const s = readState('?q=data+analyst&country=KE&cursor=k2&page=2');
    expect(writeState(s)).toBe('?q=data+analyst&country=KE&cursor=k2&page=2');
    expect(writeState(readState(''))).toBe('');
  });

  it('keeps a page fixed filter (e.g. /l/ke/) out of the URL and the count', () => {
    const fixed = { country: 'KE' };
    const s = readState('?country=UG&remote_type=remote', fixed);
    expect(s.filters.country).toBe('KE');
    expect(writeState(s, fixed)).toBe('?remote_type=remote');
    expect(activeFilterCount(s, fixed)).toBe(1);
  });
});

describe('hiddenParams', () => {
  it('keeps filters and a chosen sort, never the page position or omitted keys', async () => {
    const { hiddenParams, readState } = await import('./listingState');
    const s = readState('?q=nurse&country=ke&sort=closing_soon&cursor=c&page=3');
    expect(hiddenParams(s, {}, ['q', 'l'])).toEqual([
      ['country', 'KE'],
      ['sort', 'closing_soon'],
    ]);
    // A fixed filter (country page) is in the path, not the form.
    expect(hiddenParams(s, { country: 'KE' }, ['sort'])).toEqual([['q', 'nurse']]);
  });
});

describe('visitor country bucket (CF-IPCountry)', () => {
  it.each([
    ['KE', 'KE'],
    [' ng ', 'NG'],
    ['za', 'ZA'],
    ['US', 'US'],
    ['DE', 'DE'],
    ['br', 'BR'],
    ['EU', ''],
    ['XX', ''],
    ['T1', ''],
    ['', ''],
    [null, ''],
    [undefined, ''],
    ['KEN', ''],
    ['K1', ''],
    ["'; --", ''],
  ])('%j -> %j', (raw, want) => expect(nearBucket(raw)).toBe(want));
});

describe('default listing (the one ordered by the visitor country)', () => {
  it('is the unfiltered newest-first listing, on any page', () => {
    expect(isDefaultListing(readState(''))).toBe(true);
    expect(isDefaultListing(readState('?sort=recent'))).toBe(true);
    expect(isDefaultListing(readState('?cursor=abc&page=2'))).toBe(true);
  });

  it.each([
    '?q=cook',
    '?l=Nairobi',
    '?category=data',
    '?country=KE',
    '?employment_type=full_time',
    '?sort=closing_soon',
  ])('is not %s', (search) => expect(isDefaultListing(readState(search))).toBe(false));

  it('is not a page with a fixed filter (country or category page)', () => {
    expect(isDefaultListing(readState('', { country: 'KE' }))).toBe(false);
    expect(isDefaultListing(readState('', { category: 'education' }))).toBe(false);
  });
});
