// /sitemaps/jobs/<n>.xml: one chunk of job URLs (see _lib/sitemap.ts).
import { siteUrl, type Env } from '../../_lib/env';
import { chunkCount, chunkEntries, jobTotal, urlsetXml, XML_HEADERS } from '../../_lib/sitemap';

export const onRequestGet: PagesFunction<Env, 'page'> = async (ctx) => {
  const m = String(ctx.params.page).match(/^([1-9]\d{0,4})\.xml$/);
  if (!m) return new Response('Not found', { status: 404 });
  const n = Number(m[1]);

  const cache = (caches as unknown as { default: Cache }).default;
  const key = new Request(new URL(`/sitemaps/jobs/${n}.xml`, ctx.request.url).toString());
  const hit = await cache.match(key);
  if (hit) return hit;

  try {
    if (n > chunkCount(await jobTotal(ctx.env))) return new Response('Not found', { status: 404 });
    const entries = await chunkEntries(ctx.env, n);
    const res = new Response(urlsetXml(siteUrl(ctx.env), entries), { headers: XML_HEADERS });
    ctx.waitUntil(cache.put(key, res.clone()));
    return res;
  } catch {
    return new Response('Sitemap temporarily unavailable', {
      status: 503,
      headers: { 'Retry-After': '300', 'Cache-Control': 'no-store' },
    });
  }
};
