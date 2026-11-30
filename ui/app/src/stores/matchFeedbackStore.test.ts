import { beforeEach, describe, expect, it, vi } from 'vitest';
import * as fb from '@/api/matchFeedback';
import { resetMatchFeedbackStore, useMatchFeedbackStore } from './matchFeedbackStore';

vi.mock('@/api/matchFeedback', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/matchFeedback')>();
  return {
    ...actual,
    fetchMatchFeedback: vi.fn(),
    putMatchFeedback: vi.fn(),
    clearMatchFeedback: vi.fn(),
  };
});
const fetchFeedback = fb.fetchMatchFeedback as ReturnType<typeof vi.fn>;
const put = fb.putMatchFeedback as ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.clearAllMocks();
  resetMatchFeedbackStore();
});

describe('match feedback store', () => {
  it('reads each listing once, even when asked concurrently', async () => {
    fetchFeedback.mockResolvedValue({
      available: true,
      items: { a: { opportunity_id: 'a', vote: 'good' } },
    });
    const { load } = useMatchFeedbackStore.getState();
    await Promise.all([load(['a', 'b']), load(['b', 'a']), load(['a'])]);
    await load(['a', 'b']);
    expect(fetchFeedback).toHaveBeenCalledTimes(1);
    expect(useMatchFeedbackStore.getState().available).toBe(true);
    expect(useMatchFeedbackStore.getState().votes.a?.vote).toBe('good');
    expect('b' in useMatchFeedbackStore.getState().votes).toBe(true);
  });

  it('stops asking once the endpoint is missing', async () => {
    fetchFeedback.mockResolvedValue({ available: false, items: {} });
    await useMatchFeedbackStore.getState().load(['a']);
    await useMatchFeedbackStore.getState().load(['b']);
    expect(fetchFeedback).toHaveBeenCalledTimes(1);
    expect(useMatchFeedbackStore.getState().available).toBe(false);
  });

  it('a transient failure leaves availability unknown and the next load retries', async () => {
    fetchFeedback
      .mockResolvedValueOnce({ available: null, items: {} })
      .mockResolvedValueOnce({ available: true, items: {} });
    await useMatchFeedbackStore.getState().load(['a']);
    expect(useMatchFeedbackStore.getState().available).toBeNull();
    await useMatchFeedbackStore.getState().load(['a']);
    expect(fetchFeedback).toHaveBeenCalledTimes(2);
    expect(useMatchFeedbackStore.getState().available).toBe(true);
  });

  it('marks a listing as saving while its vote is in flight', async () => {
    let resolve: (v: unknown) => void = () => {};
    put.mockReturnValue(new Promise((r) => (resolve = r)));
    const pending = useMatchFeedbackStore.getState().vote('a', 'good', { source: 'shortlist' });
    expect(useMatchFeedbackStore.getState().saving.a).toBe(true);
    resolve({
      feedback: { opportunity_id: 'a', vote: 'good' },
      avoid_countries: [],
      avoid_changed: false,
    });
    await pending;
    expect(useMatchFeedbackStore.getState().saving.a).toBe(false);
  });

  it('a vote is optimistic and reverts when the save fails', async () => {
    let reject: (e: Error) => void = () => {};
    put.mockReturnValue(new Promise((_, r) => (reject = r)));
    const pending = useMatchFeedbackStore
      .getState()
      .vote('a', 'not_for_me', { source: 'shortlist' });
    expect(useMatchFeedbackStore.getState().votes.a?.vote).toBe('not_for_me');
    reject(new Error('API 502'));
    await expect(pending).rejects.toThrow('API 502');
    expect(useMatchFeedbackStore.getState().votes.a).toBeUndefined();
  });
});
