import { throttling } from 'lighthouse/core/config/constants.js';

// Pure logic of the Lighthouse budget gate (tests/lighthouse.spec.ts), kept
// apart from the browser so unit/lighthouse-gate.test.ts can pin it down.

/** Lighthouse's own mobile defaults (simulated slow 4G): only the CPU changes. */
export const MOBILE_THROTTLING = throttling.mobileSlow4G;

/**
 * The reference device: the benchmarkIndex at which Lighthouse's default 4x
 * CPU slowdown is used unchanged (a GitHub-hosted runner, which measures
 * ~2450-2510). A machine twice as fast is slowed twice as much.
 */
const REFERENCE_BENCHMARK = 2500;
const DEFAULT_SLOWDOWN = 4;

export function cpuSlowdownFor(benchmarkIndex: number): number {
  if (!Number.isFinite(benchmarkIndex) || benchmarkIndex <= 0) return DEFAULT_SLOWDOWN;
  return Math.min(16, Math.max(1, (DEFAULT_SLOWDOWN * benchmarkIndex) / REFERENCE_BENCHMARK));
}

/** Median per metric over the runs (lower middle for an even count). */
export function medians(runs: Record<string, number>[]): Record<string, number> {
  if (runs.length === 0) throw new Error('no Lighthouse runs to summarise');
  const mid = Math.floor((runs.length - 1) / 2);
  return Object.fromEntries(
    Object.keys(runs[0]!).map((k) => [k, runs.map((r) => r[k]!).sort((a, b) => a - b)[mid]!])
  );
}

/**
 * Budgets the medians break: none means the page passes. No tolerance: the
 * job page's slow mode (the island re-painting the heading after its bundle,
 * which put the post-hydration fetches on the LCP path) is gone since the
 * island keeps the server article (ssr/mount.tsx), so the medians sit well
 * under the budgets and a real regression shows up as one.
 */
export function judge(measured: Record<string, number>, limits: Record<string, number>): string[] {
  const over: string[] = [];
  for (const [k, limit] of Object.entries(limits)) {
    const v = measured[k];
    if (v === undefined || !Number.isFinite(v)) over.push(`${k}: not measured vs budget ${limit}`);
    else if (k === 'performance' ? v < limit : v > limit) over.push(`${k}: ${v} vs budget ${limit}`);
  }
  return over;
}
