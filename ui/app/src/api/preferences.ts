import { authRuntime } from '@/auth/runtime';

// Payment currency + message language (kept on the signed-in person's own
// profile) and the active-job limit (kept on candidate_profiles), read and
// written through GET/PUT /matching/me/preferences.

/** A currency the visitor's country may pay in. */
export interface CurrencyOption {
  currency: string;
  methods: string[];
}

export interface LanguageOption {
  code: string;
  name: string;
}

export interface PendingRecommendation {
  opportunity_id: string;
  match_id?: string;
  offered_at: string;
}

export interface MePreferences {
  /** "" for none. May be a currency this country is not offered (set elsewhere). */
  preferred_currency: string;
  /** "" for none. */
  preferred_language: string;
  country: string;
  /** What the request's country may pay in, the default first. */
  currency_options: CurrencyOption[];
  language_options: LanguageOption[];
  /** The language messages are written in today ("en"). */
  messages_language: string;
  /** How many jobs the seeker may actively pursue at once (default 1). */
  active_job_limit: number;
  /** Server cap for active_job_limit. */
  max_active_job_limit: number;
  /** Saved or non-terminal applied jobs currently occupying active slots. */
  active_jobs_in_use: number;
  /** The one recommendation awaiting the seeker's decision, when any. */
  pending_recommendation?: PendingRecommendation;
}

/** A PUT body: an absent field keeps its value; "" clears currency/language. */
export interface PreferencesUpdate {
  preferred_currency?: string;
  preferred_language?: string;
  active_job_limit?: number;
}

const PATHS = ['/matching/me/preferences', '/matching/api/me/preferences'] as const;

function isNotFound(err: unknown): boolean {
  const code =
    err && typeof err === 'object' && 'code' in err ? String((err as { code: unknown }).code) : '';
  const msg = err instanceof Error ? err.message : String(err);
  return code === 'API_NOT_FOUND' || /404|not found/i.test(msg);
}

async function call<T>(init: { method: string; headers?: Record<string, string>; body?: string }) {
  let lastErr: unknown;
  for (const path of PATHS) {
    try {
      return await authRuntime().fetch<T>(path, init);
    } catch (err) {
      lastErr = err;
      if (!isNotFound(err)) throw err;
    }
  }
  throw lastErr instanceof Error ? lastErr : new Error('preferences unavailable');
}

/** GET /me/preferences. */
export function fetchPreferences(): Promise<MePreferences> {
  return call<MePreferences>({ method: 'GET' });
}

/** PUT /me/preferences. 400 currency_not_offered / language_not_supported / active_job_limit_out_of_range. */
export function updatePreferences(update: PreferencesUpdate): Promise<MePreferences> {
  return call<MePreferences>({
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update),
  });
}
