import { test as base } from '@playwright/test';

export { expect } from '@playwright/test';

/** Header the local Functions add to every edge-cache key (E2E_CACHE_NS_HEADER). */
export const CACHE_NS_HEADER = 'x-e2e-cache-ns';

/**
 * Every test gets its own edge-cache namespace: pages and API requests made
 * from the test's browser and request contexts carry the test id, so tests
 * running in parallel never see each other's cached pages.
 */
export const test = base.extend({
  extraHTTPHeaders: async ({ extraHTTPHeaders }, use, testInfo) => {
    await use({ ...(extraHTTPHeaders ?? {}), [CACHE_NS_HEADER]: testInfo.testId });
  },
});
