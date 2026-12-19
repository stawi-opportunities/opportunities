// The home page: the static Hugo page with the visitor's fresh jobs already
// in it. The API's pool of recent jobs for the visitor's country is cached at
// the edge; the pick is drawn from it after the cache, per request, so every
// visit shows different jobs and nothing is swapped once it is on screen.
//
// The page streams: the head and the hero go out at once, and only the jobs
// section waits for the API. When the API is slow or down the section keeps
// its loading state and the island fetches in the browser.

import { drawFresh, freshParams, readSeen, renderHome } from '../../ui/app/src/ssr/entry';
import { stylesheetPreload } from './build';
import { apiGet, isPreviewHost, serverNow, type Env } from './env';
import { jsonForScript } from './job-page';

type Ctx = EventContext<Env, string, Record<string, unknown>>;

export const HOME_MOUNT = 'mount-home-live-jobs';
/** How long the first HTML waits for the jobs before leaving them to the browser. */
const POOL_TIMEOUT_MS = 2500;

/**
 * The country the visitor connects from (Cloudflare's CF-IPCountry), or
 * ?country=XX to look at another one. '' when unknown (XX, or T1 for Tor).
 * Never the browser's language.
 */
export function homeCountry(request: Request): string {
  const asked = new URL(request.url).searchParams.get('country');
  for (const raw of [asked, request.headers.get('cf-ipcountry')]) {
    const cc = (raw ?? '').trim().toUpperCase();
    if (/^[A-Z]{2}$/.test(cc) && cc !== 'XX') return cc;
  }
  return '';
}

/**
 * The random source of one draw: Math.random, or in tests (E2E_SEED) a fixed
 * sequence, the seed named by the request's x-e2e-seed header when it has one.
 */
export function randomSource(env: Env, request: Request): () => number {
  if (!env.E2E_SEED) return Math.random;
  let a = Number(request.headers.get('x-e2e-seed') ?? env.E2E_SEED) >>> 0;
  return () => {
    // mulberry32
    a = (a + 0x6d2b79f5) >>> 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

export async function serveHome(ctx: Ctx): Promise<Response> {
  const { request, env } = ctx;
  if (request.method !== 'GET') return ctx.next();
  const url = new URL(request.url);
  // Without the request's conditional headers: a 304 for the shell would keep
  // the last visit's jobs on screen.
  const shell = await env.ASSETS.fetch(new Request(`${url.origin}/`, { headers: { Accept: 'text/html' } }));
  if (!shell.ok || !(shell.headers.get('content-type') ?? '').includes('text/html')) return ctx.next();
  const text = await shell.text();

  const country = homeCountry(request);
  const jobs = freshJobs(env, request, country);

  const page = new HTMLRewriter()
    .on(`#${HOME_MOUNT}`, {
      async element(el) {
        // The island's own requests ask for the same country.
        if (country) el.setAttribute('data-country', country);
        const rendered = await jobs;
        if (rendered) el.setInnerContent(rendered.html, { html: true });
      },
    })
    .on('body', {
      async element(el) {
        const rendered = await jobs;
        if (!rendered) return;
        el.append(
          `<script type="application/json" id="ssr-state-${HOME_MOUNT}">${jsonForScript(rendered.state)}</script>`,
          { html: true }
        );
      },
    })
    .transform(new Response(text, shell));

  const headers = new Headers(shell.headers);
  const preload = stylesheetPreload(text);
  if (preload) headers.append('Link', preload);
  headers.set('Content-Type', 'text/html; charset=utf-8');
  // Each response is one visitor's pick: never shared, and asked for again on
  // every load. Going back to the page still shows what was there.
  headers.set('Cache-Control', 'private, no-cache');
  headers.delete('ETag');
  headers.delete('Last-Modified');
  headers.delete('Content-Length');
  if (isPreviewHost(url)) headers.set('X-Robots-Tag', 'noindex');
  return new Response(page.body, { status: 200, headers });
}

/** The rendered section, or null when there is nothing to put in the HTML. */
async function freshJobs(env: Env, request: Request, country: string) {
  try {
    const params = new URLSearchParams();
    // XX says unknown: left out, the API would answer for this request's
    // connection, and the edge would keep that country's jobs for everyone.
    for (const [k, v] of Object.entries(freshParams(country || 'XX'))) if (v !== undefined) params.set(k, String(v));
    // Keyed by its URL at the edge (apiGet), so one pool serves a country.
    const res = await apiGet(env, `/api/feed?${params}`, POOL_TIMEOUT_MS);
    if (!res.ok) throw new Error(`/api/feed: HTTP ${res.status}`);
    const draw = drawFresh(await res.json(), {
      random: randomSource(env, request),
      now: serverNow(env),
      seen: new Set(readSeen(request.headers.get('cookie'))),
    });
    if (!draw.sections.length) return null;
    return renderHome({ pathname: '/', search: '', dataset: country ? { country } : {} }, draw);
  } catch (err) {
    console.error('serveHome: the jobs are left to the browser', err);
    return null;
  }
}
