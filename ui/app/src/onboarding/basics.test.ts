import { describe, expect, it } from 'vitest';
import { languageCodes, looksLikePhone, spokenLanguages } from './basics';

describe('spokenLanguages', () => {
  it.each([
    ['KE', ['sw']],
    ['UG', ['sw']],
    ['BR', ['pt']],
    ['DE', ['de']],
    ['MX', ['es']],
    ['IN', ['hi', 'bn', 'ur']],
    ['AE', ['ar', 'hi', 'ur']],
    ['SN', ['fr']],
    ['NO', ['no']],
    ['NG', []],
    ['', []],
  ])('%s: %j', (country, want) => expect(spokenLanguages(country)).toEqual(want));
});

it('reads language names and tags', () => {
  expect(languageCodes(['English (fluent)', 'Swahili', 'pt', 'Mandarin', 'Klingon'])).toEqual([
    'en',
    'sw',
    'pt',
    'zh',
  ]);
});

it.each([
  '(415) 555-2671',
  '98765 43210',
  '(11) 91234-5678',
  '0171 2345678',
  '+254 712 345 678',
  '(+254) 712 345678',
])('accepts a phone number written the local way: %s', (n) => expect(looksLikePhone(n)).toBe(true));
