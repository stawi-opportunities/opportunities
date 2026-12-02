import { describe, expect, it } from 'vitest';
import { cpuSlowdownFor, judge, medians } from '../support/lighthouse-gate';

const LIMITS = {
  performance: 0.85,
  'largest-contentful-paint': 2500,
  'cumulative-layout-shift': 0.05,
  'total-blocking-time': 300,
};
const GOOD = { performance: 0.95, 'largest-contentful-paint': 2125, 'cumulative-layout-shift': 0.002, 'total-blocking-time': 60 };

describe('lighthouse gate: budgets', () => {
  it('passes a page inside every budget', () => {
    expect(judge(GOOD, LIMITS)).toEqual([]);
  });

  it('passes LCP at exactly the budget', () => {
    expect(judge({ ...GOOD, 'largest-contentful-paint': 2500 }, LIMITS)).toEqual([]);
  });

  it('fails LCP over the budget, with no tolerance', () => {
    expect(judge({ ...GOOD, 'largest-contentful-paint': 2500.1 }, LIMITS)).toEqual([
      'largest-contentful-paint: 2500.1 vs budget 2500',
    ]);
  });

  it('fails every other budget broken', () => {
    const over = judge({ ...GOOD, 'total-blocking-time': 301, 'cumulative-layout-shift': 0.051, performance: 0.84 }, LIMITS);
    expect(over.map((s) => s.split(':')[0]).sort()).toEqual(
      ['cumulative-layout-shift', 'performance', 'total-blocking-time'].sort()
    );
  });

  it('fails a budgeted metric that was not measured', () => {
    const { 'largest-contentful-paint': _, ...rest } = GOOD;
    expect(judge(rest, LIMITS)).toEqual(['largest-contentful-paint: not measured vs budget 2500']);
    expect(judge({ ...GOOD, 'largest-contentful-paint': Infinity }, LIMITS)).toHaveLength(1);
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
