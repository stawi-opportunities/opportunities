// The home page: the static Hugo page with the visitor's fresh jobs already
// in it. The API's pool of recent jobs for the visitor's country is cached at
// the edge; the pick is drawn from it after the cache, per request, so every
// visit shows different jobs and nothing is swapped once it is on screen.
//
// The page streams: everything above the jobs (the head and the hero) is
// written at once, and the jobs section and what follows it when the API has
// answered. When the API is slow or down the section keeps its loading state
// and the island fetches in the browser.

import { drawFresh, freshParams, renderHome } from '../../ui/app/src/ssr/entry';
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

  const parts = splitAtMount(text);
  if (!parts) {
    console.error(`serveHome: no #${HOME_MOUNT} in the shell`);
    return ctx.next();
  }

  const country = homeCountry(request);
  const { readable, writable } = new TransformStream<Uint8Array, Uint8Array>();
  ctx.waitUntil(writePage(writable, parts, country, freshJobs(env, request, country)));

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
  return new Response(readable, { status: 200, headers });
}

/** The shell cut around the jobs section: what is before the mount's opening
 *  tag, what is inside the mount, and what starts at its closing tag. */
export interface ShellParts {
  before: string;
  inside: string;
  after: string;
}

/** Null when the page has no mount, or it never closes. */
export function splitAtMount(html: string): ShellParts | null {
  const open = new RegExp(`<div id="?${HOME_MOUNT}"?>`).exec(html);
  if (!open) return null;
  const start = open.index + open[0].length;
  const tags = /<div\b|<\/div>/g;
  tags.lastIndex = start;
  let depth = 1;
  for (let m = tags.exec(html); m; m = tags.exec(html)) {
    depth += m[0] === '</div>' ? -1 : 1;
    if (depth === 0) {
      return { before: html.slice(0, open.index), inside: html.slice(start, m.index), after: html.slice(m.index) };
    }
  }
  return null;
}

type Rendered = { html: string; state: unknown };

/**
 * Writes the page in two pieces, the second once `jobs` has settled. (An
 * HTMLRewriter handler that awaits holds back the output before it too.)
 */
export async function writePage(
  to: WritableStream<Uint8Array>,
  { before, inside, after }: ShellParts,
  country: string,
  jobs: Promise<Rendered | null>
): Promise<void> {
  const writer = to.getWriter();
  const enc = new TextEncoder();
  try {
    // The island's own requests ask for the same country.
    const attr = country ? ` data-country="${country}"` : '';
    await writer.write(enc.encode(`${before}<div id="${HOME_MOUNT}"${attr}>`));
    const rendered = await jobs;
    if (!rendered) {
      await writer.write(enc.encode(inside + after));
    } else {
      const script = `<script type="application/json" id="ssr-state-${HOME_MOUNT}">${jsonForScript(rendered.state)}</script>`;
      const end = after.lastIndexOf('</body>');
      const tail = end < 0 ? after + script : after.slice(0, end) + script + after.slice(end);
      await writer.write(enc.encode(rendered.html + tail));
    }
    await writer.close();
  } catch (err) {
    // The visitor left before the page was written.
    await writer.abort(err).catch(() => undefined);
  }
}

/** The rendered section, or null when there is nothing to put in the HTML. */
async function freshJobs(env: Env, request: Request, country: string): Promise<Rendered | null> {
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
    });
    if (!draw.sections.length) return null;
    return renderHome({ pathname: '/', search: '', dataset: country ? { country } : {} }, draw);
  } catch (err) {
    console.error('serveHome: the jobs are left to the browser', err);
    return null;
  }
}
