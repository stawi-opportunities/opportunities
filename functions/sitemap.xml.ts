// /sitemap.xml: sitemap index (Hugo pages + job chunks). Cached an hour.
import { siteUrl, type Env } from './_lib/env';
import { chunkCount, indexXml, jobTotal, XML_HEADERS } from './_lib/sitemap';

export const onRequestGet: PagesFunction<Env> = async (ctx) => {
  const cache = (caches as unknown as { default: Cache }).default;
  const key = new Request(new URL('/sitemap.xml', ctx.request.url).toString());
  const hit = await cache.match(key);
  if (hit) return hit;

  let chunks: number;
  try {
    chunks = chunkCount(await jobTotal(ctx.env));
  } catch {
    // API down: still advertise the page sitemap and the first job chunk, but
    // do not cache the degraded index.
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
