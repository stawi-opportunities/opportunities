/**
 * Listings people posted for free on Stawi (households and small
 * businesses). The catalog marks them attributes.apply_channel =
 * "stawi_post"; seekers reach the poster by phone after signing in, never
 * through an apply link. Shared by the job page island and the Pages
 * Function that server-renders it (functions/_lib/job-page.ts), so both
 * draw the same page.
 */

export const POST_APPLY_CHANNEL = 'stawi_post';

type WithAttributes = { attributes?: Record<string, unknown> | null; issuing_entity?: string };

export function isPostListing(snap: WithAttributes | null | undefined): boolean {
  return snap?.attributes?.apply_channel === POST_APPLY_CHANNEL;
}

/** "Posted by a household" or "Posted by <business>". */
export function posterLine(snap: WithAttributes): string {
  const name = (snap.issuing_entity ?? '').trim();
  if (snap.attributes?.poster === 'household' || !name) return 'Posted by a household';
  return `Posted by ${name}`;
}

/** "As soon as possible", or "5 Dec 2026" for a start date. */
export function startLine(snap: WithAttributes): string {
  const v = snap.attributes?.start_date;
  if (typeof v !== 'string' || !/^\d{4}-\d{2}-\d{2}$/.test(v)) return 'As soon as possible';
  const d = new Date(`${v}T00:00:00Z`);
  if (Number.isNaN(d.getTime())) return 'As soon as possible';
  return d.toLocaleDateString('en-GB', {
    day: 'numeric',
    month: 'short',
    year: 'numeric',
    timeZone: 'UTC',
  });
}

/** Keys that could carry a poster's contact details (never rendered). */
const CONTACT_KEY = /phone|msisdn|whatsapp_url|tel_url|email/i;

/**
 * The listing without any contact-looking attribute. The catalog never
 * sends one on a public read; this keeps it that way if one ever leaks in
 * (the page and its embedded JSON must never carry a number).
 */
export function withoutContact<T extends WithAttributes>(snap: T): T {
  const a = snap.attributes;
  if (!a || !Object.keys(a).some((k) => CONTACT_KEY.test(k))) return snap;
  const clean: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(a)) if (!CONTACT_KEY.test(k)) clean[k] = v;
  return { ...snap, attributes: clean };
}
