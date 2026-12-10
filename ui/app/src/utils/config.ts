// Runtime configuration reader.
//
// Values flow: hugo.toml params → <meta name="site-params"> in head.html →
// this module → React components. That single path keeps per-environment
// config out of the JS bundle — one build runs against staging, production,
// or local dev by just changing HUGO_PARAMS_* at build time.

export interface SiteConfig {
  /** Public discovery API origin (/opportunities path prefix on api.stawi.org). */
  apiURL: string;
  /** Candidates / profile API origin (unified api.stawi.org root). */
  candidatesAPIURL: string;
  /** OIDC issuer (Ory Hydra). */
  oidcIssuer: string;
  /** Hydra client_id string for this environment. */
  oidcClientID: string;
  /** Partition XID from Thesa; passed as installation_id in auth URLs. */
  oidcInstallationID: string;
  /** Registered redirect URI — must match Hydra's client record exactly. */
  oidcRedirectURI: string;

  /** PostHog project API key (public, starts with "phc_"). Empty disables. */
  posthogApiKey: string;
  /** PostHog ingest host. Defaults to us.i.posthog.com when blank. */
  posthogHost: string;

  /**
   * Free tier: may a signed-in user without a paid subscription use the
   * dashboard (capped free shortlist, saved jobs, CV, settings)? The FAQ
   * promises a free shortlist, so this defaults to true. OWNER DECISION
   * PENDING; flip with HUGO_PARAMS_freeTierDashboard=false at build time
   * to restore the hard paywall (unpaid users are sent to /onboarding/).
   */
  freeTierDashboard: boolean;

  /**
   * Payment methods checkout offers (ui/data/plans.json paymentMethods,
   * the same keys pkg/billing sends to checkout). Drives copy such as
   * "Pay by card".
   */
  paymentMethods: string[];
}

const DEFAULTS: SiteConfig = {
  apiURL: 'https://api.stawi.org/opportunities',
  // Bare base URL — the matching service's /matching/* prefix is added
  // inline by each candidate-API call site (see api/candidates.ts and
  // Dashboard.tsx). Kept bare because the shared @stawi/profile widget
  // also uses this runtime and calls /profile.v1.*. See
  // api-gateway-path-prefix-convention memory for the org-wide rule.
  candidatesAPIURL: 'https://api.stawi.org',
  oidcIssuer: 'https://oauth2.stawi.org',
  // Production SPA client + partition. Keep in sync with ui/hugo.toml and
  // the tenancy greenfield seed (client d7is2kspf2t7cl19qlp0).
  oidcClientID: 'd7is2kspf2t7cl19qlp0',
  oidcInstallationID: 'd7gi6lkpf2t67dlsqreg',
  oidcRedirectURI:
    typeof window !== 'undefined'
      ? `${window.location.origin}/auth/callback/`
      : 'http://localhost:5170/auth/callback/',
  // PostHog — empty default so initPostHog() short-circuits unless
  // HUGO_PARAMS_posthogApiKey is set at build time. Keys are public
  // (phc_...) and safe in hugo.toml. posthogHost falls back to PostHog
  // Cloud US in the runtime module when blank.
  posthogApiKey: '',
  posthogHost: '',
  freeTierDashboard: true,
  paymentMethods: ['card'],
};

let cached: SiteConfig | null = null;

/** Read the config once per page load and cache it. */
export function getConfig(): SiteConfig {
  if (cached) return cached;
  cached = loadFromMeta();
  return cached;
}

function loadFromMeta(): SiteConfig {
  if (typeof document === 'undefined') return DEFAULTS;
  const el = document.querySelector<HTMLMetaElement>('meta[name="site-params"]');
  if (!el) return DEFAULTS;
  try {
    const parsed = JSON.parse(el.content) as Partial<Record<keyof SiteConfig, unknown>>;
    const merged = { ...DEFAULTS, ...stripEmpty(parsed) } as SiteConfig;
    merged.freeTierDashboard = parseFlag(parsed.freeTierDashboard, DEFAULTS.freeTierDashboard);
    merged.paymentMethods = parseMethods(parsed.paymentMethods, DEFAULTS.paymentMethods);
    return merged;
  } catch {
    return DEFAULTS;
  }
}

/** Hugo params arrive as booleans, or as strings when set via HUGO_PARAMS_*. */
export function parseFlag(value: unknown, fallback: boolean): boolean {
  if (typeof value === 'boolean') return value;
  if (typeof value === 'string') {
    const v = value.trim().toLowerCase();
    if (v === 'true' || v === '1' || v === 'yes') return true;
    if (v === 'false' || v === '0' || v === 'no') return false;
  }
  return fallback;
}

/** A list of method keys from a Hugo param (array, or comma list via HUGO_PARAMS_*). */
export function parseMethods(value: unknown, fallback: string[]): string[] {
  const raw = Array.isArray(value) ? value : typeof value === 'string' ? value.split(',') : [];
  const keys = raw
    .filter((v): v is string => typeof v === 'string')
    .map((v) => v.trim().toLowerCase())
    .filter((v) => v !== '');
  return keys.length > 0 ? keys : fallback;
}

/** Non-negative integer from a Hugo param (number, or string via HUGO_PARAMS_*). */
export function parseCount(value: unknown, fallback: number): number {
  const n =
    typeof value === 'number' ? value : typeof value === 'string' ? Number(value.trim()) : NaN;
  return Number.isInteger(n) && n >= 0 ? n : fallback;
}

/**
 * Absolute URL of the admin console (served by this site at /admin/). The
 * profile widget links to it for owners and admins; it accepts only an
 * absolute http(s) URL, so the site origin is used, which also keeps
 * staging and local builds on their own console.
 */
export function adminPanelURL(origin: string): string {
  return new URL('/admin/', origin).toString();
}

function stripEmpty<T extends object>(obj: T): Partial<T> {
  const out: Partial<T> = {};
  for (const [k, v] of Object.entries(obj) as [keyof T, unknown][]) {
    if (v !== '' && v != null) {
      out[k] = v as T[keyof T];
    }
  }
  return out;
}
