import { beforeEach, describe, expect, it, vi } from 'vitest';
import { RpcError, type PostInput, type PostResult } from '@/api/posts';
import { createPostSubmitter, type PostAttempt } from './submit';

const input = (town: string) => ({ occupation: 'Cook', town }) as unknown as PostInput;
const local: PostAttempt = { input: input('Kisumu'), days: 30, posts: 2, draftToken: 'dr_1' };
const card: PostAttempt = { ...local, currency: 'USD' };
const result = (id: string, pay: string | null): PostResult =>
  ({ post: { id }, payment: pay ? { paymentId: pay } : null }) as unknown as PostResult;
const lost = () => new RpcError('unavailable', 'network');
const refused = (code: 'invalid_argument' | 'not_found' | 'failed_precondition') =>
  new RpcError(code, 'no', 400, true);

const api = { createPost: vi.fn(), updateMyPost: vi.fn(), renewMyPost: vi.fn() };
let submit: ReturnType<typeof createPostSubmitter>;
beforeEach(() => {
  Object.values(api).forEach((f) => f.mockReset());
  let n = 0;
  submit = createPostSubmitter(api, () => `key_${++n}`);
});
const keys = () => api.createPost.mock.calls.map((c) => c[3]);

describe('createPostSubmitter', () => {
  it('uses a new key for each post', async () => {
    api.createPost
      .mockResolvedValueOnce(result('p1', 'a'))
      .mockResolvedValueOnce(result('p2', 'b'));
    await submit(local);
    await submit(local);
    expect(keys()).toEqual(['key_1', 'key_2']);
  });

  it('repeats a lost request with its key', async () => {
    api.createPost.mockRejectedValueOnce(lost()).mockResolvedValueOnce(result('p1', 'a'));
    await expect(submit(local)).rejects.toThrow('network');
    expect(await submit(local)).toEqual(result('p1', 'a'));
    expect(keys()).toEqual(['key_1', 'key_1']);
    expect(api.renewMyPost).not.toHaveBeenCalled();
  });

  it('after a lost answer the other way to pay pays for the same post', async () => {
    api.createPost.mockRejectedValueOnce(lost()).mockResolvedValueOnce(result('p1', 'a'));
    api.renewMyPost.mockResolvedValueOnce(result('p1', 'b'));
    await expect(submit(local)).rejects.toThrow('network');
    expect(await submit(card)).toEqual(result('p1', 'b'));
    // The lost request is repeated exactly: same key, same body.
    expect(api.createPost.mock.calls[1]).toEqual(api.createPost.mock.calls[0]);
    expect(api.renewMyPost).toHaveBeenCalledWith('p1', 30, 2, 'USD', undefined);
    expect(api.updateMyPost).not.toHaveBeenCalled();
  });

  it('keeps the post when that payment is lost too, and takes the edits made since', async () => {
    api.createPost.mockRejectedValueOnce(lost()).mockResolvedValueOnce(result('p1', 'a'));
    api.renewMyPost.mockRejectedValueOnce(lost()).mockResolvedValueOnce(result('p1', 'c'));
    api.updateMyPost.mockResolvedValueOnce({ id: 'p1' });
    await expect(submit(local)).rejects.toThrow();
    const edited = { ...card, input: input('Nakuru') };
    await expect(submit(edited)).rejects.toThrow('network');
    expect(await submit(edited)).toEqual(result('p1', 'c'));
    expect(api.createPost).toHaveBeenCalledTimes(2);
    expect(api.updateMyPost).toHaveBeenCalledExactlyOnceWith('p1', edited.input);
  });

  it('charges nothing more when the lost request already put the post up', async () => {
    api.createPost.mockRejectedValueOnce(lost()).mockResolvedValueOnce(result('p1', null));
    await expect(submit(local)).rejects.toThrow();
    expect(await submit(card)).toEqual(result('p1', null));
    expect(api.renewMyPost).not.toHaveBeenCalled();
  });

  it('posts afresh after a refusal', async () => {
    api.createPost
      .mockRejectedValueOnce(refused('invalid_argument'))
      .mockResolvedValueOnce(result('p1', 'a'));
    await expect(submit(local)).rejects.toThrow('no');
    await submit(card);
    expect(keys()).toEqual(['key_1', 'key_2']);
  });

  it('posts the corrected form when the lost request turns out refused', async () => {
    api.createPost
      .mockRejectedValueOnce(lost())
      .mockRejectedValueOnce(refused('invalid_argument'))
      .mockResolvedValueOnce(result('p1', 'a'));
    await expect(submit(local)).rejects.toThrow();
    expect(await submit(card)).toEqual(result('p1', 'a'));
    expect(keys()).toEqual(['key_1', 'key_1', 'key_2']);
  });

  it('posts anew when the earlier post was closed meanwhile', async () => {
    api.createPost
      .mockRejectedValueOnce(lost())
      .mockResolvedValueOnce(result('p1', 'a'))
      .mockResolvedValueOnce(result('p2', 'b'));
    api.renewMyPost.mockRejectedValueOnce(refused('failed_precondition'));
    await expect(submit(local)).rejects.toThrow();
    expect(await submit(card)).toEqual(result('p2', 'b'));
  });
});
