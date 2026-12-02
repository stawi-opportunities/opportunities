import { describe, expect, it } from 'vitest';
import { PAINT_TOLERANCE_MS, cpuSlowdownFor, judge, medians } from '../support/lighthouse-gate';

const LIMITS = {
  performance: 0.85,
  'largest-contentful-paint': 2500,
  'cumulative-layout-shift': 0.05,
  'total-blocking-time': 300,
};
const GOOD = { performance: 0.95, 'largest-contentful-paint': 2125, 'cumulative-layout-shift': 0.002, 'total-blocking-time': 60 };

describe('lighthouse gate: paint tolerance', () => {
  it('is one simulated slow-4G round trip', () => {
    expect(PAINT_TOLERANCE_MS).toBe(150);
  });

  it('passes a page inside every budget, with nothing to report', () => {
    expect(judge(GOOD, LIMITS)).toEqual({ over: [], marginal: [] });
  });

  it('passes LCP at exactly the budget without a warning', () => {
    expect(judge({ ...GOOD, 'largest-contentful-paint': 2500 }, LIMITS)).toEqual({ over: [], marginal: [] });
  });

  it.each([2504, 2587, 2650])('passes LCP %i ms (CI flake values and the edge) but reports it', (lcp) => {
    const v = judge({ ...GOOD, 'largest-contentful-paint': lcp }, LIMITS);
    expect(v.over).toEqual([]);
    expect(v.marginal).toHaveLength(1);
    expect(v.marginal[0]).toContain('largest-contentful-paint');
  });

  it('fails LCP more than one round trip over the budget', () => {
    const v = judge({ ...GOOD, 'largest-contentful-paint': 2650.1 }, LIMITS);
    expect(v.over).toEqual(['largest-contentful-paint: 2650.1 vs budget 2500']);
    expect(v.marginal).toEqual([]);
  });

  it('gives FCP the same tolerance when a page budgets it', () => {
    const limits = { 'first-contentful-paint': 2000 };
    expect(judge({ 'first-contentful-paint': 2100 }, limits)).toMatchObject({ over: [] });
    expect(judge({ 'first-contentful-paint': 2151 }, limits).over).toHaveLength(1);
  });

  it('never stretches non-paint budgets', () => {
    const v = judge({ ...GOOD, 'total-blocking-time': 301, 'cumulative-layout-shift': 0.051, performance: 0.84 }, LIMITS);
    expect(v.over.map((s) => s.split(':')[0]).sort()).toEqual(
      ['cumulative-layout-shift', 'performance', 'total-blocking-time'].sort()
    );
    expect(v.marginal).toEqual([]);
  });

  it('fails a budgeted metric that was not measured', () => {
    const { 'largest-contentful-paint': _, ...rest } = GOOD;
    expect(judge(rest, LIMITS).over).toEqual(['largest-contentful-paint: not measured vs budget 2500']);
    expect(judge({ ...GOOD, 'largest-contentful-paint': Infinity }, LIMITS).over).toHaveLength(1);
  });
});

describe('lighthouse gate: medians', () => {
  it('takes the middle run per metric, so one or two outliers do not decide', () => {
    const runs = [2100, 3400, 2125, 2130, 1500].map((lcp, i) => ({ 'largest-contentful-paint': lcp, 'total-blocking-time': [40, 300, 50, 45, 60][i]! }));
    expect(medians(runs)).toEqual({ 'largest-contentful-paint': 2125, 'total-blocking-time': 50 });
  });

  it('refuses to summarise zero runs', () => {
    expect(() => medians([])).toThrow(/no Lighthouse runs/);
  });
});

describe('lighthouse gate: CPU calibration', () => {
  it('keeps 4x on the reference runner and scales with the machine', () => {
    expect(cpuSlowdownFor(2500)).toBe(4);
    expect(cpuSlowdownFor(5000)).toBe(8);
    expect(cpuSlowdownFor(100)).toBe(1);
    expect(cpuSlowdownFor(1e6)).toBe(16);
    expect(cpuSlowdownFor(NaN)).toBe(4);
    expect(cpuSlowdownFor(0)).toBe(4);
  });
});
