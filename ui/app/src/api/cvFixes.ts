import { authRuntime } from '@/auth/runtime';

/** One "do this first" improvement for the seeker's CV. */
export interface CVFix {
  id: string;
  title: string;
  /** high | medium | low */
  impact?: string;
  /** ats | keywords | impact | role_fit | clarity */
  category?: string;
  why?: string;
  /** Words or phrases to add. */
  suggestions?: string[];
  /** Suggested wording; absent when none was made. */
  rewrite?: string;
}

/**
 * GET /me/cv/fixes. The server applies the free-plan limit: without an
 * active plan `fixes` holds only the first fix and `locked_count` the rest.
 */
export interface CVFixes {
  present: boolean;
  /** The latest CV's fixes are still being worked out: ask again shortly. */
  pending?: boolean;
  paid: boolean;
  cv_version: number;
  total: number;
  locked_count: number;
  fixes: CVFix[];
}

/** The seeker's latest CV fixes; null when unavailable (not deployed, or failed). */
export async function fetchCVFixes(): Promise<CVFixes | null> {
  try {
    const body = await authRuntime().fetch<Partial<CVFixes>>('/matching/me/cv/fixes');
    return {
      present: Boolean(body.present),
      pending: Boolean(body.pending),
      paid: Boolean(body.paid),
      cv_version: body.cv_version ?? 0,
      total: body.total ?? 0,
      locked_count: body.locked_count ?? 0,
      fixes: Array.isArray(body.fixes) ? body.fixes : [],
    };
  } catch {
    return null;
  }
}
