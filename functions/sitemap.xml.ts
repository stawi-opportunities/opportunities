// /sitemap.xml: sitemap index (Hugo pages + listing chunks). Cached an hour.
import { cacheNamespace, siteUrl, type Env } from './_lib/env';
import { chunkTotal, indexXml, XML_HEADERS } from './_lib/sitemap';

export const onRequestGet: PagesFunction<Env> = async (ctx) => {
  const cache = (caches as unknown as { default: Cache }).default;
  const key = new Request(
    `${new URL('/sitemap.xml', ctx.request.url)}?${cacheNamespace(ctx.env, ctx.request)}`
  );
  const hit = await cache.match(key);
  if (hit) return hit;

  let chunks: number;
  try {
    chunks = await chunkTotal(ctx.env);
  } catch {
    // API down, or a feed reporting no listings (never true of the live
    // site): still advertise the page sitemap and the first listing chunk,
    // but do not cache the degraded index, so the next fetch sizes it again.
    return new Response(indexXml(siteUrl(ctx.env), 1, today()), {
      headers: { ...XML_HEADERS, 'Cache-Control': 'no-store' },
    });
  }
  const res = new Response(indexXml(siteUrl(ctx.env), chunks, today()), { headers: XML_HEADERS });
  ctx.waitUntil(cache.put(key, res.clone()));
  return res;
};

function today(): string {
  return new Date().toISOString().slice(0, 10);
}
