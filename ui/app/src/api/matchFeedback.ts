import { authRuntime } from '@/auth/runtime';

// Match feedback ("Good match" / "Not for me") — apps/matching
// /me/match-feedback. The UI ships before the backend on Cloudflare Pages,
// so every caller first learns whether the endpoint exists: a 404 (or any
// answer that is not the expected shape) means "not deployed yet" and the
// buttons stay hidden.

export type MatchVote = 'good' | 'not_for_me';

export type NotForMeReason =
  | 'wrong_level'
  | 'wrong_field'
  | 'wrong_location'
  | 'pay'
  | 'already_applied'
  | 'other';

export const NOT_FOR_ME_REASONS: { id: NotForMeReason; label: string }[] = [
  { id: 'wrong_level', label: 'Wrong level' },
  { id: 'wrong_field', label: 'Wrong field' },
  { id: 'wrong_location', label: 'Wrong location' },
  { id: 'pay', label: 'Pay' },
  { id: 'already_applied', label: 'Already applied' },
  { id: 'other', label: 'Other' },
];

/** Longest "other" text the server keeps. */
export const REASON_TEXT_MAX = 140;

export interface MatchFeedback {
  opportunity_id: string;
  vote: MatchVote;
  reason?: NotForMeReason | '';
  reason_text?: string;
  updated_at?: string;
}

export interface FeedbackSource {
  source: 'shortlist' | 'listing';
}

export interface PutFeedbackResult {
  feedback: MatchFeedback | null;
  avoid_countries: string[];
  avoid_changed: boolean;
}

const BASE = '/matching/me/match-feedback';

function isNotFound(err: unknown): boolean {
  const code =
    err && typeof err === 'object' && 'code' in err ? String((err as { code: unknown }).code) : '';
  const msg = err instanceof Error ? err.message : String(err);
  return code === 'API_NOT_FOUND' || /^API 404\b/.test(msg);
}

/** Thrown by the write calls when the endpoint is not deployed (404 on the route). */
export class FeedbackUnavailableError extends Error {
  constructor() {
    super('match_feedback_unavailable');
    this.name = 'FeedbackUnavailableError';
  }
}

export interface FeedbackLookup {
  /**
   * true: the endpoint answered. false: it is not deployed (404) or answered
   * in an unexpected shape. null: a transient failure (network, 5xx, auth),
   * so a later lookup may try again.
   */
  available: boolean | null;
  items: Record<string, MatchFeedback>;
}

/**
 * GET /matching/me/match-feedback?ids=… — the seeker's votes on these
 * listings. Never throws: a 404 reads as "not deployed" and any other
 * failure as "unknown", and either way the buttons are not shown.
 */
export async function fetchMatchFeedback(ids: string[]): Promise<FeedbackLookup> {
  const unique = Array.from(new Set(ids.filter(Boolean))).slice(0, 100);
  const qs = unique.length ? `?ids=${unique.map(encodeURIComponent).join(',')}` : '';
  try {
    const res = await authRuntime().fetch<unknown>(`${BASE}${qs}`);
    const items =
      res && typeof res === 'object' && 'items' in res ? (res as { items: unknown }).items : null;
    if (!items || typeof items !== 'object' || Array.isArray(items)) {
      return { available: false, items: {} };
    }
    return { available: true, items: items as Record<string, MatchFeedback> };
  } catch (err) {
    return { available: isNotFound(err) ? false : null, items: {} };
  }
}

/** PUT /matching/me/match-feedback/{id} — record a vote (last vote wins). */
export async function putMatchFeedback(
  opportunityId: string,
  body: { vote: MatchVote; reason?: NotForMeReason; reason_text?: string } & FeedbackSource
): Promise<PutFeedbackResult> {
  try {
    const res = await authRuntime().fetch<PutFeedbackResult>(
      `${BASE}/${encodeURIComponent(opportunityId)}`,
      {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      }
    );
    return {
      feedback: res?.feedback ?? null,
      avoid_countries: res?.avoid_countries ?? [],
      avoid_changed: Boolean(res?.avoid_changed),
    };
  } catch (err) {
    if (isNotFound(err) && !/listing_not_found/.test(String((err as Error)?.message))) {
      throw new FeedbackUnavailableError();
    }
    throw err;
  }
}

/** DELETE /matching/me/match-feedback/{id} — clear the vote (undo). */
export async function clearMatchFeedback(opportunityId: string): Promise<void> {
  await authRuntime().fetch(`${BASE}/${encodeURIComponent(opportunityId)}`, { method: 'DELETE' });
}
