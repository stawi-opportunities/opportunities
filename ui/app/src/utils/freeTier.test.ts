import { describe, expect, it } from 'vitest';
import {
  alertTimingText,
  canDirectApply,
  canSeeFitScore,
  savedJobsRemaining,
  tierAccess,
} from './freeTier';
import { FREE_TIER, type FreeTier } from '@design/brand';

const limits: FreeTier = {
  visibleMatches: 3,
  lockedPreview: 6,
  alertDelayHours: 48,
  savedJobsLimit: 10,
  directApply: false,
  fitScore: false,
};
const free = tierAccess('none', limits);
const paid = tierAccess('active', limits);

describe('tierAccess', () => {
  it('treats active and trial as paid; a paused plan and everything else as free', () => {
    for (const s of ['active', 'trial']) expect(tierAccess(s, limits).paid).toBe(true);
    expect(tierAccess('suspended', limits)).toMatchObject({
      paid: false,
      paused: false,
      suspended: true,
    });
    for (const s of ['paused', 'past_due']) {
      expect(tierAccess(s, limits)).toMatchObject({ paid: false, paused: true, suspended: false });
    }
    for (const s of ['none', 'cancelled', 'pending', '', null, undefined])
      expect(tierAccess(s, limits).paid).toBe(false);
  });

  it('defaults to the shipped config (ui/data/free_tier.json)', () => {
    expect(tierAccess('none').limits).toEqual(FREE_TIER);
    expect(FREE_TIER.visibleMatches).toBeGreaterThanOrEqual(1);
    expect(FREE_TIER.visibleMatches).toBeLessThanOrEqual(3);
  });
});

describe('per-feature gates', () => {
  it('direct apply and fit score are paid-only unless the config allows them', () => {
    expect(canDirectApply(free)).toBe(false);
    expect(canDirectApply(paid)).toBe(true);
    expect(canDirectApply(tierAccess('none', { ...limits, directApply: true }))).toBe(true);
    expect(canSeeFitScore(free)).toBe(false);
    expect(canSeeFitScore(paid)).toBe(true);
  });

  it('saved-job allowance counts down for free users and never goes negative', () => {
    expect(savedJobsRemaining(0, free)).toBe(10);
    expect(savedJobsRemaining(9, free)).toBe(1);
    expect(savedJobsRemaining(10, free)).toBe(0);
    expect(savedJobsRemaining(14, free)).toBe(0);
    expect(savedJobsRemaining(500, paid)).toBeNull();
  });

  it('alert timing names the free sample match delay in days or hours', () => {
    expect(alertTimingText(free)).toMatch(/one sample match every 2 days, 2 days after/);
    expect(alertTimingText(tierAccess('none', { ...limits, alertDelayHours: 24 }))).toMatch(
      /one sample match every 1 day, 1 day after/
    );
    expect(alertTimingText(tierAccess('none', { ...limits, alertDelayHours: 6 }))).toMatch(
      /one sample match every 6 hours, 6 hours after/
    );
    expect(alertTimingText(paid)).toMatch(/as soon as/);
  });
});
