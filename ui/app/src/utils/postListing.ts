/**
 * Listings people apply to on Stawi CV itself: Stawi CV Hire jobs
 * (attributes.apply_channel = "stawi_hire") and jobs posted for free by
 * households and small businesses ("stawi_post"). Their apply link is the
 * job page's own #apply panel (ApplyToJob), never an outside site; posts
 * carry no contact details. Shared by the job page island and the Pages
 * Function that server-renders it (functions/_lib/job-page.ts), so both
 * draw the same page.
 */
import { applyCopy } from '../apply/copy';

export const POST_APPLY_CHANNEL = 'stawi_post';
export const HIRE_APPLY_CHANNEL = 'stawi_hire';

type WithAttributes = {
  id?: string;
  attributes?: Record<string, unknown> | null;
  issuing_entity?: string;
};

export function isPostListing(snap: WithAttributes | null | undefined): boolean {
  return snap?.attributes?.apply_channel === POST_APPLY_CHANNEL;
}

/** True when seekers apply on the job page (#apply) rather than elsewhere. */
export function appliesInSite(snap: WithAttributes | null | undefined): boolean {
  const ch = snap?.attributes?.apply_channel;
  return ch === POST_APPLY_CHANNEL || ch === HIRE_APPLY_CHANNEL;
}

/** The ATS job id ApplyToJob takes (the listing id is the same id). */
export function atsJobId(snap: WithAttributes): string {
  const v = snap.attributes?.ats_job_id;
  return typeof v === 'string' && v ? v : (snap.id ?? '');
}

/** "Posted by a household" or "Posted by <business>". */
export function posterLine(snap: WithAttributes): string {
  const name = (snap.issuing_entity ?? '').trim();
  if (snap.attributes?.poster === 'household' || !name) return applyCopy('post.household');
  return applyCopy('post.business', { name });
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
