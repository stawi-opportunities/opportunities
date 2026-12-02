import { describe, expect, it } from 'vitest';
import { countryName } from './countryName';

describe('countryName', () => {
  it('names ISO-2 codes and falls back to the code', () => {
    expect(countryName('de')).toBe('Germany');
    expect(countryName(' KE ')).toBe('Kenya');
    expect(countryName('not a code')).toBe('NOT A CODE');
  });
});
