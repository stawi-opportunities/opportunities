import { defineConfig, devices } from '@playwright/test';
// @ts-ignore -- plain ESM fixture module
import { NOW } from './fixtures/data.mjs';

// Browser e2e against the built site (ui/public, `make ui-build`) served by
// the site's Worker under `wrangler dev` (wrangler.jsonc), so _redirects,
// _headers and the Functions behave as on Cloudflare. The discovery API is mocked: in the browser with
// Playwright routes (support/mock.ts), server-side with fixture-api.mjs.
// Chrome is the system install (CHROME=/path overrides), as in
// deployment.manifests-platform/tests/e2e; no browser download.
// The fixtures' clock: the job page renders its dates at this time, as the
// tests fix the browser's clock to it (page.clock).
const FIXTURE_NOW: number = NOW;
const PORT = Number(process.env.E2E_PORT || 8788);
const API_PORT = Number(process.env.FIXTURE_API_PORT || 8790);
// wrangler's inspector defaults to 9229, which parallel checkouts also grab.
const INSPECTOR_PORT = Number(process.env.E2E_INSPECTOR_PORT || PORT + 1000);
export const BASE_URL = process.env.BASE_URL || `http://127.0.0.1:${PORT}`;
const external = Boolean(process.env.BASE_URL);

export default defineConfig({
  testDir: './tests',
  timeout: 30_000,
  expect: {
    timeout: 10_000,
    toHaveScreenshot: { maxDiffPixelRatio: 0.001, animations: 'disabled', caret: 'hide' },
  },
  snapshotPathTemplate: '{testDir}/../visual-baseline/{projectName}/{arg}{ext}',
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  // Locally, Chrome aborts in-flight requests with ERR_NETWORK_CHANGED whenever a
  // host interface changes (container veth churn on the dev box; see
  // deployment.manifests-platform/tests/e2e/login-email-otp.sh). CI has no such
  // churn and runs without retries, so a real flake still fails there.
  retries: process.env.CI ? 0 : 1,
  reporter: process.env.CI ? [['list'], ['html', { open: 'never' }]] : 'list',
  use: {
    baseURL: BASE_URL,
    trace: 'retain-on-failure',
    // VISUAL=1 runs inside the pinned Playwright image (make ui-visual), whose
    // bundled Chromium renders identically on every machine.
    launchOptions: process.env.VISUAL
      ? {}
      : { executablePath: process.env.CHROME || '/usr/bin/google-chrome' },
  },
  projects: [
    { name: 'desktop', use: { ...devices['Desktop Chrome'], viewport: { width: 1440, height: 900 } } },
    {
      name: 'mobile',
      use: {
        ...devices['Pixel 7'],
        viewport: { width: 390, height: 844 },
        userAgent: devices['Pixel 7'].userAgent,
      },
    },
  ],
  webServer: external
    ? undefined
    : [
        {
          command: `node fixture-api.mjs`,
          url: `http://127.0.0.1:${API_PORT}/__hits`,
          env: { FIXTURE_API_PORT: String(API_PORT) },
          // Never reuse: another checkout's server on the same port would be
          // tested instead of this build. Pick free ports with E2E_PORT/FIXTURE_API_PORT.
          reuseExistingServer: false,
        },
        {
          // The site's Worker (wrangler.jsonc: worker/index.ts with the Hugo build
          // as static assets and the Functions behind it), run from the repo root.
          // Fresh state every run: the Functions' edge cache (Cache API) persists
          // in wrangler's state dir, and a stale cached page would hide a change.
          command: `node -e "require('fs').rmSync('ui/e2e/.wrangler-state',{recursive:true,force:true})" && ui/e2e/node_modules/.bin/wrangler dev --config wrangler.jsonc --persist-to ui/e2e/.wrangler-state --port ${PORT} --inspector-port ${INSPECTOR_PORT} --ip 127.0.0.1 --var JOBS_API_URL:http://127.0.0.1:${API_PORT}/opportunities --var SITE_URL:https://stawicv.com --var SITEMAP_FEED_LIMIT:2 --var E2E_CACHE_NS_HEADER:x-e2e-cache-ns --var E2E_NOW:${FIXTURE_NOW} --var E2E_SEED:7`,
          url: `${BASE_URL}/`,
          cwd: '../..',
          env: { WRANGLER_SEND_METRICS: 'false' },
          timeout: 60_000,
          // Never reuse: another checkout's server on the same port would be
          // tested instead of this build. Pick free ports with E2E_PORT/FIXTURE_API_PORT.
          reuseExistingServer: false,
        },
      ],
});
