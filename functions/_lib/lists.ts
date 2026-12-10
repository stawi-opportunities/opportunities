// Server-rendered list pages: the first page of /jobs/ (and every listing
// type's list), /categories/<slug>/ and /l/<cc>/. The static Hugo page is
// the shell; the island inside it is rendered here with the real component
// (ui/app/src/ssr/render.tsx) and the data it would have fetched, and the
// query state is embedded so the browser's first render reuses it. The
// rows (the LCP element on phones) are therefore in the HTML, crawlable,
// and nothing moves when the island mounts.
//
// Anything unexpected (API error, missing mount) serves the static shell
// unchanged: the island then fetches client-side as before.

import { apiGet, cacheNamespace, isPreviewHost, siteUrl, type Env } from './env';
import { decodeEntities, escapeHtml, jsonForScript } from './job-page';
import {
  buildId,
  forVisitor,
  NEAR_PROBE,
  visitorCacheKey,
  isEmptyList,
  isListVariant,
  islandSearch,
  nearCacheKey,
  stylesheetPreload,
  visitorNear,
} from './build';
import type { IslandEnv, Need, Rendered } from '../../ui/app/src/ssr/entry';

const CACHE = 'public, max-age=60, s-maxage=120, stale-while-revalidate=600';

type Ctx = EventContext<Env, string, Record<string, unknown>>;

export interface IslandSpec {
  /** Mount element id in the Hugo shell, e.g. "mount-job-list". */
  mountId: string;
  needs: (env: IslandEnv) => Need[];
  render: (env: IslandEnv, data: unknown[]) => Rendered;
  /** Query params that pick a distinct, indexable list (part of its canonical), not a variant. */
  indexParams?: readonly string[];
  /**
   * Pages whose shell serves many URLs (the category shell): the page's own
   * canonical URL, and whether it has anything to show. Empty answers 404
   * with noindex, so an unknown slug is never a soft 404.
   */
  page?: {
    /** Only these shells (e.g. the any-slug category shell, not a curated page). */
    applies: (env: IslandEnv) => boolean;
    canonical: (url: URL, site: string) => string;
    empty: (data: unknown[]) => boolean;
  };
}

/** data-* attributes of the mount element, as an HTMLElement.dataset would hold them. */
export function mountDataset(html: string, mountId: string): Record<string, string> | null {
  const tag = html.match(new RegExp(`<div\\b[^>]*?\\bid=("?)${mountId}\\1(?=[\\s>])[^>]*>`));
  if (!tag) return null;
  const out: Record<string, string> = {};
  for (const m of tag[0].matchAll(/\sdata-([a-z0-9-]+)=(?:"([^"]*)"|'([^']*)'|([^\s>]+))/g)) {
    const key = m[1]!.replace(/-([a-z0-9])/g, (_, c: string) => c.toUpperCase());
    out[key] = decodeEntities(m[2] ?? m[3] ?? m[4] ?? '');
  }
  return out;
}

export async function serveIsland(
  ctx: Ctx,
  spec: IslandSpec,
  /** The static shell; defaults to ctx.next() (static file after _redirects). */
  loadShell: () => Promise<Response> = () => ctx.next()
): Promise<Response> {
  const { request } = ctx;
  if (request.method !== 'GET' && request.method !== 'HEAD') return ctx.next();
  const url = new URL(request.url);

  const shell = await loadShell();
  if (!shell.ok || !(shell.headers.get('content-type') ?? '').includes('text/html')) return shell;
  const text = await shell.text();
  const fallback = () => preview(new Response(text, shell), url, spec.indexParams);

  const search = islandSearch(url);
  const dataset = mountDataset(text, spec.mountId);
  if (!dataset) {
    console.error(`serveIsland: no #${spec.mountId} in the shell`);
    return fallback();
  }
  // The default listing is ordered by the visitor's country, then Africa
  // (the API's near parameter). The island reads it from data-near, so the
  // browser's own requests (later pages, refetches) keep the same order.
  const near = visitorNear(request);
  if (near) dataset.near = near;
  const env: IslandEnv = { pathname: url.pathname, search, dataset };
  let needs: Need[];
  try {
    needs = spec.needs(env);
  } catch (err) {
    console.error('serveIsland: falling back to the static shell', err);
    return fallback();
  }
  if (needs.length === 0) return fallback();
  // A page is ordered by the visitor when its request would carry near for
  // an African visitor (the default listing). A visitor outside Africa gets
  // that page in the generic order, which an African visitor does not see
  // at the same URL: it is visitor-ordered too, under the generic bucket.
  let ordered = !!nearCacheKey(needs[0]?.params);
  if (!ordered && !near) {
    try {
      ordered = !!nearCacheKey(spec.needs({ ...env, dataset: { ...dataset, near: NEAR_PROBE } })[0]?.params);
    } catch {
      ordered = false;
    }
  }
  const nearKey = visitorCacheKey(ordered, near);

  // Keyed by build (cached HTML must never outlive the bundles it
  // references), by the visitor bucket when the order depends on it, and
  // only by the query params the islands read, so utm_* and other noise
  // share one cached page.
  const cache = (caches as unknown as { default: Cache }).default;
  const key = new Request(
    `${url.origin}${url.pathname}${search}${search ? '&' : '?'}__build=${encodeURIComponent(buildId(text))}${nearKey}${cacheNamespace(ctx.env, request)}`,
    { method: 'GET' }
  );
  const hit = await cache.match(key);
  if (hit) return preview(forVisitor(hit, nearKey), url, spec.indexParams);

  let rendered: Rendered;
  let heading: { title: string; crumb: string } | null = null;
  let empty = false;
  let shared = false;
  try {
    const data = await Promise.all(
      needs.map(async (n) => {
        const res = await apiGet(ctx.env, `${n.path}?${new URLSearchParams(n.params)}`);
        if (!res.ok) throw new Error(`${n.path}: HTTP ${res.status}`);
        return res.json();
      })
    );
    rendered = spec.render(env, data);
    heading = listingHeading(env);
    shared = !!spec.page?.applies(env);
    // Shared shell with nothing to show (unknown slug): a real 404. Any other
    // empty list is a thin page: 200, but kept out of the index.
    empty = shared ? spec.page!.empty(data) : isEmptyList(data[0]);
  } catch (err) {
    console.error('serveIsland: falling back to the static shell', err);
    return fallback();
  }

  const shellTitle = text.match(/<title>([^<]*)<\/title>/)?.[1];
  const title = heading && shellTitle ? decodeEntities(shellTitle).replace(/^[^·]+/, `${heading.title} `) : '';
  const canonical = shared ? spec.page!.canonical(url, siteUrl(ctx.env)) : '';
  // A noindex shell (the any-slug category template) carries no canonical of
  // its own: the served page gets one for the URL it answers.
  const shellHasCanonical = /<link\b[^>]*\brel="?canonical"?/.test(text);
  const page = new HTMLRewriter()
    // Shared shells (category): the page's own URL, not the shell's.
    .on('head > link[rel="canonical"]', { element: (el) => void (canonical && el.setAttribute('href', canonical)) })
    .on('head', {
      element: (el) =>
        void (canonical && !shellHasCanonical && el.append(`<link rel="canonical" href="${escapeHtml(canonical)}">`, { html: true })),
    })
    .on('head > meta[property="og:url"]', { element: (el) => void (canonical && el.setAttribute('content', canonical)) })
    .on('head > meta[name="robots"]', { element: (el) => void (empty && el.setAttribute('content', 'noindex, follow')) })
    // The rows are in the HTML: the "list needs JavaScript" note is wrong now.
    .on('noscript[data-nojs-note]', { element: (el) => void el.remove() })
    // The island no longer fetches its first page, so drop the preload.
    .on('head > link[rel="preload"][as="fetch"]', { element: (el) => void el.remove() })
    .on(`#${spec.mountId}`, {
      element: (el) => {
        el.setInnerContent(rendered.html, { html: true });
        // The browser island orders its own requests by the same visitor country.
        // Only on a page cached per bucket, and only an African bucket.
        if (near && nearKey) el.setAttribute('data-near', near);
      },
    })
    // Category pages: the real name in the h1, breadcrumb and <title>.
    .on('[data-listing-title]', { element: (el) => void (heading && el.setInnerContent(heading.title)) })
    .on('nav[aria-label="Breadcrumb"] [aria-current="page"]', {
      element: (el) => void (heading?.crumb && el.setInnerContent(heading.crumb)),
    })
    .on('head > title', { element: (el) => void (title && el.setInnerContent(title)) })
    .on('body', {
      element: (el) =>
        void el.append(
          `<script type="application/json" id="ssr-state-${spec.mountId}">${jsonForScript(rendered.state)}</script>`,
          { html: true }
        ),
    })
    .transform(new Response(text, shell));

  const headers = new Headers(shell.headers);
  const preload = stylesheetPreload(text);
  if (preload) headers.append('Link', preload);
  headers.set('Content-Type', 'text/html; charset=utf-8');
  headers.set('Cache-Control', CACHE);
  headers.delete('Content-Length');
  // An empty list is kept out of the index until it has listings (the cached
  // copy carries the header, and expires with it). Only a shared shell's
  // empty page (an unknown category slug) is a 404.
  const notFound = empty && shared;
  if (empty) headers.set('X-Robots-Tag', notFound ? 'noindex' : 'noindex, follow');
  const out = new Response(page.body, { status: notFound ? 404 : 200, headers });
  // The cached copy stays public (caches.default stores nothing private);
  // the visitor gets a private one when the order is theirs.
  if (request.method === 'GET') ctx.waitUntil(cache.put(key, out.clone()));
  return preview(forVisitor(out, nearKey), url, spec.indexParams);
}

/** Robots for the response: previews never indexed; list variants noindex, follow. */
function preview(res: Response, url: URL, indexed?: readonly string[]): Response {
  const robots = isPreviewHost(url) ? 'noindex' : isListVariant(url, indexed) ? 'noindex, follow' : '';
  if (!robots) return res;
  const out = new Response(res.body, res);
  out.headers.set('X-Robots-Tag', robots);
  return out;
}

// Specs for the three list islands.
import {
  categoryNeeds,
  jobListNeeds,
  listingHeading,
  renderCategory,
  renderJobList,
  renderShard,
  shardNeeds,
} from '../../ui/app/src/ssr/entry';

export const JOB_LIST: IslandSpec = { mountId: 'mount-listing', needs: jobListNeeds, render: renderJobList };
export const CATEGORY: IslandSpec = {
  mountId: 'mount-listing',
  needs: categoryNeeds,
  render: renderCategory,
  // ?kind= is a different list with its own canonical (below), not a variant.
  indexParams: ['kind'],
  page: {
    // The shell for any /categories/<slug>/; curated pages keep their own canonical.
    applies: (env) => !!env.dataset.categoryFromPath,
    // Lowercase slug, trailing slash; ?kind= picks a different list, so it stays.
    canonical: (url, site) => {
      const kind = url.searchParams.get('kind');
      return `${site}${url.pathname.toLowerCase().replace(/\/?$/, '/')}${kind ? `?kind=${encodeURIComponent(kind)}` : ''}`;
    },
    // No listing in this category (an unknown or retired slug): a real 404.
    empty: (data) => {
      const first = data[0] as { total?: number; results?: unknown[] } | undefined;
      return !first || (!(first.total ?? 0) && !(first.results?.length ?? 0));
    },
  },
};
export const SHARD: IslandSpec = { mountId: 'mount-listing', needs: shardNeeds, render: renderShard };
