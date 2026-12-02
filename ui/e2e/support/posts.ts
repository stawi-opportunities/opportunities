import type { Page, Route } from '@playwright/test';
import { API } from './mock';
import { toWire } from './hire';

/**
 * Free job posts, as apps/ats (Connect JSON) and apps/api serve them:
 * GetPostingConfig … RenewMyPost, GET /posts/status and the contact reveal.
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
  contact_phone: string;
  contact_method: string;
  business_name?: string;
  status: 'open' | 'closed' | 'expired';
  expires_at: string;
  created_at: string;
  renewable?: boolean;
};

export type PostingSeed = {
  /** GetPostingConfig.enabled (false: posting off). */
  enabled?: boolean;
  /** No GetPostingConfig at all (an older backend): 404. */
  missing?: boolean;
  blocker?: '' | 'phone_required';
  phones?: string[];
  posts?: MockPost[];
  /** Board state per post id (default: in_review while open). */
  board?: Record<string, BoardState>;
  reveals?: Record<string, number>;
  /**
   * WhatsApp/SMS drafts by token: the PostInput to prefill, or the refusal
   * ClaimPostDraft gives (denied: another phone; gone: expired/used).
   */
  drafts?: Record<string, Record<string, unknown> | 'denied' | 'gone'>;
  /** Contact reveal answer per slug: ok (default), limit, unavailable. */
  contact?: Record<string, 'ok' | 'limit' | 'unavailable'>;
};

export const PHONE = '+254712345678';
const DAY = 86_400_000;

export function postingBackend(seed: PostingSeed = {}) {
  const posts: MockPost[] = structuredClone(seed.posts ?? []);
  const board: Record<string, BoardState> = { ...(seed.board ?? {}) };
  const reveals: Record<string, number> = { ...(seed.reveals ?? {}) };
  const calls: { method: string; body: Record<string, unknown>; headers: Record<string, string> }[] = [];
  const revealCalls: string[] = [];
  const phones = seed.phones ?? (seed.blocker === 'phone_required' ? [] : [PHONE]);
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
  const out = (p: MockPost) => ({ ...p, renewable: p.renewable ?? false });

  function checkInput(b: Record<string, unknown>) {
    const post = (b.post ?? {}) as Record<string, unknown>;
    const desc = String(post.description ?? '');
    if (/\d{7,}|\d{3,4}[\s-]\d{3}[\s-]\d{3}/.test(desc)) {
      throw new RpcError('invalid_argument', 400, 'description must not contain phone numbers, emails or URLs');
    }
    if (!phones.includes(String(post.contact_phone))) {
      throw new RpcError('permission_denied', 403, 'the contact number must be the phone number you signed in with');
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
            verified_phones: phones,
            duration_days: [14, 21, 30],
            default_duration_days: 21,
            posts_per_day: 3,
            open_posts_max: 10,
            description_min: 20,
            description_max: 1000,
          },
    CreatePost: (b) => {
      const post = checkInput(b);
      const days = Number(b.duration_days) || 21;
      const p: MockPost = {
        id: `post_${n++}`,
        occupation: String(post.occupation),
        description: String(post.description),
        town: String(post.town),
        country: String(post.country),
        pay: post.pay as MockPost['pay'],
        start_date: String(post.start_date ?? ''),
        contact_phone: String(post.contact_phone),
        contact_method: String(post.contact_method),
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
        contact_method: String(post.contact_method),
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
      p.expires_at = new Date(Date.now() + Number(b.duration_days || 21) * DAY).toISOString();
      return { post: out(p) };
    },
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
          reveals: reveals[p.id] ?? 0,
        }));
      return r.fulfill({ status: 200, headers: cors(), json: { posts: rows } });
    });

    await page.route(/\/opportunities\/opportunities\/[^/]+\/contact$/, async (r: Route) => {
      const req = r.request();
      if (req.method() === 'OPTIONS') return r.fulfill({ status: 204, headers: cors() });
      const slug = decodeURIComponent(new URL(req.url()).pathname.split('/').at(-2)!);
      revealCalls.push(slug);
      const auth = (await req.allHeaders())['authorization'] ?? '';
      if (!/^Bearer \S+/.test(auth)) {
        return r.fulfill({ status: 401, headers: cors(), json: { error: { code: 'unauthenticated', message: 'sign in' } } });
      }
      const mode = seed.contact?.[slug] ?? 'ok';
      if (mode === 'limit') {
        return r.fulfill({
          status: 429,
          headers: cors(),
          json: { error: { code: 'reveal_limit', message: 'you have seen the most contact numbers allowed today; try again tomorrow' } },
        });
      }
      if (mode === 'unavailable') {
        return r.fulfill({ status: 404, headers: cors(), json: { error: { code: 'not_available', message: 'no contact' } } });
      }
      return r.fulfill({
        status: 200,
        headers: { ...cors(), 'cache-control': 'no-store' },
        json: { phone: PHONE, method: 'both', whatsapp_url: 'https://wa.me/254712345678', tel_url: `tel:${PHONE}` },
      });
    });
  }

  return { install, posts, board, reveals, calls, revealCalls };
}

function cors() {
  return {
    'access-control-allow-origin': '*',
    'access-control-allow-headers': '*',
    'access-control-allow-methods': 'GET, POST, OPTIONS',
  };
}
