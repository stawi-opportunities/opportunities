import { authRuntime } from '@/auth/runtime';

// Free job posts: ats.v1.AtsService over Connect JSON (POST
// <api>/ats/ats.v1.AtsService/<Method>) and two apps/api routes for the
// poster's catalog status and a seeker's contact reveal. All need the
// signed-in user's token (the auth runtime adds it).

const SERVICE = '/ats/ats.v1.AtsService';

/** Connect error codes (https://connectrpc.com/docs/protocol#error-codes). */
export type RpcCode =
  | 'canceled'
  | 'unknown'
  | 'invalid_argument'
  | 'deadline_exceeded'
  | 'not_found'
  | 'already_exists'
  | 'permission_denied'
  | 'resource_exhausted'
  | 'failed_precondition'
  | 'aborted'
  | 'out_of_range'
  | 'unimplemented'
  | 'internal'
  | 'unavailable'
  | 'data_loss'
  | 'unauthenticated';

/** A failed call, with the Connect code and the server's message. */
export class RpcError extends Error {
  constructor(
    readonly code: RpcCode,
    message: string,
    /** HTTP status when there was an answer (0: none). */
    readonly status = 0
  ) {
    super(message);
    this.name = 'RpcError';
  }
}

const STATUS_CODE: Record<number, RpcCode> = {
  400: 'invalid_argument',
  401: 'unauthenticated',
  403: 'permission_denied',
  404: 'not_found',
  408: 'deadline_exceeded',
  409: 'already_exists',
  412: 'failed_precondition',
  429: 'resource_exhausted',
  501: 'unimplemented',
  503: 'unavailable',
  504: 'deadline_exceeded',
};

/**
 * Whatever a call threw, as an RpcError. The auth runtime reports a non-2xx
 * answer as "API <status>: <body>"; a Connect body is {code, message}.
 */
export function toRpcError(e: unknown): RpcError {
  if (e instanceof RpcError) return e;
  const err = e as { name?: string; code?: string; message?: string } | undefined;
  const msg = String(err?.message ?? e ?? '');
  const m = msg.match(/^API (\d{3}): ?([\s\S]*)$/);
  if (m) {
    const status = Number(m[1]);
    try {
      const body = JSON.parse(m[2] ?? '') as { code?: string; message?: string };
      if (typeof body.code === 'string' && body.code) {
        return new RpcError(body.code as RpcCode, body.message ?? '', status);
      }
    } catch {
      /* not JSON (truncated, a proxy page or a plain 404): use the status */
    }
    return new RpcError(
      STATUS_CODE[status] ?? (status >= 500 ? 'internal' : 'unknown'),
      '',
      status
    );
  }
  if (
    err?.name === 'TypeError' ||
    ['NETWORK_ERROR', 'NETWORK_TIMEOUT', 'OFFLINE'].includes(String(err?.code))
  ) {
    return new RpcError('unavailable', msg);
  }
  if (
    ['TOKEN_EXPIRED', 'TOKEN_REFRESH_FAILED', 'LOGGED_OUT_ELSEWHERE', 'NOT_AUTHENTICATED'].includes(
      String(err?.code)
    )
  ) {
    return new RpcError('unauthenticated', msg);
  }
  return new RpcError('unknown', msg);
}

async function rpc<TRes>(
  method: string,
  body: object,
  opts: { idempotencyKey?: string } = {}
): Promise<TRes> {
  const headers: Record<string, string> = {
    'Content-Type': 'application/json',
    'Connect-Protocol-Version': '1',
  };
  if (opts.idempotencyKey) headers['Idempotency-Key'] = opts.idempotencyKey;
  try {
    return await authRuntime().fetch<TRes>(`${SERVICE}/${method}`, {
      method: 'POST',
      headers,
      body: JSON.stringify(body),
    });
  } catch (e) {
    throw toRpcError(e);
  }
}

export type PayPeriod = 'hour' | 'day' | 'week' | 'month' | 'job';
export type ContactMethod = 'call' | 'whatsapp' | 'both';

export interface Pay {
  min: number;
  max: number;
  currency: string;
  period: string;
}

/** A post as the client uses it (every field present). */
export interface Post {
  id: string;
  occupation: string;
  title: string;
  description: string;
  town: string;
  country: string;
  pay: Pay;
  employmentType: string;
  startDate: string;
  contactPhone: string;
  contactMethod: string;
  businessName: string;
  /** open | closed | expired */
  status: string;
  expiresAt: string;
  createdAt: string;
  updatedAt: string;
  holdReason: string;
  renewable: boolean;
}

/** What CreatePost / UpdateMyPost take (proto field names). */
export interface PostInput {
  occupation: string;
  title?: string;
  description: string;
  town: string;
  country: string;
  pay?: { min?: number; max?: number; currency?: string; period?: string };
  employment_type?: string;
  start_date?: string;
  contact_phone: string;
  contact_method: ContactMethod;
  business_name?: string;
}

export interface PostingConfig {
  enabled: boolean;
  /** "phone_required" or "". */
  blocker: string;
  verifiedPhones: string[];
  durationDays: number[];
  defaultDurationDays: number;
  postsPerDay: number;
  openPostsMax: number;
  descriptionMin: number;
  descriptionMax: number;
}

/** The server's fallbacks for limits an older or partial answer leaves out. */
export const CONFIG_DEFAULTS = {
  durationDays: [14, 21, 30],
  defaultDurationDays: 21,
  descriptionMin: 20,
  descriptionMax: 1000,
};

type Wire<T> = { [K in keyof T]?: T[K] extends number ? number | string : T[K] };

const num = (v: unknown): number => {
  const n = typeof v === 'string' ? Number(v) : typeof v === 'number' ? v : 0;
  return Number.isFinite(n) ? n : 0;
};
const str = (v: unknown): string => (typeof v === 'string' ? v : '');

/** protojson leaves zero values out and writes int64 as strings. */
export function toPost(w: Record<string, unknown> | undefined): Post {
  const p = (w ?? {}) as Record<string, unknown>;
  const pay = (p.pay ?? {}) as Record<string, unknown>;
  return {
    id: str(p.id),
    occupation: str(p.occupation),
    title: str(p.title),
    description: str(p.description),
    town: str(p.town),
    country: str(p.country),
    pay: {
      min: num(pay.min),
      max: num(pay.max),
      currency: str(pay.currency),
      period: str(pay.period),
    },
    employmentType: str(p.employmentType),
    startDate: str(p.startDate),
    contactPhone: str(p.contactPhone),
    contactMethod: str(p.contactMethod),
    businessName: str(p.businessName),
    status: str(p.status) || 'open',
    expiresAt: str(p.expiresAt),
    createdAt: str(p.createdAt),
    updatedAt: str(p.updatedAt),
    holdReason: str(p.holdReason),
    renewable: p.renewable === true,
  };
}

export function toConfig(w: Wire<PostingConfig> | undefined): PostingConfig {
  const c = w ?? {};
  const durations = (Array.isArray(c.durationDays) ? c.durationDays : [])
    .map(num)
    .filter((d) => d > 0);
  return {
    enabled: c.enabled === true,
    blocker: str(c.blocker),
    verifiedPhones: Array.isArray(c.verifiedPhones) ? c.verifiedPhones.filter(Boolean) : [],
    durationDays: durations.length ? durations : CONFIG_DEFAULTS.durationDays,
    defaultDurationDays: num(c.defaultDurationDays) || CONFIG_DEFAULTS.defaultDurationDays,
    postsPerDay: num(c.postsPerDay),
    openPostsMax: num(c.openPostsMax),
    descriptionMin: num(c.descriptionMin) || CONFIG_DEFAULTS.descriptionMin,
    descriptionMax: num(c.descriptionMax) || CONFIG_DEFAULTS.descriptionMax,
  };
}

type PostRes = { post?: Record<string, unknown> };

export const postsApi = {
  getPostingConfig: async (): Promise<PostingConfig> =>
    toConfig(await rpc<Wire<PostingConfig>>('GetPostingConfig', {})),

  createPost: async (
    post: PostInput,
    durationDays: number,
    idempotencyKey: string
  ): Promise<Post> =>
    toPost(
      (await rpc<PostRes>('CreatePost', { post, duration_days: durationDays }, { idempotencyKey }))
        .post
    ),

  /** Every post of the caller, newest first (follows next_page_token). */
  listMyPosts: async (): Promise<Post[]> => {
    const out: Post[] = [];
    let token = '';
    for (let i = 0; i < 10; i++) {
      const r = await rpc<{ posts?: Record<string, unknown>[]; nextPageToken?: string }>(
        'ListMyPosts',
        { page_size: 50, ...(token ? { page_token: token } : {}) }
      );
      out.push(...(r.posts ?? []).map(toPost));
      const next = r.nextPageToken ?? '';
      if (!next || next === token) break;
      token = next;
    }
    return out;
  },

  getMyPost: async (id: string): Promise<Post> =>
    toPost((await rpc<PostRes>('GetMyPost', { id })).post),

  updateMyPost: async (id: string, post: PostInput): Promise<Post> =>
    toPost((await rpc<PostRes>('UpdateMyPost', { id, post })).post),

  closeMyPost: async (id: string): Promise<Post> =>
    toPost((await rpc<PostRes>('CloseMyPost', { id })).post),

  renewMyPost: async (id: string, durationDays: number): Promise<Post> =>
    toPost((await rpc<PostRes>('RenewMyPost', { id, duration_days: durationDays })).post),

  /**
   * The post a WhatsApp/SMS message described, to prefill the form (the
   * response's PostInput has the same field names as a Post).
   */
  claimPostDraft: async (token: string): Promise<{ post: Post; expiresAt: string }> => {
    const r = await rpc<PostRes & { expiresAt?: string }>('ClaimPostDraft', { token });
    return { post: toPost(r.post), expiresAt: str(r.expiresAt) };
  },
};

// --- apps/api routes (the gateway keeps the /opportunities prefix) ---

/** Where a post stands on the public board. */
export type BoardState = 'pending' | 'live' | 'in_review' | 'removed' | 'closed' | 'expired';

export interface PostStatus {
  id: string;
  slug: string;
  state: BoardState;
  /** How many seekers revealed the number. */
  reveals: number;
}

export function postStatusPath(ids: readonly string[]): string {
  return `/opportunities/posts/status?ids=${ids.map(encodeURIComponent).join(',')}`;
}

/** GET /posts/status: the caller's own posts' board state (50 ids at most). */
export async function fetchPostStatuses(ids: readonly string[]): Promise<PostStatus[]> {
  if (!ids.length) return [];
  const out: PostStatus[] = [];
  for (let i = 0; i < ids.length; i += 50) {
    const r = await authRuntime().fetch<{ posts?: Partial<PostStatus>[] }>(
      postStatusPath(ids.slice(i, i + 50))
    );
    for (const p of r.posts ?? []) {
      if (!p.id) continue;
      out.push({
        id: p.id,
        slug: p.slug ?? '',
        state: (p.state ?? 'pending') as BoardState,
        reveals: num(p.reveals),
      });
    }
  }
  return out;
}

export function contactPath(slug: string): string {
  return `/opportunities/opportunities/${encodeURIComponent(slug)}/contact`;
}

export interface Contact {
  phone: string;
  method: string;
  whatsappUrl?: string;
  telUrl?: string;
}

export type RevealResult =
  | { kind: 'ok'; contact: Contact }
  | { kind: 'signin' }
  | { kind: 'limit' }
  | { kind: 'unavailable' }
  | { kind: 'error' };

const SAFE_WA = /^https:\/\/wa\.me\/\d{6,15}$/;
const SAFE_TEL = /^tel:\+?\d{6,15}$/;

/** GET /opportunities/{slug}/contact, as an outcome the card can show. */
export async function revealContact(slug: string): Promise<RevealResult> {
  try {
    const r = await authRuntime().fetch<{
      phone?: string;
      method?: string;
      whatsapp_url?: string;
      tel_url?: string;
    }>(contactPath(slug));
    const phone = str(r.phone);
    if (!phone) return { kind: 'unavailable' };
    // Links are built from the server's answer; anything that is not a plain
    // wa.me or tel: link is dropped rather than rendered.
    return {
      kind: 'ok',
      contact: {
        phone,
        method: str(r.method),
        whatsappUrl: SAFE_WA.test(str(r.whatsapp_url)) ? r.whatsapp_url : undefined,
        telUrl: SAFE_TEL.test(str(r.tel_url)) ? r.tel_url : undefined,
      },
    };
  } catch (e) {
    const err = toRpcError(e);
    if (err.code === 'unauthenticated' || err.status === 401) return { kind: 'signin' };
    if (err.status === 429 || err.code === 'resource_exhausted') return { kind: 'limit' };
    if (err.status === 404 || err.code === 'not_found') return { kind: 'unavailable' };
    return { kind: 'error' };
  }
}
