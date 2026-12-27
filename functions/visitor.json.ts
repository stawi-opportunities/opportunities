import { visitorNear } from './_lib/build';

/**
 * GET /visitor.json: the visitor's country as Cloudflare sees it, for the
 * pages that are the same file for everyone (onboarding, post a job, home).
 * {"country":"DE"}, or "" when it is unknown. Private: it must never be
 * shared between visitors.
 */
export const onRequestGet: PagesFunction = ({ request }) =>
  new Response(JSON.stringify({ country: visitorNear(request) }), {
    headers: {
      'Content-Type': 'application/json; charset=utf-8',
      'Cache-Control': 'private, max-age=600',
      'X-Robots-Tag': 'noindex',
    },
  });
