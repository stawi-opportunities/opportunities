import { describe, expect, it } from 'vitest';
import type { Facets } from '@/types/search';
import { buildGroups } from './ListingBrowser';
import type { ListingState } from './listingState';
import { categoryLabel } from '@/utils/format';

const state = (filters: ListingState['filters'] = {}): ListingState => ({
  q: '',
  l: '',
  filters,
  sort: 'recent',
  page: 1,
  cursor: '',
});

const facets = (f: Partial<Facets>): Facets => f as Facets;

describe('facet groups', () => {
  it('lists African countries first, the pinned hubs in order, whatever the global counts', () => {
    const groups = buildGroups(
      facets({
        country: [
          { key: 'US', count: 7148 },
          { key: 'NG', count: 7209 },
          { key: 'DE', count: 4019 },
          { key: 'GH', count: 158 },
          { key: 'MW', count: 185 },
          { key: 'KE', count: 3343 },
          { key: 'UG', count: 275 },
          { key: 'ZM', count: 101 },
          { key: 'TZ', count: 40 },
        ],
      }),
      state(),
      {}
    );
    const country = groups.find((g) => g.key === 'country')!;
    expect(country.options.map((o) => o.value)).toEqual([
      'KE',
      'UG',
      'TZ',
      'NG',
      'GH',
      'MW',
      'ZM',
      'US',
      'DE',
    ]);
  });

  it('hides options with no listings but keeps the selected one so it can be cleared', () => {
    const groups = buildGroups(
      facets({
        employment_type: [
          { key: 'full_time', count: 4 },
          { key: 'contract', count: 0 },
        ],
      }),
      state({ employment_type: 'part_time' }),
      {}
    );
    const types = groups.find((g) => g.key === 'employment_type')!;
    expect(types.options.map((o) => [o.value, o.count])).toEqual([
      ['part_time', 0],
      ['full_time', 4],
    ]);
  });

  it('labels informal-work and acronym categories', () => {
    expect(categoryLabel('hr')).toBe('HR');
    expect(categoryLabel('domestic-work')).toBe('Domestic Work & House Help');
    expect(categoryLabel('casual-labour')).toBe('Casual Labour');
    expect(categoryLabel('customer-support')).toBe('Customer Support');
    expect(categoryLabel('customer_support')).toBe('Customer Support');
    expect(categoryLabel('media_production')).toBe('Media Production');
    const groups = buildGroups(facets({ category: [{ key: 'security', count: 3 }] }), state(), {});
    expect(groups[0]?.options[0]?.label).toBe('Security & Guarding');
  });

  it('puts the selected option first even when it ranks past the first 12, spelled as selected', () => {
    const many = Array.from({ length: 20 }, (_, i) => ({ key: `cat-${i}`, count: 100 - i }));
    const groups = buildGroups(
      facets({ category: many, employment_type: [{ key: 'full_time', count: 9 }] }),
      state({ category: 'cat-17', employment_type: 'Full-Time' }),
      {}
    );
    const cat = groups.find((g) => g.key === 'category')!;
    expect(cat.options[0]).toMatchObject({ value: 'cat-17', count: 83 });
    expect(cat.options).toHaveLength(20);
    const types = groups.find((g) => g.key === 'employment_type')!;
    expect(types.options).toEqual([expect.objectContaining({ value: 'Full-Time', count: 9 })]);
  });
});
