import { describe, expect, it } from 'vitest';
import {
  countryInSentence,
  postedAge,
  applyHost,
  countryName,
  displayTitle,
  monogram,
  placeLabel,
  rowDate,
  safeExternalUrl,
  shortDate,
  sourceCredit,
} from './listing';

const NOW = Date.parse('2026-11-29T09:00:00Z');
const day = (n: number) => new Date(NOW + n * 86_400_000).toISOString();

describe('placeLabel', () => {
  it.each([
    ['Nairobi, Kenya', 'KE', 'Nairobi, Kenya'],
    ['Nairobi, Nairobi, KE', 'KE', 'Nairobi, Kenya'],
    ['Kenya, KE', 'KE', 'Kenya'],
    ['Uganda, UG', '', 'Uganda'],
    ['', 'NG', 'Nigeria'],
    ['Remote', '', 'Remote'],
    ['', '', ''],
  ])('%s + %s → %s', (text, cc, want) => {
    expect(placeLabel(text, cc)).toBe(want);
  });

  // Only the country field is a country: a subdivision code in the text
  // ("LA", "AZ", "GP", "KN") is not read as one, and a labour-market
  // bucket is no place at all.
  it.each([
    ['Lagos, LA, NG', 'NG', 'Lagos, Nigeria'],
    ['Abu Dhabi, AZ, AE', 'AE', 'Abu Dhabi, United Arab Emirates'],
    ['Johannesburg, GP, ZA', 'ZA', 'Johannesburg, South Africa'],
    ['Kano, KN, NG', 'NG', 'Kano, Nigeria'],
    ['Kampala, C, UG', 'UG', 'Kampala, Uganda'],
    ['Doha, DA, QA', 'QA', 'Doha, Qatar'],
    ['Nairobi, 30, KE', 'KE', 'Nairobi, Kenya'],
    ['Lilongwe, 09, MW', 'MW', 'Lilongwe, Malawi'],
    ['west_africa, NG', 'NG', 'Nigeria'],
    ['americas, US', 'US', 'United States'],
    ['southern_africa, MW', 'MW', 'Malawi'],
    ['Lilongwe, Central Region, MW', 'MW', 'Lilongwe, Central Region, Malawi'],
    ['Jos, Plateau, NG', 'NG', 'Jos, Plateau, Nigeria'],
    ['Aba, NG', 'NG', 'Aba, Nigeria'],
    ['Ibadan, Oyo, NG', 'NG', 'Ibadan, Oyo, Nigeria'],
    ['Benin City, Edo, NG', 'NG', 'Benin City, Edo, Nigeria'],
    ['Owerri, Imo, NG', 'NG', 'Owerri, Imo, Nigeria'],
    ['Lagos, LA', '', 'Lagos, Laos'],
  ])('codes and buckets: %s + %s → %s', (text, cc, want) => {
    expect(placeLabel(text, cc)).toBe(want);
  });

  it('keeps non-ISO countries readable', () => {
    expect(countryName('SOUTH AFRICA')).toBe('South Africa');
  });
});

describe('home row wording', () => {
  it('says added, not posted, when the source gave no date', () => {
    const now = Date.parse('2026-12-19T12:00:00Z');
    expect(postedAge('2026-12-18T09:00:00Z', false, now)).toBe('Posted yesterday');
    expect(postedAge('2026-12-18T09:00:00Z', true, now)).toBe('Added yesterday');
    expect(postedAge(null, false, now)).toBe('');
  });

  it('reads country names as a sentence does', () => {
    expect(['US', 'GB', 'DE', 'KE'].map(countryInSentence)).toEqual([
      'the United States',
      'the United Kingdom',
      'Germany',
      'Kenya',
    ]);
  });
});

describe('rowDate', () => {
  it('prefers a real deadline', () => {
    expect(rowDate(day(11), day(-2), NOW)).toEqual({ label: '11 days left', tone: 'normal' });
    expect(rowDate(day(2), null, NOW)).toEqual({ label: '2 days left', tone: 'urgent' });
    expect(rowDate(day(1), null, NOW)).toEqual({ label: '1 day left', tone: 'urgent' });
    expect(rowDate('2026-11-29T00:00:00Z', null, NOW)).toEqual({
      label: 'Closes today',
      tone: 'urgent',
    });
    expect(rowDate(day(0.25), null, NOW)).toEqual({ label: 'Closes today', tone: 'urgent' });
    expect(rowDate(day(-0.25), null, NOW)).toEqual({ label: 'Closed', tone: 'closed' });
    expect(rowDate(day(-1), null, NOW)).toEqual({ label: 'Closed', tone: 'closed' });
    expect(rowDate(day(90), null, NOW)?.label).toBe(`Closes ${shortDate(day(90), NOW)}`);
  });

  it('adds the year by the given clock, not the real one', () => {
    const now = Date.parse('2027-01-05T09:00:00Z');
    expect(rowDate('2027-04-01T00:00:00Z', null, now)?.label).toBe('Closes 1 Apr');
    expect(rowDate('2028-01-01T00:00:00Z', null, now)?.label).toBe('Closes 1 Jan 2028');
    expect(rowDate(null, '2026-11-20T00:00:00Z', now)?.label).toBe('Posted 20 Nov 2026');
  });

  it('falls back to posting age, never inventing a deadline', () => {
    expect(rowDate(null, day(0), NOW)).toEqual({ label: 'Posted today', tone: 'posted' });
    expect(rowDate(null, day(-1), NOW)?.label).toBe('Posted yesterday');
    expect(rowDate(null, day(-5), NOW)?.label).toBe('Posted 5 days ago');
    expect(rowDate(null, null, NOW)).toBeNull();
    expect(rowDate('not a date', null, NOW)).toBeNull();
  });
});

describe('small helpers', () => {
  it('applyHost', () => {
    expect(applyHost('https://www.brightermonday.co.ke/listings/x')).toBe('brightermonday.co.ke');
    expect(applyHost('nope')).toBe('');
    expect(applyHost(undefined)).toBe('');
    expect(applyHost('javascript://evil.com/%0aalert(1)')).toBe('');
  });

  it.each([
    'javascript:alert(1)',
    ' JavaScript:alert(1)',
    'javascript://evil.com/%0aalert(1)',
    'data:text/html,<script>alert(1)</script>',
    'vbscript:msgbox(1)',
    '/relative/apply',
    '//evil.com/apply',
    'mailto:jobs@example.com',
    '',
    undefined,
  ])('safeExternalUrl refuses %s', (u) => expect(safeExternalUrl(u)).toBe(''));

  it('safeExternalUrl keeps http(s) links', () => {
    expect(safeExternalUrl(' https://jobs.example.com/a?b=1 ')).toBe(
      'https://jobs.example.com/a?b=1'
    );
    expect(safeExternalUrl('HTTP://example.com')).toBe('http://example.com/');
  });

  it('monogram', () => {
    expect(monogram(' canonical')).toBe('C');
    expect(monogram('(KCB) Group')).toBe('K');
    expect(monogram('')).toBe('?');
  });

  it('displayTitle calms shouting titles and keeps acronyms', () => {
    expect(displayTitle('IT OFFICER – SOFTWARE DEVELOPMENT & DIGITAL TRANSFORMATION')).toBe(
      'IT Officer – Software Development & Digital Transformation'
    );
    expect(displayTitle('HEAD OF HR AND ADMINISTRATION')).toBe('Head of HR and Administration');
    expect(displayTitle('QA Automation Engineer')).toBe('QA Automation Engineer');
    expect(displayTitle('CEO')).toBe('CEO');
  });
});

describe('sourceCredit', () => {
  it('reads a name and an http(s) link', () => {
    expect(
      sourceCredit({
        source_credit: { name: ' RemoteOK ', url: 'https://remoteok.com/remote-jobs/1' },
      })
    ).toEqual({
      name: 'RemoteOK',
      url: 'https://remoteok.com/remote-jobs/1',
    });
  });
  it('is null for anything else', () => {
    expect(sourceCredit({})).toBeNull();
    expect(sourceCredit({ source_credit: null })).toBeNull();
    expect(sourceCredit({ source_credit: 'RemoteOK' })).toBeNull();
    expect(sourceCredit({ source_credit: { name: 'X', url: 'javascript:alert(1)' } })).toBeNull();
    expect(sourceCredit({ source_credit: { name: '', url: 'https://remoteok.com/1' } })).toBeNull();
    expect(sourceCredit({ source_credit: { name: 'X', url: 7 } })).toBeNull();
  });
});
