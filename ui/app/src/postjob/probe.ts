import { useEffect, useState } from 'react';
import { postsApi, toRpcError, type PostingConfig } from '@/api/posts';
import { useAuth } from '@/providers/AuthProvider';

/**
 * "Can people post a job here yet?" — asked once per session.
 *
 * The site deploys before the posting backend, so every way in to posting
 * stays hidden until GetPostingConfig answers enabled=true. Any other answer
 * (not signed in, 404 / unimplemented from an older backend, a network
 * error, enabled=false) counts as "not available".
 *
 * Hugo chrome (navbar, footer, home) carries the links with
 * data-post-job-link; CSS shows them only under html[data-post-job]
 * (assets/css/main.css). head.html sets that attribute before first paint:
 * for every visitor while the site opens posting (params.postingOpen marks
 * html[data-post-job-site]), else from the cached answer, so a returning
 * page does not flash. A signed-in account's "no" still hides them.
 */

export const PROBE_KEY = 'stawi.postJob';
/** A "no" is re-asked after this long (the backend may have shipped). */
export const NEGATIVE_TTL_MS = 15 * 60 * 1000;
export const HTML_FLAG = 'data-post-job';
/** Set by head.html when the site opens posting to everyone. */
export const SITE_FLAG = 'data-post-job-site';

/** Whether the site shows the entry points to visitors who are not signed in. */
export function siteOpensPosting(): boolean {
  return typeof document !== 'undefined' && document.documentElement.hasAttribute(SITE_FLAG);
}

interface Cached {
  enabled: boolean;
  at: number;
}

function readCache(now: number): boolean | null {
  try {
    const raw = sessionStorage.getItem(PROBE_KEY);
    if (!raw) return null;
    if (raw === '1') return true;
    const c = JSON.parse(raw) as Cached;
    if (typeof c?.enabled !== 'boolean' || typeof c.at !== 'number') return null;
    if (c.enabled) return true;
    return now - c.at < NEGATIVE_TTL_MS ? false : null;
  } catch {
    return null;
  }
}

function writeCache(enabled: boolean, now: number) {
  try {
    // "1" is what head.html reads before first paint.
    sessionStorage.setItem(PROBE_KEY, enabled ? '1' : JSON.stringify({ enabled, at: now }));
  } catch {
    /* storage blocked: probe again next page */
  }
}

/** Remember an answer read elsewhere (the /post-job/ page's own config). */
export function recordPosting(c: Pick<PostingConfig, 'enabled'>, now: number = Date.now()) {
  writeCache(c.enabled, now);
  applyPostingFlag(c.enabled);
}

/** Show or hide the Hugo-rendered entry points. */
export function applyPostingFlag(enabled: boolean) {
  if (typeof document === 'undefined') return;
  document.documentElement.toggleAttribute(HTML_FLAG, enabled);
}

/** Forget the answer (sign-out: back to what the site shows everyone). */
export function resetPostingProbe() {
  generation++;
  inflight = null;
  config = null;
  try {
    sessionStorage.removeItem(PROBE_KEY);
  } catch {
    /* ignore */
  }
  applyPostingFlag(siteOpensPosting());
}

/**
 * Errors that say nothing about whether this account may post (an outage,
 * a timeout, an expired token): not remembered. Only an answer, or a
 * backend without posting (not_found / unimplemented), is a "no".
 */
const TRANSIENT = new Set([
  'unavailable',
  'unauthenticated',
  'internal',
  'deadline_exceeded',
  'unknown',
  'resource_exhausted',
  'aborted',
  'canceled',
]);

let inflight: Promise<boolean> | null = null;
/** Bumped on sign-out: an answer for the previous session is dropped. */
let generation = 0;
let config: PostingConfig | null = null;

/** The full config from the last successful probe on this page, if any. */
export function lastPostingConfig(): PostingConfig | null {
  return config;
}

/**
 * Ask the backend (once per page, then from the session cache). Resolves
 * false on any failure; never throws.
 */
export function probePosting(
  fetchConfig: () => Promise<PostingConfig> = postsApi.getPostingConfig,
  now: number = Date.now()
): Promise<boolean> {
  const cached = readCache(now);
  if (cached !== null) {
    applyPostingFlag(cached);
    return Promise.resolve(cached);
  }
  if (inflight) return inflight;
  const gen = generation;
  inflight = fetchConfig().then(
    (c) => {
      if (gen !== generation) return false;
      config = c;
      writeCache(c.enabled, now);
      applyPostingFlag(c.enabled);
      return c.enabled;
    },
    (e: unknown) => {
      if (gen !== generation) return false;
      // A blip (offline, expired token) is not an answer: ask again on the
      // next page instead of remembering "no" for 15 minutes.
      const code = toRpcError(e).code;
      // Meanwhile the entry points stay as the site shows them to everyone.
      if (TRANSIENT.has(code)) {
        inflight = null;
        applyPostingFlag(siteOpensPosting());
      } else {
        writeCache(false, now);
        applyPostingFlag(false);
      }
      return false;
    }
  );
  return inflight;
}

/** Test seam. */
export function __resetProbeForTests() {
  inflight = null;
  config = null;
}

/**
 * True once posting is known to be available to the signed-in user; false
 * while unknown, signed out, or unavailable (so callers render nothing).
 */
export function usePostingEnabled(): boolean {
  const { hasSession, state } = useAuth();
  const [enabled, setEnabled] = useState(false);
  useEffect(() => {
    if (state === 'unauthenticated') {
      resetPostingProbe();
      setEnabled(false);
      return;
    }
    if (!hasSession || state !== 'authenticated') return;
    let live = true;
    void probePosting().then((on) => {
      if (live) setEnabled(on);
    });
    return () => {
      live = false;
    };
  }, [hasSession, state]);
  return enabled;
}
