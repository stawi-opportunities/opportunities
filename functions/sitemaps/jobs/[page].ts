// /sitemaps/jobs/<n>.xml: one chunk of listing URLs (see _lib/sitemap.ts).
import { cacheNamespace, siteUrl, type Env } from '../../_lib/env';
import {
  BudgetExceeded,
  cacheStartStore,
  chunkEntries,
  chunkTotal,
  urlsetXml,
  XML_HEADERS,
} from '../../_lib/sitemap';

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
    if (n > (await chunkTotal(ctx.env))) return new Response('Not found', { status: 404 });
    const entries = await chunkEntries(ctx.env, n, cacheStartStore(url.origin, ns));
    const res = new Response(urlsetXml(siteUrl(ctx.env), entries), { headers: XML_HEADERS });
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
