import { describe, expect, it } from 'vitest';
import { parseFlag } from './config';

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
