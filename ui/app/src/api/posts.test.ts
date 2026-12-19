import { afterEach, describe, expect, it, vi } from 'vitest';

const fetchMock = vi.fn();
vi.mock('@/auth/runtime', () => ({ authRuntime: () => ({ fetch: fetchMock }) }));

import {
  CONFIG_DEFAULTS,
  fetchPostStatuses,
  postStatusPath,
  postsApi,
  toConfig,
  toPayment,
  toPost,
  toRpcError,
} from './posts';

afterEach(() => fetchMock.mockReset());

describe('toRpcError', () => {
  it('reads the Connect code from the body', () => {
    const e = toRpcError(new Error('API 429: {"code":"resource_exhausted","message":"3 per day"}'));
    expect([e.code, e.message, e.status]).toEqual(['resource_exhausted', '3 per day', 429]);
  });
  it('falls back to the status for non-Connect bodies', () => {
    expect(toRpcError(new Error('API 404: 404 page not found')).code).toBe('not_found');
    expect(toRpcError(new Error('API 502: <html>')).code).toBe('internal');
    expect(toRpcError(new Error('API 404: {"error":{"code":"not_available"}}')).code).toBe(
      'not_found'
    );
  });
  it('treats no answer as unavailable', () => {
    expect(toRpcError(new TypeError('Failed to fetch')).code).toBe('unavailable');
    expect(toRpcError(Object.assign(new Error('x'), { code: 'OFFLINE' })).code).toBe('unavailable');
  });
});

describe('wire mapping', () => {
  it('fills zero values protojson leaves out and parses int64 strings', () => {
    const p = toPost({ id: 'p1', pay: { min: '8000', max: '10000', period: 'month' } });
    expect(p.pay).toEqual({ min: 8000, max: 10000, currency: '', period: 'month' });
    expect(p.status).toBe('open');
    expect(p.renewable).toBe(false);
    expect(p.workspaceId).toBe('');
    expect(p.free).toBe(false);
    expect(p.pendingPaymentId).toBe('');
    expect(
      toPost({ free: true, pendingPaymentId: 'pay_1', status: 'awaiting_payment' })
    ).toMatchObject({ free: true, pendingPaymentId: 'pay_1', status: 'awaiting_payment' });
  });
  it('keeps the personal workspace and drops anything contact-shaped', () => {
    const p = toPost({ id: 'p1', workspaceId: 'ws-me', contactPhone: '+254712345678' });
    expect(p.workspaceId).toBe('ws-me');
    expect(JSON.stringify(p)).not.toContain('254712345678');
    expect(toConfig({ enabled: true, workspaceId: 'ws-me' }).workspaceId).toBe('ws-me');
  });
  it('uses the server defaults when the config leaves limits out', () => {
    expect(toConfig({})).toMatchObject({ enabled: false, ...CONFIG_DEFAULTS, workspaceId: '' });
    expect(toConfig({ enabled: true, durationDays: [14, 30], descriptionMin: 30 })).toMatchObject({
      enabled: true,
      durationDays: [14, 30],
      descriptionMin: 30,
    });
    expect(CONFIG_DEFAULTS).toMatchObject({
      durationDays: [7, 14, 30, 60, 90],
      defaultDurationDays: 7,
      maxPostsPerPurchase: 10,
    });
  });
  it('reads the free post, prices and paid posts left (ints as numbers or strings)', () => {
    const c = toConfig({
      enabled: true,
      paidAvailable: true,
      freePostAvailable: true,
      freePostDays: 7,
      prices: [
        { productId: 'post_14d', days: 14, posts: 1, usdCents: 700 },
        { productId: 'post_90d', days: '90', posts: '1', usdCents: '3900' },
        { productId: '', days: 7, usdCents: 500 },
      ],
      maxPostsPerPurchase: '5',
      credits: [{ days: 14, count: 2 }, { days: 30 }],
    });
    expect(c.freePostAvailable).toBe(true);
    expect(c.freePostDays).toBe(7);
    expect(c.prices).toEqual([
      {
        productId: 'post_14d',
        days: 14,
        posts: 1,
        usdCents: 700,
        amountMinor: 0,
        currency: '',
        display: '',
      },
      {
        productId: 'post_90d',
        days: 90,
        posts: 1,
        usdCents: 3900,
        amountMinor: 0,
        currency: '',
        display: '',
      },
    ]);
    expect(c.maxPostsPerPurchase).toBe(5);
    expect(c.credits).toEqual([{ days: 14, count: 2 }]);
    expect(c.paidAvailable).toBe(true);
    expect(toConfig({ enabled: true })).toMatchObject({
      paidAvailable: false,
      freePostAvailable: false,
      freePostDays: 7,
      prices: [],
      credits: [],
      currency: 'USD',
    });
  });
  it('sells nothing while paid posting is off or not said (an older backend)', () => {
    const wire = {
      enabled: true,
      freePostAvailable: true,
      prices: [{ productId: 'post_7d', days: 7, posts: 1, usdCents: 500 }],
      credits: [{ days: 14, count: 2 }],
    };
    for (const paidAvailable of [false, undefined, 'true', 1]) {
      const c = toConfig({ ...wire, paidAvailable } as Parameters<typeof toConfig>[0]);
      expect(c.paidAvailable, String(paidAvailable)).toBe(false);
      expect(c.prices, String(paidAvailable)).toEqual([]);
      // Paid posts already bought can still be used.
      expect(c.credits).toEqual([{ days: 14, count: 2 }]);
    }
    expect(toConfig({ ...wire, paidAvailable: true }).prices).toHaveLength(1);
  });
  it('reads local prices (int64 amount_minor as a string)', () => {
    const wire = {
      enabled: true,
      paidAvailable: true,
      currency: 'KES',
      prices: [
        {
          productId: 'post_7d',
          days: 7,
          posts: 1,
          usdCents: 500,
          amountMinor: '65000',
          currency: 'KES',
          display: 'KES 650',
        },
      ],
    };
    const config = (w: object) => toConfig(w as Parameters<typeof toConfig>[0]);
    const c = config({ ...wire, rate: { currency: 'KES', micros: '130000000', id: 'r1' } });
    expect(c).toMatchObject({ currency: 'KES' });
    expect(c.prices[0]).toMatchObject({ amountMinor: 65000, currency: 'KES', display: 'KES 650' });
    // An API from before day rates: card in US dollars.
    const older = config(wire);
    expect(older).toMatchObject({ currency: 'USD', rate: null });
    expect(older.prices[0]).toMatchObject({ amountMinor: 500, currency: 'USD', display: '' });
    expect(
      toPayment({ redirectUrl: 'https://pay.test/1', amountMinor: '65000', currency: 'KES' })
    ).toMatchObject({ amountMinor: 65000, currency: 'KES', display: '' });
  });
  it('reads a checkout only when there is somewhere to go', () => {
    expect(toPayment(undefined)).toBeNull();
    expect(toPayment({ paymentId: 'pay_1' })).toBeNull();
    expect(
      toPayment({
        paymentId: 'pay_1',
        redirectUrl: 'https://pay.test/c/1',
        usdCents: 700,
        days: 14,
      })
    ).toEqual({
      paymentId: 'pay_1',
      productId: '',
      redirectUrl: 'https://pay.test/c/1',
      usdCents: 700,
      days: 14,
      posts: 1,
      amountMinor: 0,
      currency: '',
      display: '',
    });
  });
});

describe('postsApi', () => {
  it('posts Connect JSON to the ATS with the idempotency key', async () => {
    fetchMock.mockResolvedValue({ post: { id: 'p9', occupation: 'Cook' } });
    const { post: p, payment } = await postsApi.createPost(
      {
        occupation: 'Cook',
        description: 'd',
        town: 't',
        country: 'KE',
      },
      7,
      1,
      'key-1'
    );
    expect(p.id).toBe('p9');
    expect(payment).toBeNull();
    const [path, init] = fetchMock.mock.calls[0]!;
    expect(path).toBe('/ats/ats.v1.AtsService/CreatePost');
    expect(init.method).toBe('POST');
    expect(init.headers).toMatchObject({
      'Connect-Protocol-Version': '1',
      'Idempotency-Key': 'key-1',
    });
    expect(JSON.parse(init.body)).toMatchObject({
      duration_days: 7,
      post: { occupation: 'Cook' },
    });
    expect(JSON.parse(init.body)).not.toHaveProperty('draft_token');
    expect(JSON.parse(init.body), 'one job: as before').not.toHaveProperty('posts');
  });

  it('sends the draft token and returns the checkout of a post that waits for payment', async () => {
    fetchMock.mockResolvedValue({
      post: { id: 'p9', status: 'awaiting_payment', pendingPaymentId: 'pay_1' },
      payment: {
        paymentId: 'pay_1',
        productId: 'post_14d',
        redirectUrl: 'https://pay.test/1',
        usdCents: 700,
        days: 14,
        posts: 1,
      },
    });
    const r = await postsApi.createPost(
      { occupation: 'Cook', description: 'd', town: 't', country: 'KE' },
      14,
      3,
      'key-2',
      'dr_token123'
    );
    expect(r.post.status).toBe('awaiting_payment');
    expect(r.payment).toMatchObject({ paymentId: 'pay_1', redirectUrl: 'https://pay.test/1' });
    expect(JSON.parse(fetchMock.mock.calls[0]![1].body)).toMatchObject({
      duration_days: 14,
      posts: 3,
      draft_token: 'dr_token123',
    });
  });

  it('adds days, for several jobs too, and reads a payment', async () => {
    fetchMock.mockResolvedValueOnce({ post: { id: 'p1' } });
    expect((await postsApi.renewMyPost('p1', 30, 1, undefined, 'key_r')).payment).toBeNull();
    expect(fetchMock.mock.calls[0]![1].headers).toMatchObject({ 'Idempotency-Key': 'key_r' });
    expect(JSON.parse(fetchMock.mock.calls[0]![1].body)).toEqual({ id: 'p1', duration_days: 30 });

    fetchMock.mockResolvedValueOnce({
      post: { id: 'p1' },
      payment: { paymentId: 'pay_2', redirectUrl: 'https://pay.test/2', posts: 5 },
    });
    expect((await postsApi.renewMyPost('p1', 14, 5, undefined, 'key_s')).payment).toMatchObject({
      paymentId: 'pay_2',
      posts: 5,
    });
    expect(fetchMock.mock.calls[1]![0]).toBe('/ats/ats.v1.AtsService/RenewMyPost');
    expect(JSON.parse(fetchMock.mock.calls[1]![1].body)).toEqual({
      id: 'p1',
      duration_days: 14,
      posts: 5,
    });

    fetchMock.mockResolvedValueOnce({ status: 'paid', productId: 'post_14d', postId: 'p1' });
    expect(await postsApi.getPostPayment('pay_2')).toEqual({
      status: 'paid',
      productId: 'post_14d',
      postId: 'p1',
    });
    expect(JSON.parse(fetchMock.mock.calls[2]![1].body)).toEqual({ payment_id: 'pay_2' });
    // Unknown or missing status: still waiting.
    fetchMock.mockResolvedValueOnce({});
    expect((await postsApi.getPostPayment('pay_2')).status).toBe('pending');
  });

  it('follows next_page_token for my posts', async () => {
    fetchMock
      .mockResolvedValueOnce({ posts: [{ id: 'a' }], nextPageToken: 't2' })
      .mockResolvedValueOnce({ posts: [{ id: 'b' }] });
    expect((await postsApi.listMyPosts()).map((p) => p.id)).toEqual(['a', 'b']);
    expect(JSON.parse(fetchMock.mock.calls[1]![1].body)).toMatchObject({ page_token: 't2' });
  });

  it('claims a draft by token', async () => {
    fetchMock.mockResolvedValue({
      post: { occupation: 'Cook' },
      expiresAt: '2026-12-03T10:00:00Z',
    });
    const r = await postsApi.claimPostDraft('dr_token123');
    expect(r.post.occupation).toBe('Cook');
    expect(r.expiresAt).toBe('2026-12-03T10:00:00Z');
    const [path, init] = fetchMock.mock.calls[0]!;
    expect(path).toBe('/ats/ats.v1.AtsService/ClaimPostDraft');
    expect(JSON.parse(init.body)).toEqual({ token: 'dr_token123' });
  });

  it('throws RpcError', async () => {
    fetchMock.mockRejectedValue(
      new Error('API 412: {"code":"failed_precondition","message":"off"}')
    );
    await expect(postsApi.getPostingConfig()).rejects.toMatchObject({
      code: 'failed_precondition',
    });
  });
});

describe('post status', () => {
  it('keeps the gateway prefix and asks in batches of 50', async () => {
    expect(postStatusPath(['a', 'b c'])).toBe('/opportunities/posts/status?ids=a,b%20c');
    fetchMock.mockResolvedValue({ posts: [{ id: 'x', slug: 's', state: 'live', reveals: 2 }] });
    const ids = Array.from({ length: 51 }, (_, i) => `id${i}`);
    const out = await fetchPostStatuses(ids);
    expect(fetchMock).toHaveBeenCalledTimes(2);
    // An older api's "reveals" count is not kept.
    expect(out[0]).toEqual({ id: 'x', slug: 's', state: 'live' });
    expect(await fetchPostStatuses([])).toEqual([]);
  });
});
