import { authRuntime } from '@/auth/runtime';

// Payment currency + message language, kept on the signed-in person's own
// profile (GET/PUT /matching/me/preferences).

/** A currency the visitor's country may pay in; display is the monthly plan in it. */
export interface CurrencyOption {
  currency: string;
  methods: string[];
  display: string;
}

export interface LanguageOption {
  code: string;
  name: string;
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
}

/** A PUT body: an absent field keeps its value; "" clears it. */
export interface PreferencesUpdate {
  preferred_currency?: string;
  preferred_language?: string;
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

/** PUT /me/preferences. 400 currency_not_offered / language_not_supported. */
export function updatePreferences(update: PreferencesUpdate): Promise<MePreferences> {
  return call<MePreferences>({
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(update),
  });
}
