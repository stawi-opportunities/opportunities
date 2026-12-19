import { authRuntime } from '@/auth/runtime';

// Job posts (the first free, the rest paid): ats.v1.AtsService over Connect JSON (POST
// <api>/ats/ats.v1.AtsService/<Method>) and the apps/api route for the
// poster's catalog status. All need the signed-in user's token (the auth
// runtime adds it). Posts carry no contact details: seekers apply in the
// site and the poster sees applicants in Stawi CV Hire.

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
    readonly status = 0,
    /**
     * True when the server answered with a Connect error body: the RPC
     * exists. A plain 404 page (false) is a backend without it.
     */
    readonly connect = false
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
        return new RpcError(body.code as RpcCode, body.message ?? '', status, true);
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

/** The post a create was refused for: the poster already has that job. */
export function similarPostId(e: unknown): string | null {
  const err = toRpcError(e);
  if (err.code !== 'already_exists') return null;
  return err.message.match(/similar_post: ([\w-]+)/)?.[1] ?? null;
}

export async function rpc<TRes>(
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
  businessName: string;
  /** open | closed | expired | awaiting_payment | refunded */
  status: string;
  expiresAt: string;
  createdAt: string;
  updatedAt: string;
  holdReason: string;
  renewable: boolean;
  /** The poster's personal Hire workspace (its applicants are there). */
  workspaceId: string;
  /** The poster's one free post. */
  free: boolean;
  /** The checkout the post waits on ("" when none). */
  pendingPaymentId: string;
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
  business_name?: string;
}

export interface PostingConfig {
  enabled: boolean;
  /**
   * "verification_required" (verify an email or phone first; an older
   * backend said "phone_required", read the same way) or "".
   */
  blocker: string;
  /** The caller's personal Hire workspace ("" before their first post). */
  workspaceId: string;
  durationDays: number[];
  defaultDurationDays: number;
  postsPerDay: number;
  openPostsMax: number;
  descriptionMin: number;
  descriptionMax: number;
  /** True while the caller has not had their free post. */
  freePostAvailable: boolean;
  /** How long the free post stays up. */
  freePostDays: number;
  /** One post of each length sold, shortest first (a cart is N × one of these). */
  prices: PostPrice[];
  /** The most posts one payment may buy (N in post_<days>d_x<N>). */
  maxPostsPerPurchase: number;
  /** The caller's unused paid posts, by length. */
  credits: PostCredits[];
  /** The caller's charge currency (the prices' currency; "USD" from older APIs). */
  currency: string;
  /** The caller may pay by card in US dollars instead of the local price. */
  usdCard: boolean;
  /**
   * Paid posting (more posts, longer lengths, renewals) can be bought. False
   * (also when an older backend omits it): only the free post and the
   * caller's unused paid posts are offered, and prices is empty.
   */
  paidAvailable: boolean;
  /** The day's rate of the caller's own currency; null when there is none to use. */
  rate: ExchangeRate | null;
}

/**
 * A currency's rate against the US dollar. When it is the charge currency's, a
 * purchase costs its US$ total at this rate, in whole units; otherwise card is
 * charged in US dollars and it only tells roughly what that is.
 */
export interface ExchangeRate {
  currency: string;
  /** Units of the currency per US dollar, in millionths. */
  micros: number;
  id: string;
}

/** One posting product: `posts` posts of `days` days each. */
export interface PostPrice {
  productId: string;
  days: number;
  /** 1 in the config's prices; a cart of N posts costs N × the one-post US$ price. */
  posts: number;
  usdCents: number;
  /** The price for the caller's country: hundredths of the unit, currency, "KES 650". */
  amountMinor: number;
  currency: string;
  display: string;
}

/** How many unused paid posts of one length the caller has. */
export interface PostCredits {
  days: number;
  count: number;
}

/** A checkout to send the poster to (redirectUrl). */
export interface PostPayment {
  paymentId: string;
  productId: string;
  redirectUrl: string;
  usdCents: number;
  days: number;
  posts: number;
  /** What the poster is charged: hundredths of the unit, currency, "KES 650". */
  amountMinor: number;
  currency: string;
  display: string;
}

export type PaymentStatus = 'pending' | 'paid' | 'failed' | 'refunded';

export interface PostPaymentState {
  status: PaymentStatus;
  productId: string;
  /** The post the payment is for ("" for posts bought on their own). */
  postId: string;
}

/** The server's fallbacks for limits an older or partial answer leaves out. */
export const CONFIG_DEFAULTS = {
  durationDays: [7, 14, 30, 60, 90],
  maxPostsPerPurchase: 10,
  defaultDurationDays: 7,
  freePostDays: 7,
  descriptionMin: 20,
  descriptionMax: 1000,
};

type Wire<T> = { [K in keyof T]?: T[K] extends number ? number | string : unknown };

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
    businessName: str(p.businessName),
    status: str(p.status) || 'open',
    expiresAt: str(p.expiresAt),
    createdAt: str(p.createdAt),
    updatedAt: str(p.updatedAt),
    holdReason: str(p.holdReason),
    renewable: p.renewable === true,
    workspaceId: str(p.workspaceId),
    free: p.free === true,
    pendingPaymentId: str(p.pendingPaymentId),
  };
}

const list = (v: unknown): Record<string, unknown>[] =>
  Array.isArray(v)
    ? v.filter((x): x is Record<string, unknown> => !!x && typeof x === 'object')
    : [];

/** A checkout from a response, or null when there is none to go to. */
export function toPayment(w: unknown): PostPayment | null {
  if (!w || typeof w !== 'object') return null;
  const p = w as Record<string, unknown>;
  const redirectUrl = str(p.redirectUrl);
  if (!redirectUrl) return null;
  return {
    paymentId: str(p.paymentId),
    productId: str(p.productId),
    redirectUrl,
    usdCents: num(p.usdCents),
    days: num(p.days),
    posts: num(p.posts) || 1,
    amountMinor: num(p.amountMinor),
    currency: str(p.currency),
    display: str(p.display),
  };
}

function toRate(w: unknown): ExchangeRate | null {
  if (!w || typeof w !== 'object') return null;
  const r = w as Record<string, unknown>;
  const rate = { currency: str(r.currency), micros: num(r.micros), id: str(r.id) };
  return rate.currency && rate.micros > 0 && rate.id ? rate : null;
}

const PAYMENT_STATUSES: PaymentStatus[] = ['pending', 'paid', 'failed', 'refunded'];

export function toConfig(w: Wire<PostingConfig> | undefined): PostingConfig {
  const c = w ?? {};
  const paidAvailable = c.paidAvailable === true;
  const rate = toRate(c.rate);
  // A local price without its rate is an API from before day rates (a fixed
  // price): card in US dollars is offered instead.
  const payable = (currency: string) =>
    !currency || currency === rate?.currency ? currency : 'USD';
  const durations = (Array.isArray(c.durationDays) ? c.durationDays : [])
    .map(num)
    .filter((d) => d > 0);
  return {
    enabled: c.enabled === true,
    blocker: str(c.blocker),
    workspaceId: str(c.workspaceId),
    durationDays: durations.length ? durations : CONFIG_DEFAULTS.durationDays,
    defaultDurationDays: num(c.defaultDurationDays) || CONFIG_DEFAULTS.defaultDurationDays,
    postsPerDay: num(c.postsPerDay),
    openPostsMax: num(c.openPostsMax),
    descriptionMin: num(c.descriptionMin) || CONFIG_DEFAULTS.descriptionMin,
    descriptionMax: num(c.descriptionMax) || CONFIG_DEFAULTS.descriptionMax,
    freePostAvailable: c.freePostAvailable === true,
    freePostDays: num(c.freePostDays) || CONFIG_DEFAULTS.freePostDays,
    // Nothing is for sale while paid posting is off.
    prices: (paidAvailable ? list(c.prices) : [])
      .map((p) => ({
        productId: str(p.productId),
        days: num(p.days),
        posts: num(p.posts) || 1,
        usdCents: num(p.usdCents),
        amountMinor: num(p.amountMinor),
        currency: str(p.currency),
        display: str(p.display),
      }))
      .map((p) =>
        payable(p.currency) === p.currency
          ? p
          : { ...p, amountMinor: p.usdCents, currency: 'USD', display: '' }
      )
      .filter((p) => p.productId && p.days > 0 && p.usdCents > 0),
    maxPostsPerPurchase: num(c.maxPostsPerPurchase) || CONFIG_DEFAULTS.maxPostsPerPurchase,
    credits: list(c.credits)
      .map((p) => ({ days: num(p.days), count: num(p.count) }))
      .filter((p) => p.days > 0 && p.count > 0),
    currency: payable(str(c.currency)) || 'USD',
    usdCard: c.usdCard === true,
    paidAvailable,
    rate,
  };
}

type PostRes = { post?: Record<string, unknown> };
type PaidRes = PostRes & { payment?: unknown };

/** A saved post, and the checkout to send the poster to when it waits on one. */
export interface PostResult {
  post: Post;
  payment: PostPayment | null;
}

const toResult = (r: PaidRes): PostResult => ({
  post: toPost(r.post),
  payment: toPayment(r.payment),
});

export const postsApi = {
  getPostingConfig: async (): Promise<PostingConfig> =>
    toConfig(await rpc<Wire<PostingConfig>>('GetPostingConfig', {})),

  /**
   * posts: how many jobs to pay for at once (this one uses the first).
   * draftToken: the WhatsApp/SMS draft the post came from, if any.
   * currency: "USD" pays by card in US dollars; omitted is the local price.
   * rateId: the rate of the local amount on screen (PostingConfig.rate).
   * separate: another opening of a job the poster has; otherwise the server
   * refuses a job they already have up or unpaid (similarPostId).
   */
  createPost: async (
    post: PostInput,
    durationDays: number,
    posts: number,
    idempotencyKey: string,
    draftToken?: string | null,
    currency?: 'USD',
    rateId?: string,
    separate = false
  ): Promise<PostResult> =>
    toResult(
      await rpc<PaidRes>(
        'CreatePost',
        {
          post,
          duration_days: durationDays,
          ...(posts > 1 ? { posts } : {}),
          ...(draftToken ? { draft_token: draftToken } : {}),
          ...(currency ? { currency } : {}),
          ...(rateId ? { rate_id: rateId } : {}),
          ...(separate ? {} : { check_similar: true }),
        },
        { idempotencyKey }
      )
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

  /** More days on a post: a paid post of that length at once, else a checkout (posts, currency, rateId as createPost). */
  renewMyPost: async (
    id: string,
    durationDays: number,
    posts: number,
    currency: 'USD' | undefined,
    idempotencyKey: string,
    rateId?: string
  ): Promise<PostResult> =>
    toResult(
      await rpc<PaidRes>(
        'RenewMyPost',
        {
          id,
          duration_days: durationDays,
          ...(posts > 1 ? { posts } : {}),
          ...(currency ? { currency } : {}),
          ...(rateId ? { rate_id: rateId } : {}),
        },
        { idempotencyKey }
      )
    ),

  getPostPayment: async (paymentId: string): Promise<PostPaymentState> => {
    const r = await rpc<Record<string, unknown>>('GetPostPayment', { payment_id: paymentId });
    const status = str(r.status) as PaymentStatus;
    return {
      status: PAYMENT_STATUSES.includes(status) ? status : 'pending',
      productId: str(r.productId),
      postId: str(r.postId),
    };
  },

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
      });
    }
  }
  return out;
}
