import { beforeEach, describe, expect, it, vi } from 'vitest';

const fetchMock = vi.fn();
vi.mock('@/auth/runtime', () => ({ authRuntime: () => ({ fetch: fetchMock }) }));

import {
  clearMatchFeedback,
  fetchMatchFeedback,
  FeedbackUnavailableError,
  putMatchFeedback,
} from './matchFeedback';

function apiError(status: number, body = '', code?: string) {
  return Object.assign(new Error(`API ${status}: ${body}`), code ? { code } : {});
}

beforeEach(() => {
  fetchMock.mockReset();
});

describe('fetchMatchFeedback', () => {
  it('reads votes and dedupes, encodes and caps the ids', async () => {
    fetchMock.mockResolvedValue({ items: { a: { opportunity_id: 'a', vote: 'good' } } });
    const ids = ['a', 'a', 'b c', '', ...Array.from({ length: 120 }, (_, i) => `x${i}`)];
    const res = await fetchMatchFeedback(ids);
    expect(res).toEqual({ available: true, items: { a: { opportunity_id: 'a', vote: 'good' } } });
    const url = fetchMock.mock.calls[0]![0] as string;
    expect(url.startsWith('/matching/me/match-feedback?ids=a,b%20c,x0,')).toBe(true);
    expect(url.split(',')).toHaveLength(100);
  });

  it('asks without ids when there are none (availability probe)', async () => {
    fetchMock.mockResolvedValue({ items: {} });
    expect(await fetchMatchFeedback([])).toEqual({ available: true, items: {} });
    expect(fetchMock).toHaveBeenCalledWith('/matching/me/match-feedback');
  });

  it.each([
    [
      'a 404 (backend not deployed)',
      () => Promise.reject(apiError(404, '404 page not found', 'API_NOT_FOUND')),
      false,
    ],
    ['an empty object', () => Promise.resolve({}), false],
    ['items as an array', () => Promise.resolve({ items: [] }), false],
    [
      'a server error',
      () => Promise.reject(apiError(502, 'bad gateway', 'API_SERVER_ERROR')),
      null,
    ],
    ['a network error', () => Promise.reject(new TypeError('Failed to fetch')), null],
    ['an expired session', () => Promise.reject(apiError(401, '', 'API_UNAUTHORIZED')), null],
  ])('reads %s as available=%s, never throwing', async (_name, answer, available) => {
    fetchMock.mockImplementation(answer);
    expect(await fetchMatchFeedback(['a'])).toEqual({ available, items: {} });
  });
});

describe('putMatchFeedback', () => {
  it('sends the vote and normalises the answer', async () => {
    fetchMock.mockResolvedValue({ feedback: { opportunity_id: 'o/1', vote: 'not_for_me' } });
    const res = await putMatchFeedback('o/1', {
      vote: 'not_for_me',
      reason: 'pay',
      source: 'shortlist',
    });
    expect(res).toEqual({
      feedback: { opportunity_id: 'o/1', vote: 'not_for_me' },
      avoid_countries: [],
      avoid_changed: false,
    });
    const [url, init] = fetchMock.mock.calls[0]!;
    expect(url).toBe('/matching/me/match-feedback/o%2F1');
    expect(init.method).toBe('PUT');
    expect(JSON.parse(init.body)).toEqual({
      vote: 'not_for_me',
      reason: 'pay',
      source: 'shortlist',
    });
  });

  it('a 404 on the route means the endpoint is not deployed', async () => {
    fetchMock.mockRejectedValue(apiError(404, '404 page not found', 'API_NOT_FOUND'));
    await expect(
      putMatchFeedback('o1', { vote: 'good', source: 'listing' })
    ).rejects.toBeInstanceOf(FeedbackUnavailableError);
  });

  it('a 404 for a missing listing is an ordinary error', async () => {
    fetchMock.mockRejectedValue(apiError(404, '{"title":"listing_not_found"}', 'API_NOT_FOUND'));
    await expect(
      putMatchFeedback('o1', { vote: 'good', source: 'listing' })
    ).rejects.not.toBeInstanceOf(FeedbackUnavailableError);
  });
});

describe('clearMatchFeedback', () => {
  it('deletes the vote', async () => {
    fetchMock.mockResolvedValue(undefined);
    await clearMatchFeedback('o1');
    expect(fetchMock).toHaveBeenCalledWith('/matching/me/match-feedback/o1', { method: 'DELETE' });
  });
});
