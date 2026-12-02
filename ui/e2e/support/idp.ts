import type { Page, Route } from '@playwright/test';
import { ISSUER } from './mock';

/**
 * A stand-in for Hydra so tests can sign in through the real
 * @stawi/auth-runtime code path: authorize redirects straight back with a
 * code, and the token endpoint returns an (unsigned) JWT carrying `roles`.
 * The runtime decodes but does not verify tokens in the browser; the APIs
 * do, and they are mocked too.
 */
export async function mockIdp(page: Page, opts: { roles?: string[]; sub?: string } = {}) {
  const claims = {
    sub: opts.sub ?? 'prof_e2e_recruiter',
    email: 'recruiter@example.com',
    roles: opts.roles ?? [],
    iss: ISSUER,
    exp: Math.floor(Date.now() / 1000) + 3600,
  };
  const jwt = (body: object) =>
    `${b64({ alg: 'none', typ: 'JWT' })}.${b64(body)}.sig`;
  await page.route(`${ISSUER}/oauth2/auth**`, async (r: Route) => {
    const u = new URL(r.request().url());
    const back = new URL(u.searchParams.get('redirect_uri')!);
    back.searchParams.set('code', 'e2e-code');
    back.searchParams.set('state', u.searchParams.get('state')!);
    await r.fulfill({ status: 302, headers: { location: back.toString() } });
  });
  await page.route(`${ISSUER}/oauth2/token`, async (r: Route) => {
    if (r.request().method() === 'OPTIONS') return r.fulfill({ status: 204, headers: cors() });
    await r.fulfill({
      status: 200,
      headers: cors(),
      json: {
        access_token: jwt(claims),
        id_token: jwt(claims),
        refresh_token: 'e2e-refresh',
        token_type: 'Bearer',
        expires_in: 3600,
      },
    });
  });
}

function b64(o: object) {
  return Buffer.from(JSON.stringify(o)).toString('base64url');
}

function cors() {
  return {
    'access-control-allow-origin': '*',
    'access-control-allow-headers': '*',
    'access-control-allow-methods': 'GET, POST, OPTIONS',
  };
}
