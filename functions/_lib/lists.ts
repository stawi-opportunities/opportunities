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
import { decodeEntities, jsonForScript } from './job-page';
import { buildId, islandSearch, stylesheetPreload } from './build';
import type { IslandEnv, Need, Rendered } from '../../ui/app/src/ssr/entry';

const CACHE = 'public, max-age=60, s-maxage=120, stale-while-revalidate=600';

type Ctx = EventContext<Env, string, Record<string, unknown>>;

export interface IslandSpec {
  /** Mount element id in the Hugo shell, e.g. "mount-job-list". */
  mountId: string;
  needs: (env: IslandEnv) => Need[];
  render: (env: IslandEnv, data: unknown[]) => Rendered;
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
  const fallback = () => preview(new Response(text, shell), url);

  // Keyed by build (cached HTML must never outlive the bundles it
  // references) and only by the query params the islands read, so utm_*
  // and other noise share one cached page.
  const cache = (caches as unknown as { default: Cache }).default;
  const search = islandSearch(url);
  const key = new Request(
    `${url.origin}${url.pathname}${search}${search ? '&' : '?'}__build=${encodeURIComponent(buildId(text))}${cacheNamespace(ctx.env, request)}`,
    { method: 'GET' }
  );
  const hit = await cache.match(key);
  if (hit) return preview(hit, url);

  const dataset = mountDataset(text, spec.mountId);
  if (!dataset) {
    console.error(`serveIsland: no #${spec.mountId} in the shell`);
    return fallback();
  }
  const env: IslandEnv = { pathname: url.pathname, search, dataset };

  let rendered: Rendered;
  let heading: { title: string; crumb: string } | null = null;
  let empty = false;
  let shared = false;
  try {
    const needs = spec.needs(env);
    if (needs.length === 0) return fallback();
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
    empty = shared ? spec.page!.empty(data) : false;
  } catch (err) {
    console.error('serveIsland: falling back to the static shell', err);
    return fallback();
  }

  const shellTitle = text.match(/<title>([^<]*)<\/title>/)?.[1];
  const title = heading && shellTitle ? decodeEntities(shellTitle).replace(/^[^·]+/, `${heading.title} `) : '';
  const canonical = shared ? spec.page!.canonical(url, siteUrl(ctx.env)) : '';
  const page = new HTMLRewriter()
    // Shared shells (category): the page's own URL, not the shell's.
    .on('head > link[rel="canonical"]', { element: (el) => void (canonical && el.setAttribute('href', canonical)) })
    .on('head > meta[property="og:url"]', { element: (el) => void (canonical && el.setAttribute('content', canonical)) })
    .on('head > meta[name="robots"]', { element: (el) => void (empty && el.setAttribute('content', 'noindex, follow')) })
    // The rows are in the HTML: the "list needs JavaScript" note is wrong now.
    .on('noscript[data-nojs-note]', { element: (el) => void el.remove() })
    // The island no longer fetches its first page, so drop the preload.
    .on('head > link[rel="preload"][as="fetch"]', { element: (el) => void el.remove() })
    .on(`#${spec.mountId}`, { element: (el) => void el.setInnerContent(rendered.html, { html: true }) })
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
  if (empty) headers.set('X-Robots-Tag', 'noindex');
  const out = new Response(page.body, { status: empty ? 404 : 200, headers });
  if (request.method === 'GET') ctx.waitUntil(cache.put(key, out.clone()));
  return preview(out, url);
}

function preview(res: Response, url: URL): Response {
  if (!isPreviewHost(url)) return res;
  const out = new Response(res.body, res);
  out.headers.set('X-Robots-Tag', 'noindex');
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
