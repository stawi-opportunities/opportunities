import type { Page, Route } from '@playwright/test';
// eslint-disable-next-line @typescript-eslint/ban-ts-comment
// @ts-ignore -- plain ESM fixture module shared with the fixture API server
import { route as fixtureRoute } from '../fixtures/data.mjs';

export const API = 'https://api.stawi.org';
export const ISSUER = 'https://oauth2.stawi.org';

const DISCOVERY = {
  issuer: 'https://stawi.org',
  authorization_endpoint: `${ISSUER}/oauth2/auth`,
  token_endpoint: `${ISSUER}/oauth2/token`,
  jwks_uri: `${ISSUER}/.well-known/jwks.json`,
  end_session_endpoint: `${ISSUER}/oauth2/sessions/logout`,
  response_types_supported: ['code'],
  code_challenge_methods_supported: ['S256'],
};

/**
 * Hermetic browser: the discovery API answers from fixtures, the OIDC issuer
 * answers discovery (signed-out visitor), and every other third-party host
 * (fonts, analytics, images) is cut off so runs never touch the network.
 * Returns the list of API URLs the page requested.
 */
export async function mockBackends(
  page: Page,
  opts: { feedOverride?: (url: URL) => unknown } = {}
): Promise<string[]> {
  const apiCalls: string[] = [];
  await page.route(
    (url) => !isSite(url),
    async (r: Route) => {
      const url = new URL(r.request().url());
      if (url.origin === API) {
        apiCalls.push(url.pathname + url.search);
        if (r.request().method() === 'OPTIONS') return r.fulfill({ status: 204, headers: cors() });
        if (opts.feedOverride && url.pathname.endsWith('/api/feed')) {
          return r.fulfill({ status: 200, headers: cors(), json: opts.feedOverride(url) });
        }
        if (url.pathname.startsWith('/opportunities/')) {
          const { status, body, headers } = fixtureRoute(url.pathname, url.searchParams);
          return r.fulfill({ status, headers: { ...cors(), ...headers }, json: body });
        }
        // The ATS (Connect) before a test mocks it: an unknown procedure is a
        // 404, as from a backend without that RPC (e.g. free posts not shipped).
        if (url.pathname.startsWith('/ats/')) {
          return r.fulfill({ status: 404, headers: cors(), body: '404 page not found' });
        }
        // Candidate APIs (/matching, /profile): signed-out visitors get 401.
        return r.fulfill({ status: 401, headers: cors(), json: { error: 'unauthenticated' } });
      }
      if (url.origin === ISSUER && url.pathname === '/.well-known/openid-configuration') {
        return r.fulfill({ status: 200, headers: cors(), json: DISCOVERY });
      }
      if (url.origin === ISSUER && url.pathname === '/oauth2/auth') {
        return r.fulfill({
          status: 200,
          contentType: 'text/html',
          body: '<!doctype html><title>Hydra login (stub)</title><h1>Hydra login (stub)</h1>',
        });
      }
      if (url.hostname === 'fonts.googleapis.com') {
        return r.fulfill({ status: 200, contentType: 'text/css', body: '' });
      }
      return r.abort();
    }
  );
  // The fixtures' visitor is in Kenya; worldwide.spec.ts asks the Worker itself.
  await page.route('**/visitor.json', (r) => r.fulfill({ json: { country: 'KE' } }));
  return apiCalls;
}

const SITE = process.env.BASE_URL && URL.canParse(process.env.BASE_URL) ? new URL(process.env.BASE_URL).origin : '';

/** The site under test (local wrangler, or BASE_URL for a preview deploy). */
function isSite(url: URL): boolean {
  if (SITE && url.origin === SITE) return true;
  return url.hostname === '127.0.0.1' || url.hostname === 'localhost';
}

function cors() {
  return {
    'access-control-allow-origin': '*',
    'access-control-allow-headers': '*',
    'access-control-allow-methods': 'GET, POST, PUT, DELETE, OPTIONS',
  };
}

/** Wait until the island in `#mountId` has mounted (main.tsx sets the flag). */
export async function islandReady(page: Page, mountId: string): Promise<void> {
  await page.locator(`#${mountId}[data-island-ready]`).waitFor({ state: 'attached' });
}

/** Page loads and /visitor.json carry the visitor's country, as Cloudflare adds it. */
export async function visitFrom(page: Page, cc: string) {
  await page.route(
    (u) => /^(127\.0\.0\.1|localhost)$/.test(u.hostname),
    (r) =>
      r.request().isNavigationRequest() || r.request().url().endsWith('/visitor.json')
        ? r.continue({ headers: { ...r.request().headers(), 'cf-ipcountry': cc } })
        : r.fallback()
  );
}
