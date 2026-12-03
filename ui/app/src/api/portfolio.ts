import { authRuntime } from '@/auth/runtime';
import { uploadErrorInfo } from '@/api/profile';
import type { StringKey } from '@/i18n/strings';

// "My work" portfolio (matching, CandidateAuth): photos of things the person
// made or did, past work, and links. Photo URLs are signed and expire after
// 15 minutes, so callers refetch rather than keep them.

export interface PortfolioPhoto {
  id: string;
  caption: string;
  width: number;
  height: number;
  /** Large version (long side ≤ 1600 px), signed, 15-minute TTL. */
  url: string;
  /** Grid version (long side ≤ 480 px), signed, 15-minute TTL. */
  thumb_url: string;
}

export interface PortfolioWork {
  id?: string;
  title: string;
  where: string;
  when: string;
  description: string;
}

export interface PortfolioLink {
  id?: string;
  url: string;
  label: string;
}

export interface PortfolioLimits {
  max_photos: number;
  max_work: number;
  max_links: number;
  max_photo_bytes: number;
  caption_max: number;
  title_max: number;
  where_max: number;
  when_max: number;
  description_max: number;
  url_max: number;
  label_max: number;
}

export interface Portfolio {
  photos: PortfolioPhoto[];
  work: PortfolioWork[];
  links: PortfolioLink[];
  limits: PortfolioLimits;
}

/** PUT /me/portfolio body: captions + order, and work/links replaced whole. */
export interface PortfolioSave {
  photos: { id: string; caption: string }[];
  work: { title: string; where: string; when: string; description: string }[];
  links: { url: string; label: string }[];
}

/** The server's limits (design doc), used until GET says otherwise. */
export const DEFAULT_LIMITS: PortfolioLimits = {
  max_photos: 12,
  max_work: 20,
  max_links: 10,
  max_photo_bytes: 5 * 1024 * 1024,
  caption_max: 140,
  title_max: 100,
  where_max: 100,
  when_max: 40,
  description_max: 600,
  url_max: 500,
  label_max: 80,
};

export const PHOTO_TYPES = ['image/jpeg', 'image/png', 'image/webp'] as const;
export const PHOTO_ACCEPT = PHOTO_TYPES.join(',');

const BASE = '/matching/me/portfolio';

const str = (v: unknown) => (typeof v === 'string' ? v : '');
const num = (v: unknown) => (typeof v === 'number' && Number.isFinite(v) ? v : 0);
const arr = (v: unknown): Record<string, unknown>[] =>
  Array.isArray(v)
    ? v.filter((x): x is Record<string, unknown> => !!x && typeof x === 'object')
    : [];

function normalizePhoto(p: Record<string, unknown>): PortfolioPhoto {
  return {
    id: str(p.id),
    caption: str(p.caption),
    width: num(p.width),
    height: num(p.height),
    url: str(p.url),
    thumb_url: str(p.thumb_url) || str(p.url),
  };
}

/** Fills every missing field so the UI never sees undefined. */
export function normalizePortfolio(raw: unknown): Portfolio {
  const r = (raw && typeof raw === 'object' ? raw : {}) as Record<string, unknown>;
  const lim = (r.limits && typeof r.limits === 'object' ? r.limits : {}) as Record<string, unknown>;
  const limits = { ...DEFAULT_LIMITS };
  for (const k of Object.keys(DEFAULT_LIMITS) as (keyof PortfolioLimits)[]) {
    const v = num(lim[k]);
    if (v > 0) limits[k] = v;
  }
  return {
    photos: arr(r.photos)
      .map(normalizePhoto)
      .filter((p) => p.id),
    work: arr(r.work).map((w) => ({
      id: str(w.id) || undefined,
      title: str(w.title),
      where: str(w.where),
      when: str(w.when),
      description: str(w.description),
    })),
    links: arr(r.links).map((l) => ({
      id: str(l.id) || undefined,
      url: str(l.url),
      label: str(l.label),
    })),
    limits,
  };
}

/** The route is not there (backend not deployed yet): a 404 from the gateway. */
export function isPortfolioNotFound(err: unknown): boolean {
  const code =
    err && typeof err === 'object' && 'code' in err ? String((err as { code: unknown }).code) : '';
  const msg = err instanceof Error ? err.message : String(err ?? '');
  return code === 'API_NOT_FOUND' || /^API 404\b/.test(msg);
}

/**
 * GET /me/portfolio. null when the endpoint is not deployed (404), so the
 * "My work" tab can stay hidden; any other failure throws.
 */
export async function fetchPortfolio(): Promise<Portfolio | null> {
  try {
    return normalizePortfolio(await authRuntime().fetch(BASE));
  } catch (err) {
    if (isPortfolioNotFound(err)) return null;
    throw err;
  }
}

export async function savePortfolio(body: PortfolioSave): Promise<Portfolio> {
  const res = await authRuntime().fetch(BASE, {
    method: 'PUT',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  });
  return normalizePortfolio(res);
}

/** PUT /me/portfolio/photos (multipart "file") → 201 {photo}. */
export async function uploadPortfolioPhoto(file: File): Promise<PortfolioPhoto> {
  const res = await authRuntime().upload<{ photo?: unknown }>(`${BASE}/photos`, file);
  const photo = res && typeof res === 'object' && res.photo ? res.photo : res;
  return normalizePhoto((photo ?? {}) as Record<string, unknown>);
}

export async function deletePortfolioPhoto(id: string): Promise<void> {
  await authRuntime().fetch(`${BASE}/photos/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

// ── Client-side checks (the server enforces the same) ─────────────

/** Why a picked file cannot be sent, or null when it can. */
export function photoFileProblem(
  file: Pick<File, 'type' | 'size'>,
  limits: PortfolioLimits = DEFAULT_LIMITS
): 'portfolio.err.type' | 'portfolio.err.tooLarge' | 'portfolio.err.empty' | null {
  if (!(PHOTO_TYPES as readonly string[]).includes(file.type.toLowerCase()))
    return 'portfolio.err.type';
  if (file.size <= 0) return 'portfolio.err.empty';
  if (file.size > limits.max_photo_bytes) return 'portfolio.err.tooLarge';
  return null;
}

export type LinkCheck =
  | { ok: true; url: string }
  | {
      ok: false;
      error:
        | 'portfolio.link.errEmpty'
        | 'portfolio.link.errTooLong'
        | 'portfolio.link.errScheme'
        | 'portfolio.link.errInvalid'
        | 'portfolio.link.errCredentials';
    };

/**
 * A link the server will take: http or https, with a host, no user:password.
 * "instagram.com/mama_salon" (no scheme) is read as https, because that is
 * how people copy links from a phone; "javascript:" and other schemes are
 * refused.
 */
export function checkLink(raw: string, maxLength = DEFAULT_LIMITS.url_max): LinkCheck {
  const trimmed = raw.trim();
  if (!trimmed) return { ok: false, error: 'portfolio.link.errEmpty' };
  const hasScheme = /^[a-z][a-z0-9+.-]*:/i.test(trimmed);
  // "host:port/path" looks like a scheme; treat it as a host when the
  // part before ":" has a dot and is followed by digits.
  const hostPort = /^[^\s/:]+\.[^\s/:]+:\d/.test(trimmed);
  const candidate = hasScheme && !hostPort ? trimmed : `https://${trimmed}`;
  if (candidate.length > maxLength) return { ok: false, error: 'portfolio.link.errTooLong' };
  let u: URL;
  try {
    u = new URL(candidate);
  } catch {
    return { ok: false, error: 'portfolio.link.errInvalid' };
  }
  if (u.protocol !== 'http:' && u.protocol !== 'https:') {
    return { ok: false, error: 'portfolio.link.errScheme' };
  }
  if (u.username || u.password) return { ok: false, error: 'portfolio.link.errCredentials' };
  if (/\s/.test(trimmed)) return { ok: false, error: 'portfolio.link.errInvalid' };
  // A host the web can reach: at least one dot, or a bare IPv6 literal.
  if (!u.hostname || (!u.hostname.includes('.') && !u.hostname.startsWith('['))) {
    return { ok: false, error: 'portfolio.link.errInvalid' };
  }
  return { ok: true, url: candidate };
}

/** The problem code and status of a failed portfolio call. */
export function portfolioErrorCode(err: unknown): string {
  const info = uploadErrorInfo(err);
  if (info.code) return info.code;
  const code =
    err && typeof err === 'object' && 'code' in err ? String((err as { code: unknown }).code) : '';
  switch (info.status) {
    case 401:
      return 'unauthenticated';
    case 413:
      return 'too_large';
    case 415:
      return 'unsupported_type';
    case 429:
      return 'rate_limited';
    case 503:
      return 'storage_unavailable';
  }
  if (code === 'API_UNAUTHORIZED' || /TOKEN|not authenticated/i.test(code))
    return 'unauthenticated';
  if (/NETWORK|OFFLINE|TIMEOUT/i.test(code) || (err instanceof TypeError && !info.status)) {
    return 'network';
  }
  return '';
}

const ERROR_KEYS: Record<string, StringKey> = {
  too_large: 'portfolio.err.tooLarge',
  unsupported_type: 'portfolio.err.type',
  invalid_image: 'portfolio.err.invalidImage',
  photo_limit: 'portfolio.err.photoLimit',
  rate_limited: 'portfolio.err.rateLimited',
  storage_unavailable: 'portfolio.err.storage',
  invalid_link: 'portfolio.err.invalidLink',
  too_many_links: 'portfolio.err.tooManyLinks',
  too_many_work: 'portfolio.err.tooManyWork',
  invalid_work: 'portfolio.err.invalidWork',
  unknown_photo: 'portfolio.err.unknownPhoto',
  unauthenticated: 'portfolio.err.signIn',
  network: 'portfolio.err.network',
};

/** The catalog key of the plain sentence to show for a failed call. */
export function portfolioErrorKey(
  err: unknown,
  fallback: StringKey = 'portfolio.err.generic'
): StringKey {
  return ERROR_KEYS[portfolioErrorCode(err)] ?? fallback;
}
