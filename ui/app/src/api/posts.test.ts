import { afterEach, describe, expect, it, vi } from 'vitest';

const fetchMock = vi.fn();
vi.mock('@/auth/runtime', () => ({ authRuntime: () => ({ fetch: fetchMock }) }));

import {
  CONFIG_DEFAULTS,
  contactPath,
  fetchPostStatuses,
  postStatusPath,
  postsApi,
  revealContact,
  toConfig,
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
  });
  it('uses the server defaults when the config leaves limits out', () => {
    expect(toConfig({})).toMatchObject({ enabled: false, ...CONFIG_DEFAULTS, verifiedPhones: [] });
    expect(toConfig({ enabled: true, durationDays: [14, 30], descriptionMin: 30 })).toMatchObject({
      enabled: true,
      durationDays: [14, 30],
      descriptionMin: 30,
    });
  });
});

describe('postsApi', () => {
  it('posts Connect JSON to the ATS with the idempotency key', async () => {
    fetchMock.mockResolvedValue({ post: { id: 'p9', occupation: 'Cook' } });
    const p = await postsApi.createPost(
      {
        occupation: 'Cook',
        description: 'd',
        town: 't',
        country: 'KE',
        contact_phone: '+1',
        contact_method: 'call',
      },
      21,
      'key-1'
    );
    expect(p.id).toBe('p9');
    const [path, init] = fetchMock.mock.calls[0]!;
    expect(path).toBe('/ats/ats.v1.AtsService/CreatePost');
    expect(init.method).toBe('POST');
    expect(init.headers).toMatchObject({
      'Connect-Protocol-Version': '1',
      'Idempotency-Key': 'key-1',
    });
    expect(JSON.parse(init.body)).toMatchObject({
      duration_days: 21,
      post: { occupation: 'Cook' },
    });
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
      post: { occupation: 'Cook', contactPhone: '+254712345678' },
      expiresAt: '2026-12-03T10:00:00Z',
    });
    const r = await postsApi.claimPostDraft('dr_token123');
    expect(r.post.occupation).toBe('Cook');
    expect(r.post.contactPhone).toBe('+254712345678');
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
    expect(out[0]).toEqual({ id: 'x', slug: 's', state: 'live', reveals: 2 });
    expect(await fetchPostStatuses([])).toEqual([]);
  });
});

describe('revealContact', () => {
  it('uses the gateway path', () => {
    expect(contactPath('house-help-kisumu')).toBe(
      '/opportunities/opportunities/house-help-kisumu/contact'
    );
  });
  it('returns the number with safe links only', async () => {
    fetchMock.mockResolvedValue({
      phone: '+254712345678',
      method: 'both',
      whatsapp_url: 'https://wa.me/254712345678',
      tel_url: 'tel:+254712345678',
    });
    expect(await revealContact('s')).toEqual({
      kind: 'ok',
      contact: {
        phone: '+254712345678',
        method: 'both',
        whatsappUrl: 'https://wa.me/254712345678',
        telUrl: 'tel:+254712345678',
      },
    });
    fetchMock.mockResolvedValue({
      phone: '+254712345678',
      whatsapp_url: 'javascript:alert(1)',
      tel_url: 'tel:+254712345678;evil',
    });
    const r = await revealContact('s');
    expect(r.kind === 'ok' && [r.contact.whatsappUrl, r.contact.telUrl]).toEqual([
      undefined,
      undefined,
    ]);
  });
  it.each([
    ['API 401: {"error":{"code":"unauthenticated"}}', 'signin'],
    ['API 429: {"error":{"code":"reveal_limit","message":"try tomorrow"}}', 'limit'],
    ['API 404: {"error":{"code":"not_available"}}', 'unavailable'],
    ['API 500: {"error":{"code":"reveal_failed"}}', 'error'],
    ['API 403: {"error":{"code":"forbidden"}}', 'error'],
  ])('%s → %s', async (msg, kind) => {
    fetchMock.mockRejectedValue(new Error(msg));
    expect((await revealContact('s')).kind).toBe(kind);
  });
});
