import { describe, expect, it } from 'vitest';
import { defaultLanguages, languageCodes, looksLikePhone } from './basics';

describe('defaultLanguages', () => {
  it.each([
    ['KE', ['en', 'sw']],
    ['UG', ['en', 'sw']],
    ['BR', ['en', 'pt']],
    ['DE', ['en', 'de']],
    ['MX', ['en', 'es']],
    ['IN', ['en', 'hi']],
    ['SN', ['en', 'fr']],
    ['NO', ['en', 'no']],
    ['US', ['en']],
    ['NG', ['en']],
    ['', ['en']],
  ])('%s: %j', (country, want) => expect(defaultLanguages(country)).toEqual(want));
});

it('reads language names and tags', () => {
  expect(languageCodes(['English (fluent)', 'Swahili', 'pt', 'Mandarin', 'Klingon'])).toEqual([
    'en',
    'sw',
    'pt',
    'zh',
  ]);
});

it.each(['(415) 555-2671', '98765 43210', '(11) 91234-5678', '0171 2345678', '+254 712 345 678'])(
  'accepts a phone number written the local way: %s',
  (n) => expect(looksLikePhone(n)).toBe(true)
);
