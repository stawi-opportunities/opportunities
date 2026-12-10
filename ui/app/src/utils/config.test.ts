import { describe, expect, it } from 'vitest';
import { adminPanelURL, parseCount, parseFlag, parseMethods } from './config';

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

describe('parseMethods (site-params method keys)', () => {
  const fallback = ['card'];
  it.each([
    ['an array', ['card', 'mpesa'], ['card', 'mpesa']],
    ['a comma list (HUGO_PARAMS_*)', 'card, mpesa', ['card', 'mpesa']],
    ['mixed case and spaces', [' CARD ', 'Mpesa'], ['card', 'mpesa']],
    ['non-string elements dropped', ['card', 3, null], ['card']],
    ['an empty array', [], fallback],
    ['an empty string', '', fallback],
    ['undefined', undefined, fallback],
    ['a number', 7, fallback],
  ])('%s', (_name, value, want) => {
    expect(parseMethods(value, fallback)).toEqual(want);
  });
});

describe('adminPanelURL', () => {
  it('is the absolute /admin/ URL on the site origin', () => {
    expect(adminPanelURL('https://stawicv.com')).toBe('https://stawicv.com/admin/');
    expect(adminPanelURL('http://127.0.0.1:8788')).toBe('http://127.0.0.1:8788/admin/');
  });
});
