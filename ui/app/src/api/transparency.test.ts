import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import {
  fetchTransparencySnapshot,
  normalizeTransparencyResponse,
  transparencyUrl,
  type TransparencySnapshot,
} from './transparency';

const fetchMock = vi.fn();

beforeEach(() => {
  fetchMock.mockReset();
  vi.stubGlobal('fetch', fetchMock);
});

afterEach(() => {
  vi.unstubAllGlobals();
});

const PUBLISHED = {
  snapshot_date: '2027-01-02',
  generated_at: '2027-01-02T12:00:00Z',
  window_days: 30,
  window_start: '2026-12-03T12:00:00Z',
  window_end: '2027-01-02T12:00:00Z',
  suppression_threshold: 5,
  interviews: {
    ats_confirmed: { value: 10, suppressed: false },
    two_source_verified: { value: 5, suppressed: false },
    email_only: { value: 6, suppressed: false },
  },
  hires: {
    ats_confirmed: { value: 8, suppressed: false },
    two_source_verified: { value: 6, suppressed: false },
    email_only: { value: 0, suppressed: false },
  },
  median_time_to_interview_days: { value: 5.5, suppressed: false },
  refunds: {
    rate: { value: 0.5, suppressed: false },
    refunded: { value: 5, suppressed: false },
    paid_checkouts: { value: 10, suppressed: false },
  },
  scam_listings_removed: { value: 7, suppressed: false },
};

describe('transparencyUrl', () => {
  it('uses the matching prefix without a trailing slash on the base', () => {
    expect(transparencyUrl('https://api.test/')).toBe('https://api.test/matching/transparency');
    expect(transparencyUrl('https://api.test')).toBe('https://api.test/matching/transparency');
  });
});

describe('normalizeTransparencyResponse', () => {
  it('keeps a published snapshot with all verified and email-only figures', () => {
    const res = normalizeTransparencyResponse({ published: true, snapshot: PUBLISHED });
    expect(res.published).toBe(true);
    const snap = res.snapshot as TransparencySnapshot;
    expect(snap.snapshot_date).toBe('2027-01-02');
    expect(snap.interviews.ats_confirmed).toEqual({ value: 10, suppressed: false });
    expect(snap.interviews.two_source_verified).toEqual({ value: 5, suppressed: false });
    expect(snap.interviews.email_only).toEqual({ value: 6, suppressed: false });
    expect(snap.hires.ats_confirmed.value).toBe(8);
    expect(snap.median_time_to_interview_days.value).toBe(5.5);
    expect(snap.refunds.rate.value).toBe(0.5);
    expect(snap.scam_listings_removed.value).toBe(7);
  });

  it('keeps a zero as a published value, not withheld', () => {
    const res = normalizeTransparencyResponse({ published: true, snapshot: PUBLISHED });
    expect(res.snapshot!.hires.email_only).toEqual({ value: 0, suppressed: false });
  });

  it('withholds suppressed or malformed values instead of inventing zero', () => {
    const res = normalizeTransparencyResponse({
      published: true,
      snapshot: {
        ...PUBLISHED,
        interviews: {
          ats_confirmed: { suppressed: true },
          two_source_verified: { value: 3, suppressed: true },
          email_only: {},
        },
        median_time_to_interview_days: { suppressed: true },
        refunds: { ...PUBLISHED.refunds, rate: { suppressed: true } },
        scam_listings_removed: { suppressed: true },
      },
    });
    const snap = res.snapshot as TransparencySnapshot;
    expect(snap.interviews.ats_confirmed).toEqual({ suppressed: true });
    expect(snap.interviews.two_source_verified).toEqual({ suppressed: true });
    expect(snap.interviews.email_only).toEqual({ suppressed: true });
    expect(snap.median_time_to_interview_days).toEqual({ suppressed: true });
    expect(snap.refunds.rate).toEqual({ suppressed: true });
    expect(snap.scam_listings_removed).toEqual({ suppressed: true });
  });

  it.each([
    ['unpublished', { published: false }],
    ['missing snapshot', { published: true }],
    ['malformed', null],
  ])('treats %s as not yet published', (_name, raw) => {
    expect(normalizeTransparencyResponse(raw)).toEqual({ published: false });
  });
});

describe('fetchTransparencySnapshot', () => {
  it('fetches the public snapshot without credentials', async () => {
    fetchMock.mockResolvedValue({
      ok: true,
      json: async () => ({ published: true, snapshot: PUBLISHED }),
    });
    const res = await fetchTransparencySnapshot();
    expect(res.published).toBe(true);
    expect(fetchMock).toHaveBeenCalledWith(
      transparencyUrl(),
      expect.objectContaining({ credentials: 'omit' })
    );
  });

  it('treats an unpublished response as unpublished', async () => {
    fetchMock.mockResolvedValue({ ok: true, json: async () => ({ published: false }) });
    await expect(fetchTransparencySnapshot()).resolves.toEqual({ published: false });
  });

  it('throws on a non-OK response', async () => {
    fetchMock.mockResolvedValue({ ok: false, status: 502, json: async () => ({}) });
    await expect(fetchTransparencySnapshot()).rejects.toThrow('HTTP 502');
  });
});
