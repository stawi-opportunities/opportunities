import { afterEach, describe, expect, it, vi } from 'vitest';

const fetchMock = vi.fn();
vi.mock('@/auth/runtime', () => ({ authRuntime: () => ({ fetch: fetchMock }) }));

import {
  CONFIG_DEFAULTS,
  fetchPostStatuses,
  postStatusPath,
  postsApi,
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
    expect(p.workspaceId).toBe('');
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
