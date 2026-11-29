import { describe, expect, it } from 'vitest';
import { parseCount, parseFlag } from './config';

describe('parseFlag (site-params booleans)', () => {
  it('accepts booleans and the strings HUGO_PARAMS_* produces', () => {
    expect(parseFlag(true, false)).toBe(true);
    expect(parseFlag(false, true)).toBe(false);
    expect(parseFlag('false', true)).toBe(false);
    expect(parseFlag('FALSE', true)).toBe(false);
    expect(parseFlag('0', true)).toBe(false);
    expect(parseFlag('true', false)).toBe(true);
  });

  it('falls back for missing or junk values', () => {
    expect(parseFlag(undefined, true)).toBe(true);
    expect(parseFlag('', true)).toBe(true);
    expect(parseFlag('maybe', false)).toBe(false);
  });
});

describe('parseCount (site-params integers)', () => {
  it('accepts non-negative integers as numbers or strings', () => {
    expect(parseCount(3, 1)).toBe(3);
    expect(parseCount('5', 1)).toBe(5);
    expect(parseCount(0, 3)).toBe(0);
  });
  it('falls back for negatives, fractions and junk', () => {
    expect(parseCount(-1, 3)).toBe(3);
    expect(parseCount(2.5, 3)).toBe(3);
    expect(parseCount('x', 3)).toBe(3);
    expect(parseCount(undefined, 3)).toBe(3);
  });
});
