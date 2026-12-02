import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { expect, test } from '../support/test';
import * as chromeLauncher from 'chrome-launcher';
import lighthouse from 'lighthouse';
import { MOBILE_THROTTLING, cpuSlowdownFor, judge, medians } from '../support/lighthouse-gate';

// Performance budget gate (LIGHTHOUSE=1; CI runs it). Mobile emulation,
// simulated slow 4G, against the same local build the e2e suite serves.
// Budgets live in lighthouse-budget.json; reports go to lighthouse-report/.
// The pass/fail rule (median of the runs, one-RTT paint tolerance) is in
// support/lighthouse-gate.ts.
const budget = JSON.parse(readFileSync(new URL('../lighthouse-budget.json', import.meta.url), 'utf8')) as {
  pages: Record<string, Record<string, number>>;
};

test.describe('lighthouse budgets', () => {
  test.skip(!process.env.LIGHTHOUSE, 'set LIGHTHOUSE=1 to run the budget gate');
  test.skip(({ viewport }) => (viewport?.width ?? 0) < 768, 'runs once (Lighthouse emulates mobile itself)');
  test.describe.configure({ mode: 'serial' });

  for (const [path, limits] of Object.entries(budget.pages)) {
    test(`${path} meets its budget`, async ({ baseURL }) => {
      test.setTimeout(300_000);
      const chrome = await chromeLauncher.launch({
        chromePath: process.env.CHROME || '/usr/bin/google-chrome',
        chromeFlags: ['--headless=new', '--no-sandbox'],
      });
      try {
        // Warm up first: production serves these pages from the edge cache, but
        // the first request here pays the Function's cold start and render
        // (CI measured a 465 ms TTFB on it, which Lighthouse turned into a
        // 2.6 s LCP). Measure the page as visitors get it.
        for (let i = 0; i < 2; i++) await fetch(`${baseURL}${path}`).then((r) => r.text());
        // Machine-independent CPU: Lighthouse's 4x slowdown assumes one
        // speed of machine, so a fast laptop looked ~400 ms quicker than CI.
        // Measure this machine's benchmarkIndex once and scale the slowdown
        // so every machine simulates the same reference device.
        const calibration = await lighthouse(`${baseURL}${path}`, {
          port: chrome.port,
          logLevel: 'error',
          onlyCategories: ['performance'],
          formFactor: 'mobile',
        });
        const benchmark = calibration!.lhr.environment.benchmarkIndex;
        const cpuSlowdownMultiplier = cpuSlowdownFor(benchmark);
        console.log(path, `benchmarkIndex ${Math.round(benchmark)} -> cpuSlowdownMultiplier ${cpuSlowdownMultiplier.toFixed(2)}`);
        const RUNS = 5;
        const runs: Record<string, number>[] = [];
        let report = '';
        for (let i = 0; i < RUNS; i++) {
          const result = await lighthouse(`${baseURL}${path}`, {
            port: chrome.port,
            output: 'html',
            logLevel: 'error',
            onlyCategories: ['performance'],
            formFactor: 'mobile',
            throttling: { ...MOBILE_THROTTLING, cpuSlowdownMultiplier },
          });
          expect(result).toBeTruthy();
          const lhr = result!.lhr;
          report = result!.report as string;
          runs.push({
            performance: lhr.categories.performance?.score ?? 0,
            'largest-contentful-paint': lhr.audits['largest-contentful-paint']?.numericValue ?? Infinity,
            'cumulative-layout-shift': lhr.audits['cumulative-layout-shift']?.numericValue ?? Infinity,
            'total-blocking-time': lhr.audits['total-blocking-time']?.numericValue ?? Infinity,
            'first-contentful-paint': lhr.audits['first-contentful-paint']?.numericValue ?? Infinity,
          });
        }
        const dir = new URL('../lighthouse-report/', import.meta.url).pathname;
        mkdirSync(dir, { recursive: true });
        writeFileSync(`${dir}${path.replace(/\W+/g, '_') || 'home'}.html`, report);

        // Median per metric: one or two noisy runs neither fail nor pass the gate.
        const measured = medians(runs);
        console.log(path, 'LCP per run', JSON.stringify(runs.map((r) => Math.round(r['largest-contentful-paint']!))));
        console.log(path, JSON.stringify(measured));
        const { over, marginal } = judge(measured, limits);
        for (const m of marginal) {
          console.log(path, 'over budget within tolerance:', m);
          test.info().annotations.push({ type: 'warning', description: `${path} ${m}` });
        }
        expect(over).toEqual([]);
      } finally {
        await chrome.kill();
      }
    });
  }
});
