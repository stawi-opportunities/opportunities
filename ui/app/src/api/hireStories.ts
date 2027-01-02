import { authRuntime } from '@/auth/runtime';
import { getConfig } from '@/utils/config';

/** Public display-name preferences accepted by POST/PUT consent. */
export type HireStoryDisplayMode = 'anonymous' | 'initials' | 'first_name';

/** One written consent record for a hire story. */
export interface HireStoryConsent {
  consent_id: string;
  version: number;
  consent_version: string;
  consent_text: string;
  consent_at: string;
  withdrawn_at?: string;
  display_mode: HireStoryDisplayMode;
  allowed_fields: string[];
  outcome: string;
  application_id: string;
}

/** One verified hired outcome the seeker may give consent for. */
export interface HireStoryEligibleOutcome {
  application_id: string;
  job_title: string;
  employer?: string;
  outcome: string;
  outcome_verification: string;
  consent?: HireStoryConsent;
}

/** GET /matching/me/hire-story-consent. */
export interface HireStoryConsentState {
  consent_version: string;
  consent_text: string;
  allowed_fields: string[];
  display_modes: HireStoryDisplayMode[];
  outcomes: HireStoryEligibleOutcome[];
}

export interface HireStoryConsentInput {
  consent_version: string;
  display_mode: HireStoryDisplayMode;
  allowed_fields: string[];
}

/** One sealed public story: no candidate id, application id or consent id. */
export interface PublicHireStory {
  display_name: string;
  job_title?: string;
  employer?: string;
  outcome: string;
  published_at: string;
}

export interface PublicHireStories {
  stories: PublicHireStory[];
}

function isHireStoryConsentState(value: unknown): value is HireStoryConsentState {
  if (!value || typeof value !== 'object') return false;
  const state = value as Partial<HireStoryConsentState>;
  return (
    typeof state.consent_version === 'string' &&
    typeof state.consent_text === 'string' &&
    Array.isArray(state.allowed_fields) &&
    Array.isArray(state.display_modes) &&
    Array.isArray(state.outcomes)
  );
}

/** GET /matching/me/hire-story-consent — the seeker's own eligible outcomes. */
export async function fetchHireStoryConsent(): Promise<HireStoryConsentState> {
  const state = await authRuntime().fetch<unknown>('/matching/me/hire-story-consent', {
    method: 'GET',
  });
  if (!isHireStoryConsentState(state)) {
    throw new Error('invalid hire story consent response');
  }
  return state;
}

/** PUT /matching/me/hire-story-consent/{application_id} — record explicit consent. */
export function grantHireStoryConsent(
  applicationID: string,
  input: HireStoryConsentInput
): Promise<HireStoryConsent> {
  return authRuntime().fetch<HireStoryConsent>(
    `/matching/me/hire-story-consent/${encodeURIComponent(applicationID)}`,
    {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ granted: true, ...input }),
    }
  );
}

/** DELETE /matching/me/hire-story-consent/{application_id} — withdraw consent. */
export function withdrawHireStoryConsent(applicationID: string): Promise<HireStoryConsent> {
  return authRuntime().fetch<HireStoryConsent>(
    `/matching/me/hire-story-consent/${encodeURIComponent(applicationID)}`,
    { method: 'DELETE' }
  );
}

/**
 * GET /matching/public/hire-stories — public stories with active consent.
 * Requests go straight to the candidates API origin (the public endpoint is
 * unauthenticated) and are never cached so a withdrawal removes a story
 * immediately.
 */
export async function fetchPublicHireStories(): Promise<PublicHireStories> {
  const base = getConfig().candidatesAPIURL.replace(/\/$/, '');
  const res = await fetch(`${base}/matching/public/hire-stories`, {
    method: 'GET',
    credentials: 'omit',
    cache: 'no-store',
  });
  if (!res.ok) throw new Error(`public hire stories: HTTP ${res.status}`);
  return (await res.json()) as PublicHireStories;
}
