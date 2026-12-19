import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { formatDeadlineRelative, isClosed, primaryDate, timeLeftText } from './deadline';
import { timeAgo } from './format';
import { rowDate, shortDate } from './listing';

// "27 December" from an employer, as the API stores it and as a bare date.
const DAY = ['2026-12-27T00:00:00Z', '2026-12-27'];
// [zone, the reader's clock, what the list row says, whether it is closed].
// The listing closes when 27 December ends in UTC, whatever the zone.
const READERS: [string, string, string, boolean][] = [
  // New York (UTC-5): late on the 26th is already the 27th in UTC.
  ['America/New_York', '2026-12-26T23:59:00-05:00', '1 day left', false],
  ['America/New_York', '2026-12-27T00:01:00-05:00', 'Closes today', false],
  ['America/New_York', '2026-12-27T18:59:00-05:00', 'Closes today', false],
  ['America/New_York', '2026-12-27T19:00:00-05:00', 'Closed', true],
  ['America/Los_Angeles', '2026-12-26T23:59:00-08:00', '1 day left', false],
  ['America/Los_Angeles', '2026-12-27T15:59:00-08:00', 'Closes today', false],
  ['America/Los_Angeles', '2026-12-27T16:00:00-08:00', 'Closed', true],
  // East of UTC it stays open a few hours into the 28th, and closes that day.
  ['Africa/Nairobi', '2026-12-26T23:59:00+03:00', '1 day left', false],
  ['Africa/Nairobi', '2026-12-27T00:01:00+03:00', 'Closes today', false],
  ['Africa/Nairobi', '2026-12-28T02:59:00+03:00', 'Closes today', false],
  ['Africa/Nairobi', '2026-12-28T03:00:00+03:00', 'Closed', true],
  ['Asia/Kolkata', '2026-12-26T23:59:00+05:30', '1 day left', false],
  ['Asia/Kolkata', '2026-12-28T05:29:00+05:30', 'Closes today', false],
  ['Asia/Kolkata', '2026-12-28T05:30:00+05:30', 'Closed', true],
  ['Pacific/Auckland', '2026-12-26T23:59:00+13:00', '1 day left', false],
  ['Pacific/Auckland', '2026-12-27T00:01:00+13:00', 'Closes today', false],
  ['Pacific/Auckland', '2026-12-28T12:59:00+13:00', 'Closes today', false],
  ['Pacific/Auckland', '2026-12-28T13:00:00+13:00', 'Closed', true],
];

const ZONES = [...new Set(READERS.map(([zone]) => zone))];

function inZone(zone: string, clock: string): number {
  vi.stubEnv('TZ', zone);
  const now = Date.parse(clock);
  vi.setSystemTime(now);
  // The zone took effect: the local clock reads as written.
  expect(new Date(now).getHours()).toBe(Number(clock.slice(11, 13)));
  return now;
}

beforeEach(() => {
  vi.useFakeTimers();
});
afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllEnvs();
});

describe('a date-only deadline', () => {
  it.each(READERS)('%s at %s: %s', (zone, clock, label, closed) => {
    const now = inZone(zone, clock);
    for (const iso of DAY) {
      expect(shortDate(iso, now)).toBe('27 Dec');
      expect(primaryDate({ deadline: iso, now }).absolute).toMatch(/27/);
      expect(rowDate(iso, null, now)?.label).toBe(label);
      expect(isClosed(iso, now)).toBe(closed); // what the Apply button goes by
      expect(timeLeftText(iso, now)).toBe(label);
    }
  });

  it.each(READERS)('written as the end of the day, %s at %s: %s', (zone, clock, label, closed) => {
    const now = inZone(zone, clock);
    for (const iso of ['2026-12-27T23:59:59Z', '2026-12-27T23:59:59.999Z']) {
      expect(shortDate(iso, now)).toBe('27 Dec');
      expect(rowDate(iso, null, now)?.label).toBe(label);
      expect(isClosed(iso, now)).toBe(closed);
    }
  });

  it('keeps its year in every zone', () => {
    for (const zone of ZONES) {
      vi.stubEnv('TZ', zone);
      const now = Date.parse('2026-12-27T12:00:00Z');
      expect(shortDate('2027-01-01T00:00:00Z', now)).toBe('1 Jan 2027');
      expect(primaryDate({ deadline: '2027-01-01', now }).absolute).toMatch(/2027/);
      vi.unstubAllEnvs();
    }
  });
});

describe("a deadline with a time of day is on the reader's own day", () => {
  const END = '2026-12-27T02:30:00Z';
  it.each([
    ['America/New_York', '2026-12-26T20:00:00-05:00', '26 Dec', 'today'],
    ['America/Los_Angeles', '2026-12-25T23:59:00-08:00', '26 Dec', 'tomorrow'],
    ['Africa/Nairobi', '2026-12-26T23:59:00+03:00', '27 Dec', 'tomorrow'],
    ['Asia/Kolkata', '2026-12-27T00:01:00+05:30', '27 Dec', 'today'],
    ['Pacific/Auckland', '2026-12-27T00:01:00+13:00', '27 Dec', 'today'],
  ])('%s at %s: %s, %s', (zone, clock, day, when) => {
    const now = inZone(zone, clock);
    expect(shortDate(END, now)).toBe(day);
    expect(formatDeadlineRelative(END, now)).toBe(when);
    expect(isClosed(END, now)).toBe(false);
    expect(isClosed(END, Date.parse(END))).toBe(true);
  });
});

describe('a date-only posting date', () => {
  it.each([
    ['America/Los_Angeles', '2026-12-27T00:01:00-08:00', 'Posted today', 'today'],
    ['America/New_York', '2026-12-28T00:01:00-05:00', 'Posted yesterday', '1d ago'],
    ['Africa/Nairobi', '2026-12-27T23:59:00+03:00', 'Posted today', 'today'],
    ['Asia/Kolkata', '2026-12-28T00:01:00+05:30', 'Posted yesterday', '1d ago'],
    ['Pacific/Auckland', '2026-12-28T00:01:00+13:00', 'Posted yesterday', '1d ago'],
    ['America/New_York', '2027-03-01T09:00:00-05:00', 'Posted 27 Dec 2026', '27'],
  ])('%s at %s: %s', (zone, clock, label, ago) => {
    const now = inZone(zone, clock);
    for (const iso of DAY) {
      expect(rowDate(null, iso, now)?.label).toBe(label);
      expect(timeAgo(iso)).toContain(ago);
    }
  });
});
