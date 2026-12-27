// Cloudflare Worker entry point for the Opportunities site.
//
// Static pages, headers and redirects come from the Hugo build in the ASSETS
// binding. The server-rendered listings, sitemaps and canonical redirect still
// live in functions/ (written for Cloudflare Pages); this file runs them with a
// small EventContext shim, so Pages can stay deployed until the cutover and the
// same code serves both.
//
// Routing mirrors the Pages file layout:
//   /                        -> functions/index.ts
//   /jobs/<path...>          -> functions/jobs/[[path]].ts
//   /categories/<path...>    -> functions/categories/[[path]].ts
//   /deals/<path...>         -> functions/deals/[[path]].ts
//   /funding/<path...>       -> functions/funding/[[path]].ts
//   /l/<path...>             -> functions/l/[[path]].ts
//   /scholarships/<path...>  -> functions/scholarships/[[path]].ts
//   /tenders/<path...>       -> functions/tenders/[[path]].ts
//   /search, /search/        -> functions/search/index.ts
//   /sitemap.xml             -> functions/sitemap.xml.ts
//   /sitemaps/jobs/<n>.xml   -> functions/sitemaps/jobs/[page].ts
//   /visitor.json            -> functions/visitor.json.ts
// Everything else is served from ASSETS, after the _middleware canonical
// redirect (www -> apex). Paths _routes.json excludes (hashed build output,
// static media) skip the middleware and go straight to ASSETS, as on Pages. ASSETS answers go through cacheSafe (cache.ts): a
// miss or HTML under a hashed path is never cached as immutable.

import { onRequest as middleware } from '../functions/_middleware';
import { onRequest as categories } from '../functions/categories/[[path]]';
import { onRequest as deals } from '../functions/deals/[[path]]';
import { onRequest as funding } from '../functions/funding/[[path]]';
import { onRequest as home } from '../functions/index';
import { onRequest as jobs } from '../functions/jobs/[[path]]';
import { onRequest as l } from '../functions/l/[[path]]';
import { onRequest as scholarships } from '../functions/scholarships/[[path]]';
import { onRequest as search } from '../functions/search/index';
import { onRequest as tenders } from '../functions/tenders/[[path]]';
import { onRequestGet as sitemapChunk } from '../functions/sitemaps/jobs/[page]';
import { onRequestGet as sitemapIndex } from '../functions/sitemap.xml';
import { onRequestGet as visitor } from '../functions/visitor.json';
import type { Env } from '../functions/_lib/env';
import { cacheSafe, permanentSlashRedirect } from './cache';
import { proxyCheckout } from './pay';
import { excludedFromFunctions } from './routes';

type WorkerEnv = Env & { ASSETS: Fetcher };

/** The subset of Pages' EventContext the handlers use. */
interface ShimCtx {
  request: Request;
  env: WorkerEnv;
  params: Record<string, string | string[]>;
  data: Record<string, unknown>;
  next: () => Promise<Response>;
  waitUntil: (promise: Promise<unknown>) => void;
  passThroughOnException: () => void;
  functionPath: string;
}

type Handler = (ctx: ShimCtx) => Response | Promise<Response>;

/** [[path]] routes: prefix -> handler, with the rest of the path in params.path. */
const CATCH_ALL: Array<[RegExp, Handler]> = [
  [/^\/jobs(?:\/(.*))?$/, jobs as unknown as Handler],
  [/^\/categories(?:\/(.*))?$/, categories as unknown as Handler],
  [/^\/deals(?:\/(.*))?$/, deals as unknown as Handler],
  [/^\/funding(?:\/(.*))?$/, funding as unknown as Handler],
  [/^\/l(?:\/(.*))?$/, l as unknown as Handler],
  [/^\/scholarships(?:\/(.*))?$/, scholarships as unknown as Handler],
  [/^\/tenders(?:\/(.*))?$/, tenders as unknown as Handler],
];

const SITEMAP_CHUNK = /^\/sitemaps\/jobs\/([^/]+)$/;
/** A static answer: cache headers fixed (cache.ts), slash redirects permanent. */
async function fromAssets(request: Request, env: WorkerEnv): Promise<Response> {
  return cacheSafe(permanentSlashRedirect(await env.ASSETS.fetch(request), request.url));
}

const SEARCH = /^\/search\/?$/;


export default {
  async fetch(request: Request, env: WorkerEnv, ctx: ExecutionContext): Promise<Response> {
    const url = new URL(request.url);
    if (excludedFromFunctions(url.pathname)) return fromAssets(request, env);

    const makeCtx = (params: ShimCtx['params'], next: () => Promise<Response>): ShimCtx => ({
      request,
      env,
      params,
      data: {},
      next,
      waitUntil: (promise) => ctx.waitUntil(promise),
      passThroughOnException: () => ctx.passThroughOnException(),
      functionPath: url.pathname,
    });

    // Pages runs _middleware before every Function; next() continues to the
    // Function or the static asset.
    const res = await (middleware as unknown as Handler)(makeCtx({}, () => route(request, env, url, makeCtx)));
    return res instanceof Response ? res : fromAssets(request, env);
  },
};

async function route(
  request: Request,
  env: WorkerEnv,
  url: URL,
  makeCtx: (params: ShimCtx['params'], next: () => Promise<Response>) => ShimCtx
): Promise<Response> {
  // Every static answer, whether a Function passes through to it or not.
  const asset = () => fromAssets(request, env);

  // Hosted checkout on the product domain (e.g. /pay/c/{ref} -> checkout's
  // /c/{ref}). Runs after _middleware's canonical host redirect and before
  // the site's own pages.
  const proxied = await proxyCheckout(request, env);
  if (proxied) return proxied;

  if (url.pathname === '/') return (await (home as unknown as Handler)(makeCtx({}, asset))) ?? asset();

  for (const [re, handler] of CATCH_ALL) {
    const m = url.pathname.match(re);
    if (!m) continue;
    const path = (m[1] ?? '').split('/').filter(Boolean);
    return (await handler(makeCtx({ path }, asset))) ?? asset();
  }

  if (SEARCH.test(url.pathname)) {
    return (await (search as unknown as Handler)(makeCtx({}, asset))) ?? asset();
  }

  if (url.pathname === '/sitemap.xml') {
    return (await (sitemapIndex as unknown as Handler)(makeCtx({}, asset))) ?? asset();
  }

  if (url.pathname === '/visitor.json') return (visitor as unknown as Handler)(makeCtx({}, asset));

  const chunk = url.pathname.match(SITEMAP_CHUNK);
  if (chunk) {
    return (await (sitemapChunk as unknown as Handler)(makeCtx({ page: chunk[1]! }, asset))) ?? asset();
  }

  return asset();
}
