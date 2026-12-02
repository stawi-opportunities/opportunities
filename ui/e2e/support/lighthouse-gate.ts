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

/**
 * How far a paint metric may sit over its budget: one simulated round trip.
 *
 * Simulated throttling (Lantern) replays an unthrottled load on a model of
 * the slow network. Which requests and script tasks it puts on the paint's
 * critical path depends on what happened before the paint in that fast real
 * load, and on a fast machine that is a race: whether a script ran, or a
 * connection was opened, a few ms before or after first paint. Each side of
 * the race adds or drops whole round trips, so the same build measures in
 * steps of about one RTT (54 CI medians for the job page on code that did
 * not touch it: clusters at ~2125, ~2275 and ~2440-2590 ms). A median removes
 * run-to-run noise on one machine but not this step, which tracks the runner.
 * One RTT of tolerance absorbs it. The cost is honest and bounded: a page may
 * pass up to 150 ms over its budget, never more, and such a pass is reported
 * (console and test annotation) so creeping up to the line is seen. Budgets
 * themselves are unchanged.
 */
export const PAINT_TOLERANCE_MS = MOBILE_THROTTLING.rttMs;
const PAINT_METRICS = new Set(['largest-contentful-paint', 'first-contentful-paint']);

/** Median per metric over the runs (lower middle for an even count). */
export function medians(runs: Record<string, number>[]): Record<string, number> {
  if (runs.length === 0) throw new Error('no Lighthouse runs to summarise');
  const mid = Math.floor((runs.length - 1) / 2);
  return Object.fromEntries(
    Object.keys(runs[0]!).map((k) => [k, runs.map((r) => r[k]!).sort((a, b) => a - b)[mid]!])
  );
}

export type Verdict = {
  /** Metrics over budget (beyond any tolerance): these fail the gate. */
  over: string[];
  /** Paint metrics over budget but within one round trip: reported only. */
  marginal: string[];
};

export function judge(measured: Record<string, number>, limits: Record<string, number>): Verdict {
  const over: string[] = [];
  const marginal: string[] = [];
  for (const [k, limit] of Object.entries(limits)) {
    const v = measured[k];
    if (v === undefined || !Number.isFinite(v)) {
      over.push(`${k}: not measured vs budget ${limit}`);
      continue;
    }
    if (k === 'performance') {
      if (v < limit) over.push(`${k}: ${v} vs budget ${limit}`);
      continue;
    }
    if (v <= limit) continue;
    if (PAINT_METRICS.has(k) && v <= limit + PAINT_TOLERANCE_MS) {
      marginal.push(`${k}: ${Math.round(v)} vs budget ${limit} (within the ${PAINT_TOLERANCE_MS} ms simulation step)`);
    } else {
      over.push(`${k}: ${v} vs budget ${limit}`);
    }
  }
  return { over, marginal };
}
