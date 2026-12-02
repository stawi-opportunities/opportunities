import { describe, expect, it } from 'vitest';
import { isEmptyList } from '../../../functions/_lib/build';

describe('isEmptyList', () => {
  it('is true only for a search response with zero results', () => {
    expect(isEmptyList({ results: [], has_more: false })).toBe(true);
    expect(isEmptyList({ results: [{ slug: 'a' }] })).toBe(false);
  });
  it('does not treat an unexpected shape as empty (the page stays indexable)', () => {
    expect(isEmptyList(null)).toBe(false);
    expect(isEmptyList({})).toBe(false);
    expect(isEmptyList({ results: null })).toBe(false);
  });
});
