// Server-rendered listing pages: /<type>/<slug>/ for every listing type
// (jobs, scholarships, tenders, deals, funding).
//
// Detail URLs used to be client-only shells (static/_redirects rewrote
// /jobs/* to /job/ and so on), so crawlers saw one generic page canonicalised
// to the shell. This handler fetches the listing from the discovery API and
// fills the same shell with the real title, description, canonical, Open
// Graph/Twitter tags, JSON-LD (JobPosting for jobs, BreadcrumbList for all)
// and the article itself. The snapshot is embedded as JSON so the React
// island renders identical content on its first pass (no skeleton, no shift).
//
// Status codes (with noindex): unknown slug → 404 (the site 404 page); API 410
// or a listing whose deadline has passed → 410, still showing the closed
// listing; API outage → 503 with the client-side shell so visitors still get
// the page and crawlers retry later. A listing reached under another type's
// prefix, or by canonical id, 301s to its one canonical URL. So does a
// listing merged into another copy of the same opening: the API answers its
// slug with a 301 to the survivor (apps/api/cmd redirectToSurvivor), the
// subrequest follows it, and the survivor's slug differs from the one asked
// for. A survivor that has closed answers 410, as above.

import { kindRoute, type ListingKind } from '../../ui/app/src/utils/opportunityHref';
import { apiGet, cacheNamespace, isPreviewHost, serverNow, siteUrl, type Env } from './env';
import {
  buildBreadcrumbs,
  buildJobPosting,
  buildMeta,
  cleanTitle,
  headTags,
  isExpired,
  jsonForScript,
  renderArticle,
  type JobSnapshot,
} from './job-page';
import { sanitizeDescription } from './sanitize';
import { withoutContact } from '../../ui/app/src/utils/postListing';
import { buildId, stylesheetPreload } from './build';

export { buildId };
import { JOB_LIST, serveIsland } from './lists';

const HTML = 'text/html; charset=utf-8';
const CACHE_OK = 'public, max-age=300, s-maxage=600, stale-while-revalidate=3600';
const CACHE_GONE = 'public, max-age=300, s-maxage=600';

// Head tags the shell carries that the job page replaces.
const SHELL_HEAD =
  'head > title, head > meta[name="description"], head > meta[name="robots"], head > meta[property^="og:"], head > meta[name^="twitter:"], head > link[rel="canonical"]';

/** Detail shell path and mount id per type (layouts/<shell>/single.html). */
const SHELLS: Record<ListingKind, { path: string; mount: string }> = {
  job: { path: '/job/', mount: '#mount-job-detail' },
  scholarship: { path: '/scholarship/', mount: '#mount-scholarship-detail' },
  tender: { path: '/tender/', mount: '#mount-tender-detail' },
  deal: { path: '/deal/', mount: '#mount-deal-detail' },
  funding: { path: '/funding-detail/', mount: '#mount-funding-detail' },
};

export function detailHandler(kind: ListingKind): PagesFunction<Env, 'path'> {
  return (ctx) => handle(ctx, kind);
}

async function handle(ctx: Ctx, pageKind: ListingKind): Promise<Response> {
  const { request, env } = ctx;
  if (request.method !== 'GET' && request.method !== 'HEAD') return ctx.next();
  const url = new URL(request.url);
  const segs = ((ctx.params.path as string[] | undefined) ?? []).filter(Boolean);

  // /<type>/ itself: the list page, first page server-rendered. Its shell is
  // fetched by the normalised path: for /jobs/%2e/ the runtime hands us
  // /jobs/, but ctx.next() would apply _redirects to the raw path and serve
  // the detail shell.
  if (segs.length === 0) {
    return serveIsland(ctx as never, JOB_LIST, () =>
      ctx.env.ASSETS.fetch(new Request(new URL(url.pathname, url), request))
    );
  }
  if (segs.length !== 1) return notFound(ctx, url, pageKind);
  const slug = safeDecode(segs[0]!);
  if (slug.length > 300 || /[\s<>"]/.test(slug)) return notFound(ctx, url, pageKind);

  if (!url.pathname.endsWith('/')) {
    return redirect(`${url.pathname}/${url.search}`, 301);
  }

  const cache = (caches as unknown as { default: Cache }).default;
  // The rendered page references the build's hashed /app/assets/*; key the
  // edge cache by build, so a deploy never serves HTML pointing at the
  // previous build's (now missing) bundles.
  const shellInfo = SHELLS[pageKind];
  const shell = await ctx.env.ASSETS.fetch(new Request(new URL(shellInfo.path, url), { method: 'GET' }));
  const shellText = shell.ok ? await shell.text() : '';
  const cacheKey = new Request(
    `${url.origin}${url.pathname}?__build=${encodeURIComponent(buildId(shellText))}${cacheNamespace(env, request)}`,
    { method: 'GET' }
  );
  const cached = await cache.match(cacheKey);
  if (cached) return withPreviewNoindex(cached, url);

  let res: Response;
  try {
    res = await apiGet(env, `/api/opportunities/${encodeURIComponent(slug)}`);
  } catch {
    return unavailable(ctx, url, pageKind);
  }
  if (res.status === 404 || res.status === 410) {
    return finish(ctx, cacheKey, await notFound(ctx, url, pageKind, res.status), url);
  }
  if (!res.ok) return unavailable(ctx, url, pageKind);

  let snap: JobSnapshot;
  try {
    snap = (await res.json()) as JobSnapshot;
  } catch {
    return unavailable(ctx, url, pageKind);
  }
  if (!snap || !snap.slug) return finish(ctx, cacheKey, await notFound(ctx, url, pageKind), url);
  // Posts carry no contact details (seekers apply on the page); older rows
  // may still hold contact attributes: none reaches the HTML or JSON-LD.
  snap = withoutContact(snap);
  const route = kindRoute(snap.kind);
  // One URL per listing: wrong type prefix, canonical id, another spelling,
  // or a merged duplicate (its API answer is the survivor's record).
  if (snap.slug !== slug || route.kind !== pageKind) {
    return redirect(`/${route.prefix}/${encodeURIComponent(snap.slug)}/`, 301);
  }

  // A malformed field from the API (wrong type, odd date) must not 500 the
  // page: serve the shell, which renders client-side, with a 503 for crawlers.
  let head: string;
  let article: string;
  let expired: boolean;
  try {
    const now = serverNow(env);
    const site = siteUrl(env);
    const canonical = `${site}/${route.prefix}/${encodeURIComponent(snap.slug)}/`;
    expired = isExpired(snap, now);
    const description = await sanitizeDescription(snap.description_html || snap.description);
    const meta = buildMeta(snap, canonical);
    const posting =
      expired || route.kind !== 'job'
        ? null
        : buildJobPosting(snap, { url: canonical, descriptionHtml: description, now, siteUrl: site });
    const crumbs = buildBreadcrumbs(site, cleanTitle(snap), canonical, route.kind, snap);
    // The client renders the sanitised description too.
    const embedded = { ...snap, description, description_html: undefined };
    article = renderArticle(snap, description, now);

    head =
      headTags(meta, { noindex: expired }) +
      (posting ? `<script type="application/ld+json">${jsonForScript(posting)}</script>` : '') +
      `<script type="application/ld+json">${jsonForScript(crumbs)}</script>` +
      `<script type="application/json" id="opportunity-snapshot">${jsonForScript(embedded)}</script>`;
  } catch (err) {
    console.error('detail: could not render the job page', snap.slug, err);
    return unavailable(ctx, url, pageKind);
  }

  if (!shellText) return unavailable(ctx, url, pageKind);

  const page = new HTMLRewriter()
    .on(SHELL_HEAD, { element: (el) => void el.remove() })
    .on('head', { element: (el) => void el.append(head, { html: true }) })
    .on(shellInfo.mount, { element: (el) => void el.setInnerContent(article, { html: true }) })
    .transform(new Response(shellText, { headers: { 'Content-Type': HTML } }));

  const headers = new Headers({ 'Content-Type': HTML, 'Cache-Control': expired ? CACHE_GONE : CACHE_OK });
  const preload = stylesheetPreload(shellText);
  if (preload) headers.append('Link', preload);
  if (expired) headers.set('X-Robots-Tag', 'noindex');
  const out = new Response(page.body, { status: expired ? 410 : 200, headers });
  return finish(ctx, cacheKey, out, url);
}

type Ctx = EventContext<Env, 'path', Record<string, unknown>>;

/** Store in the edge cache (in the background) and return. */
async function finish(ctx: Ctx, key: Request, res: Response, url: URL): Promise<Response> {
  if (ctx.request.method === 'GET') {
    ctx.waitUntil((caches as unknown as { default: Cache }).default.put(key, res.clone()));
  }
  return withPreviewNoindex(res, url);
}

export async function notFound(ctx: Ctx, url: URL, _kind: ListingKind, status = 404): Promise<Response> {
  const page = await ctx.env.ASSETS.fetch(new Request(new URL('/404.html', url), { method: 'GET' }));
  const body = new HTMLRewriter()
    .on('head > meta[name="robots"], head > link[rel="canonical"]', { element: (el) => void el.remove() })
    .on('head', {
      element: (el) => void el.append('<meta name="robots" content="noindex">', { html: true }),
    })
    .transform(page).body;
  return new Response(body, {
    status,
    headers: { 'Content-Type': HTML, 'Cache-Control': CACHE_GONE, 'X-Robots-Tag': 'noindex' },
  });
}

/** API down: the client-side shell still works; crawlers are told to come back. */
async function unavailable(ctx: Ctx, url: URL, kind: ListingKind): Promise<Response> {
  const shell = await ctx.env.ASSETS.fetch(
    new Request(new URL(SHELLS[kind].path, url), { method: 'GET' })
  );
  return withPreviewNoindex(
    new Response(shell.body, {
      status: 503,
      headers: {
        'Content-Type': HTML,
        'Cache-Control': 'no-store',
        'Retry-After': '120',
        'X-Robots-Tag': 'noindex',
      },
    }),
    url
  );
}

function redirect(location: string, status: 301 | 302): Response {
  return new Response(null, {
    status,
    headers: { Location: location, 'Cache-Control': 'public, max-age=3600' },
  });
}

function withPreviewNoindex(res: Response, url: URL): Response {
  if (!isPreviewHost(url)) return res;
  const out = new Response(res.body, res);
  out.headers.set('X-Robots-Tag', 'noindex');
  return out;
}

function safeDecode(s: string): string {
  try {
    return decodeURIComponent(s);
  } catch {
    return s;
  }
}


