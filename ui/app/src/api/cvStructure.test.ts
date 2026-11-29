import { describe, expect, it, vi } from 'vitest';

vi.mock('@/auth/runtime', () => ({ authRuntime: () => ({}) }));

import { uploadErrorInfo, waitForCVStructure, type MeCVDocument } from './profile';

const doc = (structure_status?: MeCVDocument['structure_status']): MeCVDocument => ({
  ok: true,
  present: true,
  structure_status,
  structure_job_id: 'job1',
});

describe('waitForCVStructure', () => {
  it('polls while processing and resolves with the finished document', async () => {
    const fetchDoc = vi
      .fn<() => Promise<MeCVDocument | null>>()
      .mockResolvedValueOnce(doc('processing'))
      .mockResolvedValueOnce(doc('processing'))
      .mockResolvedValueOnce({ ...doc('done'), profile_fields: { name: 'Jane' } as never });

    const got = await waitForCVStructure('job1', { intervalMs: 1, fetchDoc });

    expect(fetchDoc).toHaveBeenCalledTimes(3);
    expect(got?.structure_status).toBe('done');
  });

  it('resolves with a failed document', async () => {
    const fetchDoc = vi.fn<() => Promise<MeCVDocument | null>>().mockResolvedValue(doc('failed'));

    expect((await waitForCVStructure('job1', { intervalMs: 1, fetchDoc }))?.structure_status).toBe(
      'failed'
    );
  });

  it('gives up with null when still processing at the deadline', async () => {
    const fetchDoc = vi
      .fn<() => Promise<MeCVDocument | null>>()
      .mockResolvedValue(doc('processing'));

    expect(await waitForCVStructure('job1', { intervalMs: 1, timeoutMs: 20, fetchDoc })).toBeNull();
  });
});

describe('waitForCVStructure job matching and abort', () => {
  it('keeps polling while GET still reports an older job', async () => {
    const fetchDoc = vi
      .fn<() => Promise<MeCVDocument | null>>()
      .mockResolvedValueOnce({
        ok: true,
        present: true,
        structure_status: 'done',
        structure_job_id: 'old',
      })
      .mockResolvedValueOnce({ ...doc('done'), structure_job_id: 'job1' });

    const got = await waitForCVStructure('job1', { intervalMs: 1, fetchDoc });

    expect(fetchDoc).toHaveBeenCalledTimes(2);
    expect(got?.structure_job_id).toBe('job1');
  });

  it('stops promptly when aborted', async () => {
    const abort = new AbortController();
    const fetchDoc = vi
      .fn<() => Promise<MeCVDocument | null>>()
      .mockResolvedValue(doc('processing'));
    const pending = waitForCVStructure('job1', {
      intervalMs: 60_000,
      signal: abort.signal,
      fetchDoc,
    });

    await vi.waitFor(() => expect(fetchDoc).toHaveBeenCalledTimes(1));
    abort.abort();

    expect(await pending).toBeNull();
    expect(fetchDoc).toHaveBeenCalledTimes(1);
  });
});

describe('uploadErrorInfo', () => {
  it('reads status, code and retry from a rate-limit problem', () => {
    const err = new Error(
      'API 429: {"type":"about:blank","title":"rate_limited","status":429,"detail":"at most 5 CV uploads per 10m0s","retry_after_seconds":600}'
    );
    expect(uploadErrorInfo(err)).toEqual({
      status: 429,
      code: 'rate_limited',
      retryAfterSeconds: 600,
    });
  });

  it('reads a truncated body by pattern', () => {
    expect(
      uploadErrorInfo(new Error('API 413: {"type":"about:blank","title":"document_too_large","sta'))
    ).toEqual({
      status: 413,
      code: 'document_too_large',
    });
  });

  it('returns nothing for non-API errors', () => {
    expect(uploadErrorInfo(new Error('network down'))).toEqual({});
  });
});
