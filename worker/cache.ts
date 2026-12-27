// Cache-Control for what the Worker serves from the ASSETS binding.
//
// _headers marks hashed build output (/app/assets/*, /ats/assets/*, ...)
// immutable for a year. Workers static assets apply those rules to every
// answer under the path, including the 404 page served for a missing file
// and an HTML rewrite, so a browser or the edge would keep the wrong body for
// a year under that hashed URL. Pages never cached such answers; this keeps
// it that way on the Worker.

/**
 * `res` with Cache-Control fixed: an error answer (4xx/5xx) is never stored,
 * and `immutable` only stays on a real 200 asset that is not HTML. Everything
 * else (200 pages with their revalidate default, redirects, 304s) is
 * returned unchanged.
 */
export function cacheSafe(res: Response): Response {
  const cc = res.headers.get('Cache-Control') ?? '';
  const type = res.headers.get('Content-Type') ?? '';
  const isError = res.status >= 400;
  const wrongImmutable =
    /\bimmutable\b/i.test(cc) &&
    res.status !== 304 &&
    // A range request's 206 is the same asset as the 200.
    ((res.status !== 200 && res.status !== 206) || type.toLowerCase().includes('text/html'));
  if (!isError && !wrongImmutable) return res;
  if (cc === 'no-store') return res;
  const out = new Response(res.body, res);
  out.headers.set('Cache-Control', 'no-store');
  return out;
}

/**
 * Workers static assets canonicalise /about to /about/ (and drop index.html
 * or .html) with a 307. These are permanent, as they were on Pages (308): a
 * 308 lets browsers and search engines remember the canonical URL, and
 * keeps the method like a 307. Any other 307 is returned unchanged.
 */
export function permanentSlashRedirect(res: Response, requestUrl: string): Response {
  if (res.status !== 307) return res;
  const location = res.headers.get('Location');
  if (!location) return res;
  const from = new URL(requestUrl);
  const to = new URL(location, from);
  if (to.origin !== from.origin || to.search !== from.search) return res;
  const p = from.pathname;
  const canonical =
    to.pathname === `${p}/` ||
    (p.endsWith('/index.html') && to.pathname === p.slice(0, -'index.html'.length)) ||
    (p.endsWith('.html') && to.pathname === p.slice(0, -'.html'.length)) ||
    (p.endsWith('.html') && to.pathname === `${p.slice(0, -'.html'.length)}/`);
  if (!canonical) return res;
  return new Response(null, { status: 308, headers: res.headers });
}
