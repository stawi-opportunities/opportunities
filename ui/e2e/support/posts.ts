import type { Page, Route } from '@playwright/test';
import { API } from './mock';
import { toWire } from './hire';

/**
 * Job posts (first free, then paid; no checkout in this mock) and applying in the site, as apps/ats (Connect JSON) and
 * apps/api serve them: GetPostingConfig … RenewMyPost, ApplyToJob,
 * ListMyApplications and GET /posts/status. Posts carry no contact details;
 * the removed contact reveal (GET /opportunities/{slug}/contact) answers 404
 * and every call to it is recorded in `contactCalls`, so a test can prove
 * the UI never asks.
 * State is kept with proto field names and answered through toWire
 * (lowerCamelCase, zero values left out), like the real server. Tests change
 * `state` / `board` to move a post through review.
 */

export type BoardState = 'pending' | 'live' | 'in_review' | 'removed' | 'closed' | 'expired';

export type MockPost = {
  id: string;
  occupation: string;
  title?: string;
  description: string;
  town: string;
  country: string;
  pay?: { min?: number; max?: number; currency?: string; period?: string };
  start_date?: string;
  business_name?: string;
  status: 'open' | 'closed' | 'expired' | 'awaiting_payment' | 'refunded';
  expires_at: string;
  created_at: string;
  renewable?: boolean;
  free?: boolean;
};

export type PostingSeed = {
  /** GetPostingConfig.enabled (false: posting off). */
  enabled?: boolean;
  /** No GetPostingConfig at all (an older backend): 404. */
  missing?: boolean;
  blocker?: '' | 'verification_required' | 'phone_required';
  /** The poster's personal Hire workspace (GetPostingConfig, Post). */
  workspaceId?: string;
  posts?: MockPost[];
  /** Board state per post id (default: in_review while open). */
  board?: Record<string, BoardState>;
  /**
   * WhatsApp/SMS drafts by token: the PostInput to prefill, or the refusal
   * ClaimPostDraft gives (denied: another phone; gone: expired/used).
   */
  drafts?: Record<string, Record<string, unknown> | 'denied' | 'gone'>;
  /**
   * ApplyToJob per job id: ok (default), closed (not_found), limit
   * (resource_exhausted), missing (a plain 404: no RPC).
   */
  apply?: Record<string, 'ok' | 'closed' | 'limit' | 'missing'>;
  /** Applications the seeker already has (job ids). */
  appliedTo?: Record<string, string>;
  /** GetPostingConfig.free_post_available (default true). */
  freePost?: boolean;
  /** Unused paid posts by length (GetPostingConfig.credits). */
  credits?: { days: number; count: number }[];
  /** GetPostingConfig.paid_available (default true). */
  paid?: boolean;
};

/** The server's posting prices (ui/data/plans.json "posting"). */
export const POSTING_PRICES = [
  { product_id: 'post_7d', days: 7, posts: 1, usd_cents: 500 },
  { product_id: 'post_14d', days: 14, posts: 1, usd_cents: 800 },
  { product_id: 'post_30d', days: 30, posts: 1, usd_cents: 1200 },
  { product_id: 'post_7d_x5', days: 7, posts: 5, usd_cents: 2125, discount_percent: 15 },
  { product_id: 'post_14d_x5', days: 14, posts: 5, usd_cents: 3400, discount_percent: 15 },
  { product_id: 'post_30d_x5', days: 30, posts: 5, usd_cents: 5100, discount_percent: 15 },
  { product_id: 'post_7d_x10', days: 7, posts: 10, usd_cents: 3750, discount_percent: 25 },
  { product_id: 'post_14d_x10', days: 14, posts: 10, usd_cents: 6000, discount_percent: 25 },
  { product_id: 'post_30d_x10', days: 30, posts: 10, usd_cents: 9000, discount_percent: 25 },
];

export const PHONE = '+254712345678';
export const WORKSPACE_ID = 'ws_me';
const DAY = 86_400_000;

export function postingBackend(seed: PostingSeed = {}) {
  const posts: MockPost[] = structuredClone(seed.posts ?? []);
  const board: Record<string, BoardState> = { ...(seed.board ?? {}) };
  const calls: { method: string; body: Record<string, unknown>; headers: Record<string, string> }[] = [];
  const contactCalls: string[] = [];
  const workspaceId = seed.workspaceId ?? WORKSPACE_ID;
  type MockApplication = { id: string; job_id: string; stage: string; status: string; created_at: string; cover_note?: string; consent_at: string };
  const applications: MockApplication[] = Object.entries(seed.appliedTo ?? {}).map(([job, at], i) => ({
    id: `app_seed_${i}`,
    job_id: job,
    stage: 'applied',
    status: 'active',
    created_at: at,
    consent_at: at,
  }));
  let n = 1;

  class RpcError extends Error {
    constructor(
      readonly code: string,
      readonly status: number,
      message: string
    ) {
      super(message);
    }
  }

  const own = (id: unknown) => {
    const p = posts.find((x) => x.id === id);
    if (!p) throw new RpcError('not_found', 404, 'post not found');
    return p;
  };
  const out = (p: MockPost) => ({ ...p, renewable: p.renewable ?? false, workspace_id: workspaceId });

  function checkInput(b: Record<string, unknown>) {
    const post = (b.post ?? {}) as Record<string, unknown>;
    const desc = String(post.description ?? '');
    if (/\d{7,}|\d{3,4}[\s-]\d{3}[\s-]\d{3}/.test(desc)) {
      throw new RpcError('invalid_argument', 400, 'description must not contain phone numbers, emails or URLs');
    }
    // The fields are reserved in the proto: a client that still sends them
    // is out of date.
    if ('contact_phone' in post || 'contact_method' in post) {
      throw new RpcError('invalid_argument', 400, 'unknown field contact_phone');
    }
    return post;
  }

  const handlers: Record<string, (b: Record<string, unknown>) => unknown> = {
    GetPostingConfig: () =>
      seed.enabled === false
        ? {}
        : {
            enabled: true,
            blocker: seed.blocker ?? '',
            workspace_id: posts.length ? workspaceId : '',
            duration_days: [7, 14, 30],
            default_duration_days: 7,
            free_post_available: seed.freePost ?? true,
            free_post_days: 7,
            paid_available: seed.paid ?? true,
            prices: POSTING_PRICES,
            credits: seed.credits ?? [],
            posts_per_day: 3,
            open_posts_max: 10,
            description_min: 20,
            description_max: 1000,
          },
    CreatePost: (b) => {
      const post = checkInput(b);
      // No checkout here: every post is accepted as free or paid by a credit.
      const days = Number(b.duration_days) || 7;
      const p: MockPost = {
        id: `post_${n++}`,
        occupation: String(post.occupation),
        description: String(post.description),
        town: String(post.town),
        country: String(post.country),
        pay: post.pay as MockPost['pay'],
        start_date: String(post.start_date ?? ''),
        business_name: String(post.business_name ?? ''),
        status: 'open',
        expires_at: new Date(Date.now() + days * DAY).toISOString(),
        created_at: new Date().toISOString(),
      };
      posts.unshift(p);
      return { post: out(p) };
    },
    ListMyPosts: () => ({ posts: posts.map(out) }),
    ClaimPostDraft: (b) => {
      const d = seed.drafts?.[String(b.token)];
      if (d === 'denied') {
        throw new RpcError('permission_denied', 403, 'sign in with the phone number you sent the message from');
      }
      if (!d || d === 'gone') throw new RpcError('not_found', 404, 'this link has expired or was already used');
      return { post: d, expires_at: new Date(Date.now() + DAY).toISOString() };
    },
    GetMyPost: (b) => ({ post: out(own(b.id)) }),
    UpdateMyPost: (b) => {
      const p = own(b.id);
      const post = checkInput(b);
      Object.assign(p, {
        occupation: String(post.occupation),
        description: String(post.description),
        town: String(post.town),
        pay: post.pay,
      });
      return { post: out(p) };
    },
    CloseMyPost: (b) => {
      const p = own(b.id);
      p.status = 'closed';
      return { post: out(p) };
    },
    RenewMyPost: (b) => {
      const p = own(b.id);
      if (!p.renewable) throw new RpcError('failed_precondition', 412, 'this post cannot be renewed yet');
      p.status = 'open';
      p.renewable = false;
      p.expires_at = new Date(Date.now() + Number(b.duration_days || 7) * DAY).toISOString();
      return { post: out(p) };
    },
    ApplyToJob: (b) => {
      const job = String(b.job_id ?? '');
      if (b.consent !== true) {
        throw new RpcError('invalid_argument', 400, 'consent to share your profile with the employer is required');
      }
      if (String(b.cover_note ?? '').length > 4000) throw new RpcError('invalid_argument', 400, 'cover note over 4000 characters');
      const mode = seed.apply?.[job] ?? 'ok';
      if (mode === 'missing') throw new PlainNotFound();
      if (mode === 'closed') throw new RpcError('not_found', 404, 'job is not open for applications');
      const existing = applications.find((a) => a.job_id === job);
      if (existing) return { application: existing, created: false };
      if (mode === 'limit') throw new RpcError('resource_exhausted', 429, 'at most 20 applications per hour');
      const now = new Date().toISOString();
      const a: MockApplication = {
        id: `app_${n++}`,
        job_id: job,
        stage: 'applied',
        status: 'active',
        created_at: now,
        consent_at: now,
        ...(b.cover_note ? { cover_note: String(b.cover_note) } : {}),
      };
      applications.unshift(a);
      return { application: a, created: true };
    },
    ListMyApplications: () => ({ applications }),
  };

  async function install(page: Page) {
    await page.route(`${API}/ats/**`, async (r: Route) => {
      const req = r.request();
      if (req.method() === 'OPTIONS') return r.fulfill({ status: 204, headers: cors() });
      const method = new URL(req.url()).pathname.split('/').pop()!;
      const body = (req.postDataJSON() ?? {}) as Record<string, unknown>;
      calls.push({ method, body, headers: await req.allHeaders() });
      if (seed.missing) return r.fulfill({ status: 404, headers: cors(), body: '404 page not found' });
      const h = handlers[method];
      if (!h) return r.fulfill({ status: 501, headers: cors(), json: { code: 'unimplemented', message: `${method} is not mocked` } });
      try {
        return r.fulfill({ status: 200, headers: cors(), json: toWire(h(body)) });
      } catch (e) {
        if (e instanceof PlainNotFound) return r.fulfill({ status: 404, headers: cors(), body: '404 page not found' });
        if (!(e instanceof RpcError)) throw e;
        return r.fulfill({ status: e.status, headers: cors(), json: { code: e.code, message: e.message } });
      }
    });

    await page.route(`${API}/opportunities/posts/status**`, async (r: Route) => {
      if (r.request().method() === 'OPTIONS') return r.fulfill({ status: 204, headers: cors() });
      const ids = (new URL(r.request().url()).searchParams.get('ids') ?? '').split(',').filter(Boolean);
      const rows = ids
        .map((id) => posts.find((p) => p.id === id))
        .filter((p): p is MockPost => Boolean(p))
        .map((p) => ({
          id: p.id,
          slug: `${p.occupation.toLowerCase().replace(/\s+/g, '-')}-${p.id}`,
          state: p.status !== 'open' ? p.status : (board[p.id] ?? 'pending'),
        }));
      return r.fulfill({ status: 200, headers: cors(), json: { posts: rows } });
    });

    // The contact reveal is gone (404), as on the new api; any call is a bug.
    await page.route(/\/opportunities\/opportunities\/[^/]+\/contact$/, async (r: Route) => {
      if (r.request().method() === 'OPTIONS') return r.fulfill({ status: 204, headers: cors() });
      contactCalls.push(r.request().url());
      return r.fulfill({ status: 404, headers: cors(), json: { error: { code: 'not_found', message: 'not found' } } });
    });
  }

  return { install, posts, board, calls, contactCalls, applications };
}

/** A gateway 404 page: the ATS has no such RPC. */
class PlainNotFound extends Error {}

function cors() {
  return {
    'access-control-allow-origin': '*',
    'access-control-allow-headers': '*',
    'access-control-allow-methods': 'GET, POST, OPTIONS',
  };
}
