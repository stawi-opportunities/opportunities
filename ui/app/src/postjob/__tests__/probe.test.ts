import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type { PostingConfig } from '@/api/posts';
import {
  HTML_FLAG,
  NEGATIVE_TTL_MS,
  PROBE_KEY,
  SITE_FLAG,
  __resetProbeForTests,
  lastPostingConfig,
  probePosting,
  resetPostingProbe,
} from '../probe';

const ON = { enabled: true } as PostingConfig;
const OFF = { enabled: false } as PostingConfig;
const flag = () => document.documentElement.hasAttribute(HTML_FLAG);

beforeEach(() => {
  sessionStorage.clear();
  __resetProbeForTests();
  document.documentElement.removeAttribute(HTML_FLAG);
  document.documentElement.removeAttribute(SITE_FLAG);
});
afterEach(() => vi.restoreAllMocks());

describe('probePosting', () => {
  it('shows the entry points when the backend says enabled, and remembers it', async () => {
    const fetch = vi.fn().mockResolvedValue(ON);
    expect(await probePosting(fetch, 1000)).toBe(true);
    expect(flag()).toBe(true);
    expect(sessionStorage.getItem(PROBE_KEY)).toBe('1');
    expect(lastPostingConfig()).toBe(ON);
    // Later pages: answered from the session, no call.
    __resetProbeForTests();
    expect(await probePosting(fetch, 999_999_999)).toBe(true);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it.each([
    ['enabled=false', () => Promise.resolve(OFF)],
    ['404 from an older backend', () => Promise.reject(new Error('API 404: 404 page not found'))],
    ['unimplemented', () => Promise.reject(new Error('API 501: {"code":"unimplemented"}'))],
    ['a network error', () => Promise.reject(new TypeError('Failed to fetch'))],
    ['an expired token', () => Promise.reject(new Error('API 401: {"code":"unauthenticated"}'))],
  ])('hides them on %s', async (_name, answer) => {
    document.documentElement.setAttribute(HTML_FLAG, '');
    expect(await probePosting(answer, 1000)).toBe(false);
    expect(flag()).toBe(false);
  });

  it('asks once per page however many islands ask', async () => {
    let resolve!: (c: PostingConfig) => void;
    const fetch = vi.fn(() => new Promise<PostingConfig>((r) => (resolve = r)));
    const a = probePosting(fetch, 1000);
    const b = probePosting(fetch, 1000);
    resolve(ON);
    expect(await Promise.all([a, b])).toEqual([true, true]);
    expect(fetch).toHaveBeenCalledTimes(1);
  });

  it('asks again after a "no" grows old (the backend may have shipped)', async () => {
    const fetch = vi.fn().mockResolvedValueOnce(OFF).mockResolvedValueOnce(ON);
    expect(await probePosting(fetch, 1000)).toBe(false);
    __resetProbeForTests();
    expect(await probePosting(fetch, 1000 + NEGATIVE_TTL_MS - 1)).toBe(false);
    expect(fetch).toHaveBeenCalledTimes(1);
    __resetProbeForTests();
    expect(await probePosting(fetch, 1000 + NEGATIVE_TTL_MS + 1)).toBe(true);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it('forgets everything on sign-out', async () => {
    await probePosting(() => Promise.resolve(ON), 1000);
    resetPostingProbe();
    expect(flag()).toBe(false);
    expect(sessionStorage.getItem(PROBE_KEY)).toBeNull();
  });

  it('ignores a corrupt cache', async () => {
    sessionStorage.setItem(PROBE_KEY, '{nope');
    expect(await probePosting(() => Promise.resolve(OFF), 1000)).toBe(false);
  });
});

describe('probe edge cases', () => {
  it('does not remember a network blip: the next page asks again', async () => {
    const fetch = vi
      .fn()
      .mockRejectedValueOnce(new TypeError('Failed to fetch'))
      .mockResolvedValueOnce(ON);
    expect(await probePosting(fetch, 1000)).toBe(false);
    expect(sessionStorage.getItem(PROBE_KEY)).toBeNull();
    expect(await probePosting(fetch, 1001)).toBe(true);
  });

  it('drops an answer that lands after sign-out', async () => {
    let resolve!: (c: PostingConfig) => void;
    const p = probePosting(() => new Promise<PostingConfig>((r) => (resolve = r)), 1000);
    resetPostingProbe();
    resolve(ON);
    expect(await p).toBe(false);
    expect(flag()).toBe(false);
    expect(sessionStorage.getItem(PROBE_KEY)).toBeNull();
  });
});

describe('while the site opens posting to everyone', () => {
  beforeEach(() => document.documentElement.setAttribute(SITE_FLAG, ''));

  it('sign-out leaves the entry points showing for the next visitor', async () => {
    await probePosting(() => Promise.resolve(OFF), 1000);
    expect(flag()).toBe(false);
    resetPostingProbe();
    expect(flag()).toBe(true);
    expect(sessionStorage.getItem(PROBE_KEY)).toBeNull();
  });

  it('a signed-in account the backend says no to does not see them', async () => {
    document.documentElement.setAttribute(HTML_FLAG, '');
    expect(await probePosting(() => Promise.resolve(OFF), 1000)).toBe(false);
    expect(flag()).toBe(false);
  });

  it.each([
    ['500', 'API 500: <html>bad gateway</html>'],
    ['504', 'API 504: '],
    ['an abort', 'The operation was aborted'],
  ])('a %s is not remembered as a "no"', async (_, message) => {
    document.documentElement.setAttribute(HTML_FLAG, '');
    const err = new Error(message);
    expect(await probePosting(() => Promise.reject(err), 1000)).toBe(false);
    expect(flag()).toBe(true);
    expect(sessionStorage.getItem(PROBE_KEY)).toBeNull();
  });

  it('a network blip keeps them showing', async () => {
    document.documentElement.setAttribute(HTML_FLAG, '');
    expect(await probePosting(() => Promise.reject(new TypeError('Failed to fetch')), 1000)).toBe(
      false
    );
    expect(flag()).toBe(true);
  });
});
