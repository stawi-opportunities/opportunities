// The home page's "Fresh jobs": a random pick from the pools of recent jobs
// the API returns (GET /api/feed?fresh=1, apps/api/cmd/fresh.go), drawn anew
// on every visit. Pure functions with the random source and the clock passed
// in: the page Function draws for the first HTML, the browser for later ones.
// Relative imports only: the Functions bundle this file.
import type { FeedResponse, FeedTier, SearchResult } from '../types/search';
import { isClosed } from './deadline';

/** Jobs shown. */
export const FRESH_SLOTS = 8;
/** A job older than this is never called fresh (freshMaxAge in the API). */
export const FRESH_MAX_AGE_DAYS = 14;
/** Jobs asked for per pool. */
export const FRESH_POOL = 60;
/** Most jobs one employer gets, even when little else is left. */
const PER_EMPLOYER = 2;
const DAY = 86_400_000;

/** The request both the server and the browser make for the pools. */
export function freshParams(country: string | undefined) {
  return { fresh: 1, tier_limit: FRESH_POOL, country: country || undefined } as const;
}

export interface FreshSection {
  /** local: the visitor's country; regional: its region; global: anywhere. */
  tier: 'local' | 'regional' | 'global';
  /** The API's name for the region ("South Asia"). */
  label: string;
  jobs: SearchResult[];
}

export interface FreshDraw {
  /** When it was drawn (epoch ms): dates are shown as of this moment, so
   *  server and browser render the same words. */
  at: number;
  /** The visitor's country (ISO-2), '' when unknown. */
  country: string;
  sections: FreshSection[];
}

export interface DrawOptions {
  /** Uniform in [0, 1), like Math.random. */
  random: () => number;
  now: number;
  /** jobKey of the jobs the last visits showed: avoided while others exist. */
  seen?: ReadonlySet<string>;
}

/** A short stand-in for a listing in the "seen" list: the end of its slug. */
export function jobKey(job: Pick<SearchResult, 'slug' | 'id'>): string {
  return (job.slug || job.id)
    .toLowerCase()
    .replace(/[^a-z0-9]/g, '')
    .slice(-8);
}

/** Posted (or first seen) inside the age limit, and still open. */
export function isFresh(job: SearchResult, now: number): boolean {
  const posted = Date.parse(job.posted_at ?? '');
  // An hour of slack for a source whose clock runs ahead.
  if (!Number.isFinite(posted) || posted > now + DAY / 24) return false;
  return now - posted <= FRESH_MAX_AGE_DAYS * DAY && !isClosed(job.deadline, now);
}

function shuffled<T>(items: readonly T[], random: () => number): T[] {
  const out = [...items];
  for (let i = out.length - 1; i > 0; i--) {
    const j = Math.floor(random() * (i + 1));
    [out[i], out[j]] = [out[j]!, out[i]!];
  }
  return out;
}

/**
 * Draws up to FRESH_SLOTS jobs: from the visitor's country first, then (only
 * when that runs short) its region, then the world. Within a pool the pick
 * prefers jobs not shown on the last visits, one per employer, of different
 * kinds of work and, outside the country, from different countries; each
 * preference gives way only when the pool has nothing else. Never an old,
 * closed or repeated job. Sections read newest first.
 */
export function drawFresh(
  feed: Pick<FeedResponse, 'context' | 'tiers'>,
  opts: DrawOptions
): FreshDraw {
  const { random, now, seen = new Set<string>() } = opts;
  // Cloudflare's XX and T1 (Tor) name no country.
  const country = (feed.context?.country ?? '').toUpperCase().replace(/^(XX|T1)$/, '');
  const used = new Set<string>();
  const employers = new Map<string, number>();
  const work = new Map<string, number>();
  const places = new Map<string, number>();
  const sections: FreshSection[] = [];
  let left = FRESH_SLOTS;

  const employerOf = (j: SearchResult) => (j.company || j.issuing_entity || j.id).toLowerCase();
  const count = (m: Map<string, number>, k: string) => (k ? (m.get(k) ?? 0) : 0);
  const bump = (m: Map<string, number>, k: string) => k && m.set(k, (m.get(k) ?? 0) + 1);

  for (const id of ['local', 'regional', 'global'] as const) {
    const tier: FeedTier | undefined = feed.tiers.find((t) => t.id === id);
    if (!tier || left === 0) continue;
    const local = id === 'local';
    const pool = shuffled(
      tier.jobs.filter(
        (j) =>
          (j.kind ?? 'job') === 'job' &&
          isFresh(j, now) &&
          // Only the visitor's own country goes under its name.
          (!country || (j.country.toUpperCase() === country) === local)
      ),
      random
    );
    const fresh = (j: SearchResult) => !seen.has(jobKey(j));
    const newEmployer = (j: SearchResult) => count(employers, employerOf(j)) === 0;
    const passes: ((j: SearchResult) => boolean)[] = [
      (j) =>
        fresh(j) &&
        newEmployer(j) &&
        count(work, j.category) === 0 &&
        (local || count(places, j.country) === 0),
      (j) => fresh(j) && newEmployer(j) && (local || count(places, j.country) < 2),
      (j) => fresh(j) && newEmployer(j),
      newEmployer,
      (j) => count(employers, employerOf(j)) < PER_EMPLOYER,
    ];
    const picked: SearchResult[] = [];
    for (const ok of passes) {
      for (const j of pool) {
        if (left === 0) break;
        if (used.has(j.id) || !ok(j)) continue;
        used.add(j.id);
        bump(employers, employerOf(j));
        bump(work, j.category);
        bump(places, j.country);
        picked.push(j);
        left--;
      }
    }
    if (!picked.length) continue;
    picked.sort((a, b) => Date.parse(b.posted_at!) - Date.parse(a.posted_at!));
    sections.push({ tier: id, label: tier.label, jobs: picked });
  }
  return { at: now, country, sections };
}

// ---- What the last visits showed. A session cookie, not session storage,
// because the first HTML already carries the pick: the server has to know
// what to leave out, or the page would have to swap jobs after it is shown.
// It holds the ends of public listing slugs and nothing about the visitor.

export const SEEN_COOKIE = 'fresh_jobs';
/** Three visits' worth: a pool of 60 goes round without repeats. */
const SEEN_MAX = FRESH_SLOTS * 3;

/** The jobKeys in a Cookie header (or document.cookie). */
export function readSeen(cookies: string | null | undefined): string[] {
  const m = (cookies ?? '').match(new RegExp(`(?:^|;\\s*)${SEEN_COOKIE}=([a-z0-9.]*)`));
  return m ? m[1]!.split('.').filter(Boolean).slice(0, SEEN_MAX) : [];
}

/** The cookie to set once `draw` is on screen. */
export function seenCookie(draw: FreshDraw, previous: readonly string[], secure: boolean): string {
  const keys = [...draw.sections.flatMap((s) => s.jobs.map(jobKey)), ...previous];
  const value = [...new Set(keys)].slice(0, SEEN_MAX).join('.');
  return `${SEEN_COOKIE}=${value}; path=/; SameSite=Lax${secure ? '; Secure' : ''}`;
}
