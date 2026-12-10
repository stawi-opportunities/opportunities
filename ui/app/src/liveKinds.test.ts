import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  LIVE_KINDS_ATTR,
  LIVE_KINDS_KEY,
  LIVE_KINDS_TTL_MS,
  liveKinds,
  syncLiveKinds,
} from './liveKinds';

const attr = () => document.documentElement.getAttribute(LIVE_KINDS_ATTR);

beforeEach(() => {
  localStorage.clear();
  document.documentElement.removeAttribute(LIVE_KINDS_ATTR);
  document.body.innerHTML = '<li data-kind-promo="scholarship"></li>';
});

describe('live listing types', () => {
  it('names the kinds with listings, and "any" when one is not jobs', () => {
    expect(liveKinds({ job: 48000, scholarship: 0, tender: 3 })).toEqual(['job', 'tender', 'any']);
    expect(liveKinds({ job: 48000, deal: 0 })).toEqual(['job']);
    expect(liveKinds({})).toEqual([]);
    expect(liveKinds({ 'x"]': 1, internship: 4 })).toEqual([]);
  });

  it('asks the API, marks the page and remembers the answer', async () => {
    const fetch = vi.fn().mockResolvedValue({ job: 10, funding: 2 });
    await syncLiveKinds(fetch, 1000);
    expect(attr()).toBe('funding job any');
    expect(JSON.parse(localStorage.getItem(LIVE_KINDS_KEY)!)).toEqual({
      kinds: ['funding', 'job', 'any'],
      at: 1000,
    });
    await syncLiveKinds(fetch, 1000 + LIVE_KINDS_TTL_MS - 1);
    expect(fetch).toHaveBeenCalledTimes(1);
    await syncLiveKinds(fetch, 1000 + LIVE_KINDS_TTL_MS + 1);
    expect(fetch).toHaveBeenCalledTimes(2);
  });

  it('an empty vertical comes back by itself once it has listings', async () => {
    await syncLiveKinds(() => Promise.resolve({ job: 10 }), 1000);
    expect(attr()).toBe('job');
    await syncLiveKinds(
      () => Promise.resolve({ job: 10, scholarship: 1 }),
      1000 + LIVE_KINDS_TTL_MS + 1
    );
    expect(attr()).toBe('job scholarship any');
  });

  it('a failed request changes nothing', async () => {
    await syncLiveKinds(() => Promise.reject(new Error('offline')), 1000);
    expect(attr()).toBeNull();
    expect(localStorage.getItem(LIVE_KINDS_KEY)).toBeNull();
  });

  it('pages that promote no listing type do not ask', async () => {
    document.body.innerHTML = '';
    const fetch = vi.fn();
    await syncLiveKinds(fetch, 1000);
    expect(fetch).not.toHaveBeenCalled();
  });

  it('an answer without counts (an older API) is no answer', async () => {
    await syncLiveKinds(() => Promise.resolve(undefined), 1000);
    expect(attr()).toBeNull();
    expect(localStorage.getItem(LIVE_KINDS_KEY)).toBeNull();
  });
});
