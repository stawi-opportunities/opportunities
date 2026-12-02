// /sitemaps/jobs/<n>.xml: one chunk of listing URLs (see _lib/sitemap.ts).
import { cacheNamespace, siteUrl, type Env } from '../../_lib/env';
import { BudgetExceeded, cacheStartStore, chunkEntries, chunkTotal, urlsetXml, XML_HEADERS } from '../../_lib/sitemap';

export const onRequestGet: PagesFunction<Env, 'page'> = async (ctx) => {
  const m = String(ctx.params.page).match(/^([1-9]\d{0,4})\.xml$/);
  if (!m) return new Response('Not found', { status: 404 });
  const n = Number(m[1]);
  const url = new URL(ctx.request.url);

  const cache = (caches as unknown as { default: Cache }).default;
  const ns = cacheNamespace(ctx.env, ctx.request);
  const key = new Request(`${new URL(`/sitemaps/jobs/${n}.xml`, url)}?${ns}`);
  const hit = await cache.match(key);
  if (hit) return hit;

  try {
    // The cheap total (limit=1) turns away chunks past the end before any
    // walk, so a request for chunk 99999 cannot spend the walk budget.
    if (n > (await chunkTotal(ctx.env))) return notFound();
    const entries = await chunkEntries(ctx.env, n, cacheStartStore(url.origin, ns));
    if (entries === null) return notFound(); // the feed shrank since the total
    const body = urlsetXml(siteUrl(ctx.env), entries);
    if (entries.length === 0) {
      // An empty chunk means the feed had nothing for it this time; serve it
      // but do not pin it in the cache for an hour.
      return new Response(body, { headers: { ...XML_HEADERS, 'Cache-Control': 'no-store' } });
    }
    const res = new Response(body, { headers: XML_HEADERS });
    ctx.waitUntil(cache.put(key, res.clone()));
    return res;
  } catch (e) {
    // Walk budget spent (progress is cached, so a retry gets further) or API error.
    return new Response('Sitemap temporarily unavailable', {
      status: 503,
      headers: {
        'Retry-After': e instanceof BudgetExceeded ? '30' : '300',
        'Cache-Control': 'no-store',
      },
    });
  }
};

function notFound(): Response {
  return new Response('Not found', { status: 404, headers: { 'Cache-Control': 'no-store' } });
}
