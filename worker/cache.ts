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
    (res.status !== 200 || type.toLowerCase().includes('text/html'));
  if (!isError && !wrongImmutable) return res;
  if (cc === 'no-store') return res;
  const out = new Response(res.body, res);
  out.headers.set('Cache-Control', 'no-store');
  return out;
}
