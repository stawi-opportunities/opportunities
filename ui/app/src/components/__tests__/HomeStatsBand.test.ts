import { describe, expect, it } from 'vitest';
import { visibleStats } from '../HomeStatsBand';

const L = { jobs: 'jobs', companies: 'companies hiring', countries: 'countries' };

describe('visibleStats', () => {
  it('drops zero stats so the band never says "0 companies hiring"', () => {
    const out = visibleStats({ total_jobs: 5566, total_companies: 0, countries: 12 } as never, L);
    expect(out.map((c) => c.key)).toEqual(['jobs', 'countries']);
  });

  it('drops missing or non-numeric stats and keeps the order', () => {
    expect(
      visibleStats({ total_jobs: 3, total_companies: undefined, countries: NaN } as never, L).map(
        (c) => c.key
      )
    ).toEqual(['jobs']);
    expect(
      visibleStats({ total_jobs: 1, total_companies: 2, countries: 3 } as never, L).map(
        (c) => c.value
      )
    ).toEqual([1, 2, 3]);
  });

  it('is empty when everything is zero', () => {
    expect(visibleStats({ total_jobs: 0, total_companies: 0, countries: 0 } as never, L)).toEqual(
      []
    );
  });
});
