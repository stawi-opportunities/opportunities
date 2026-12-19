import { describe, expect, it } from 'vitest';
import { allCountries } from '@/constants/countries';
import { LANGUAGES, languageCodes, languageLabel, looksLikePhone, spokenLanguages } from './basics';

describe('spokenLanguages', () => {
  it.each([
    ['KE', ['sw']],
    ['BR', ['pt']],
    ['DE', ['de']],
    ['BG', ['bg']],
    ['PH', ['tl']],
    ['SN', ['fr', 'wo', 'ff']],
    ['NO', ['no']],
    ['NG', ['ha', 'yo', 'ig']],
    ['', []],
  ])('%s: %j', (country, want) => expect(spokenLanguages(country)).toEqual(want));

  it('offers the main language of every country that has one beside English', () => {
    const offered = new Set(LANGUAGES.map((l) => l.code));
    for (const { code } of allCountries()) {
      const spoken = spokenLanguages(code);
      for (const l of spoken) expect(offered, code).toContain(l);
      const { language } = new Intl.Locale(`und-${code}`).maximize();
      const [main] = languageCodes([language]);
      if (main && main !== 'en' && offered.has(main)) expect(spoken, code).toContain(main);
    }
  });
});

describe('languageCodes', () => {
  // The server reads the same (pkg/locale TestLanguagesIn).
  it.each([
    [
      ['English (fluent)', 'Swahili', 'pt-BR', 'Mandarin'],
      ['en', 'sw', 'pt', 'zh'],
    ],
    [['Tagalog', 'fil', 'tl'], ['tl']],
    [['nb', 'Norwegian Bokmål'], ['no']],
    [
      ['Malayalam', 'Malay'],
      ['ml', 'ms'],
    ],
    [
      ['Haitian Creole (native)', 'English and French'],
      ['ht', 'en', 'fr'],
    ],
    [['Tagalog, Kinyarwanda'], ['tl', 'rw']],
  ])('%j: %j', (raw, want) => expect(languageCodes(raw)).toEqual(want));

  it('keeps a language it does not know', () => {
    expect(languageCodes(['Tagalog', 'Dholuo', 'English'])).toEqual(['tl', 'Dholuo', 'en']);
    expect(languageLabel('Dholuo')).toBe('Dholuo');
  });
});

it.each([
  '(415) 555-2671',
  '98765 43210',
  '(11) 91234-5678',
  '0171 2345678',
  '+254 712 345 678',
  '(+254) 712 345678',
])('accepts a phone number written the local way: %s', (n) => expect(looksLikePhone(n)).toBe(true));
