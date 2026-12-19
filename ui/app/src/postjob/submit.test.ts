import { beforeEach, describe, expect, it, vi } from 'vitest';
import { RpcError, type PostInput, type PostResult, type RpcCode } from '@/api/posts';
import { PENDING_KEY, pendingStore } from './pending';
import { createPostSubmitter, type PostAttempt } from './submit';

const input = (town: string) => ({ occupation: 'Cook', town }) as unknown as PostInput;
const local: PostAttempt = { input: input('Kisumu'), days: 30, posts: 2, draftToken: 'dr_1' };
const card: PostAttempt = { ...local, currency: 'USD' };
const otherJob: PostAttempt = { ...local, input: input('Nakuru') };
const result = (id: string, pay: string | null): PostResult =>
  ({ post: { id }, payment: pay ? { paymentId: pay } : null }) as unknown as PostResult;
const lost = () => new RpcError('unavailable', 'network');
const answer = (code: RpcCode) => new RpcError(code, code, 400, true);

const UNSURE: RpcCode[] = ['unavailable', 'internal', 'unauthenticated', 'aborted', 'unknown'];
const REFUSALS: RpcCode[] = [
  'invalid_argument',
  'resource_exhausted',
  'permission_denied',
  'failed_precondition',
];

const api = { createPost: vi.fn(), renewMyPost: vi.fn(), getMyPost: vi.fn() };
let submit: ReturnType<typeof createPostSubmitter>;
beforeEach(() => {
  Object.values(api).forEach((f) => f.mockReset());
  sessionStorage.clear();
  keyNo = 0;
  submit = open();
});
let keyNo = 0;
/** The page opened (or reloaded) by account in this tab. */
const open = (account = 'ann') =>
  createPostSubmitter(pendingStore(account), api, () => `key_${++keyNo}`);
const createKeys = () => api.createPost.mock.calls.map((c) => c[3]);
const renewKeys = () => api.renewMyPost.mock.calls.map((c) => c[4]);

/** A server that keeps the idempotency contract: what took effect, by key. */
function server() {
  const made = new Map<string, PostResult>();
  const down: (RpcError | 'lose')[] = [];
  let posts = 0;
  let pays = 0;
  const status = new Map<string, string>();
  api.getMyPost.mockImplementation(async (id: string) => ({
    id,
    status: status.get(id) ?? 'awaiting_payment',
  }));
  const serve = (key: string, effect: () => PostResult) => {
    const fault = down.shift();
    if (fault && fault !== 'lose') throw fault;
    if (!made.has(key)) made.set(key, effect());
    if (fault === 'lose') throw lost();
    return made.get(key)!;
  };
  api.createPost.mockImplementation(async (_i, _d, _p, key: string) =>
    serve(key, () => result(`p${++posts}`, `pay${++pays}`))
  );
  api.renewMyPost.mockImplementation(async (id: string, _d, _p, _c, key: string) =>
    serve(key, () => result(id, `pay${++pays}`))
  );
  return {
    fail: (...f: (RpcError | 'lose')[]) => down.push(...f),
    posts: () => posts,
    set: (id: string, st: string) => status.set(id, st),
  };
}

describe('posting a job', () => {
  it('uses a new key for each post', async () => {
    const s = server();
    await submit.post(local);
    s.set('p1', 'open');
    await submit.post(local);
    expect(createKeys()).toEqual(['key_1', 'key_2']);
  });

  it('goes on with the post while it is not paid for, also after a reload', async () => {
    const s = server();
    await submit.post(local);
    expect((await submit.post(local)).post.id).toBe('p1');
    submit = open();
    expect((await submit.post(card)).post.id).toBe('p1');
    expect(s.posts()).toBe(1);
    expect(api.renewMyPost).toHaveBeenCalledTimes(2);
  });

  it('posts a separate opening each time the poster asks for one', async () => {
    const s = server();
    await submit.post(local);
    await submit.post({ ...local, separate: true });
    await submit.post({ ...local, separate: true });
    expect(s.posts()).toBe(3);
    expect(api.createPost.mock.calls.map((c) => c[7])).toEqual([false, true, true]);
  });

  it('repeats a lost request after a reload, whichever way it is paid', async () => {
    const s = server();
    s.fail('lose');
    await expect(submit.post(local)).rejects.toThrow('network');
    submit = open();
    expect(submit.unanswered()).toMatchObject({ input: local.input, days: 30, posts: 2 });
    // The draft link is used up by now: the request is repeated as it was.
    expect((await submit.post({ ...card, draftToken: null })).post.id).toBe('p1');
    expect(api.createPost.mock.calls[1]).toEqual(api.createPost.mock.calls[0]);
    expect(s.posts()).toBe(1);
    expect(submit.unanswered()).toBeNull();
  });

  it('a page closed while sending repeats the request', async () => {
    const s = server();
    s.fail('lose');
    const sent = submit.post(local).catch(() => 'cut off');
    await vi.waitFor(() => expect(api.createPost).toHaveBeenCalled());
    submit = open(); // reloaded before any answer
    expect(await sent).toBe('cut off');
    await submit.post(local);
    expect(createKeys()).toEqual(['key_1', 'key_1']);
    expect(s.posts()).toBe(1);
  });

  it('offers a lost job again until the poster moves on, and never to another account', async () => {
    const s = server();
    s.fail('lose');
    await expect(submit.post(local)).rejects.toThrow();
    expect(open().unanswered()).not.toBeNull();
    open().settle();
    expect(open().unanswered()).toBeNull();
    expect(sessionStorage.getItem(PENDING_KEY)).toContain('Kisumu');
    expect(open('ben').unanswered()).toBeNull();
    expect(sessionStorage.getItem(PENDING_KEY)).toBeNull();
    await open('ben').post(local);
    expect(createKeys()).toEqual(['key_1', 'key_2']);
  });

  it('repeats a lost request with its key', async () => {
    const s = server();
    s.fail('lose');
    await expect(submit.post(local)).rejects.toThrow('network');
    expect(await submit.post(local)).toEqual(result('p1', 'pay1'));
    expect(createKeys()).toEqual(['key_1', 'key_1']);
    expect(api.renewMyPost).not.toHaveBeenCalled();
  });

  describe.each(UNSURE)('after a lost answer and then "%s"', (code) => {
    it.each([
      ['the same', local],
      ['the other', card],
    ])('%s pay button makes one post', async (_name, next) => {
      const s = server();
      s.fail('lose', answer(code), answer(code));
      await expect(submit.post(local)).rejects.toThrow('network');
      await expect(submit.post(local)).rejects.toThrow(code);
      await expect(submit.post(next)).rejects.toThrow(code);
      const { post, payment } = await submit.post(next);
      expect(post.id).toBe('p1');
      expect(payment).not.toBeNull();
      expect(s.posts()).toBe(1);
      expect(new Set(createKeys())).toEqual(new Set(['key_1']));
    });
  });

  it.each(REFUSALS)('"%s" after a lost answer frees the key', async (code) => {
    const s = server();
    api.createPost.mockRejectedValueOnce(lost());
    s.fail(answer(code));
    await expect(submit.post(local)).rejects.toThrow('network');
    await expect(submit.post(local)).rejects.toThrow(code);
    await submit.post(local);
    expect(createKeys()).toEqual(['key_1', 'key_1', 'key_2']);
  });

  it('the card button works at once when the local checkout is down', async () => {
    const s = server();
    s.fail(answer('unavailable'));
    await expect(submit.post(local)).rejects.toThrow('unavailable');
    await submit.post(card);
    expect(createKeys()).toEqual(['key_1', 'key_2']);
    expect(api.createPost).toHaveBeenLastCalledWith(
      card.input,
      30,
      2,
      'key_2',
      'dr_1',
      'USD',
      undefined,
      false
    );
    expect(s.posts()).toBe(1);
  });

  it('a rate changed after a lost answer: the lost request keeps its own, the next payment has the new one', async () => {
    const s = server();
    s.fail('lose');
    await expect(submit.post({ ...local, rateId: 'r1' })).rejects.toThrow('network');
    expect(await submit.post({ ...local, rateId: 'r2' })).toEqual(result('p1', 'pay2'));
    expect(api.createPost.mock.calls.map((c) => c[6])).toEqual(['r1', 'r1']);
    expect(api.renewMyPost.mock.calls.map((c) => c[5])).toEqual(['r2']);
    expect(s.posts()).toBe(1);
  });

  it('after a lost answer the other way to pay pays for the same post', async () => {
    const s = server();
    s.fail('lose');
    await expect(submit.post(local)).rejects.toThrow('network');
    expect(await submit.post(card)).toEqual(result('p1', 'pay2'));
    // The lost request is repeated exactly: same key, same body.
    expect(api.createPost.mock.calls[1]).toEqual(api.createPost.mock.calls[0]);
    expect(api.renewMyPost).toHaveBeenCalledExactlyOnceWith('p1', 30, 2, 'USD', 'key_2', undefined);
  });

  it('keeps the post and the key when that payment is lost too', async () => {
    const s = server();
    s.fail('lose');
    await expect(submit.post(local)).rejects.toThrow();
    api.renewMyPost.mockRejectedValueOnce(lost());
    await expect(submit.post(card)).rejects.toThrow('network');
    expect((await submit.post(card)).post.id).toBe('p1');
    expect(api.createPost).toHaveBeenCalledTimes(2);
    expect(renewKeys()).toEqual(['key_2', 'key_2']);
  });

  it.each<RpcCode>(['unavailable', 'unauthenticated', 'resource_exhausted', 'invalid_argument'])(
    'keeps the post when its payment is refused with "%s"',
    async (code) => {
      const s = server();
      s.fail('lose');
      await expect(submit.post(local)).rejects.toThrow('network');
      api.renewMyPost.mockRejectedValueOnce(answer(code)).mockRejectedValueOnce(answer(code));
      await expect(submit.post(card)).rejects.toThrow(code);
      await expect(submit.post(card)).rejects.toThrow(code);
      const { post, payment } = await submit.post(local);
      expect(post.id).toBe('p1');
      expect(payment).not.toBeNull();
      expect(s.posts()).toBe(1);
      expect(api.createPost).toHaveBeenCalledTimes(2);
      expect(renewKeys()).toEqual(['key_2', 'key_3', 'key_4']);
      expect(api.renewMyPost).toHaveBeenLastCalledWith('p1', 30, 2, undefined, 'key_4', undefined);
    }
  );

  it('posts another job as a new one after a lost answer, and leaves the first alone', async () => {
    const s = server();
    s.fail('lose');
    await expect(submit.post(local)).rejects.toThrow();
    expect((await submit.post(otherJob)).post.id).toBe('p2');
    expect(createKeys()).toEqual(['key_1', 'key_2']);
    expect(api.createPost.mock.calls[1]![0]).toEqual(otherJob.input);
    // The first job is still known by its own key.
    expect((await submit.post(local)).post.id).toBe('p1');
    expect(s.posts()).toBe(2);
  });

  it('charges nothing more when the lost request already put the post up', async () => {
    api.createPost.mockRejectedValueOnce(lost()).mockResolvedValueOnce(result('p1', null));
    await expect(submit.post(local)).rejects.toThrow();
    expect(await submit.post(card)).toEqual(result('p1', null));
    expect(api.renewMyPost).not.toHaveBeenCalled();
  });

  it('makes the choice just tapped when the lost one turns out refused', async () => {
    api.createPost
      .mockRejectedValueOnce(lost())
      .mockRejectedValueOnce(answer('invalid_argument'))
      .mockResolvedValueOnce(result('p1', 'a'));
    await expect(submit.post(local)).rejects.toThrow();
    expect(await submit.post(card)).toEqual(result('p1', 'a'));
    expect(createKeys()).toEqual(['key_1', 'key_1', 'key_2']);
  });

  it('posts anew when the earlier post was closed meanwhile', async () => {
    api.createPost
      .mockRejectedValueOnce(lost())
      .mockResolvedValueOnce(result('p1', 'a'))
      .mockResolvedValueOnce(result('p2', 'b'));
    api.renewMyPost.mockRejectedValueOnce(answer('failed_precondition'));
    await expect(submit.post(local)).rejects.toThrow();
    expect(await submit.post(card)).toEqual(result('p2', 'b'));
  });
});

describe('adding days to a post', () => {
  const month = { days: 30, posts: 1 };

  it('repeats a lost request with its key, so one credit is spent', async () => {
    const s = server();
    s.fail('lose', answer('unavailable'));
    await expect(submit.renew('p1', month)).rejects.toThrow('network');
    await expect(submit.renew('p1', month)).rejects.toThrow('unavailable');
    await submit.renew('p1', month);
    expect(renewKeys()).toEqual(['key_1', 'key_1', 'key_1']);
    // Answered: more days are a new request.
    await submit.renew('p1', month);
    expect(renewKeys()[3]).toBe('key_2');
  });

  it('says which request took effect, and lets the poster add the rest', async () => {
    api.renewMyPost
      .mockRejectedValueOnce(lost())
      .mockResolvedValueOnce(result('p1', null))
      .mockResolvedValueOnce(result('p1', null));
    const two = { days: 60, posts: 1 };
    await expect(submit.renew('p1', month)).rejects.toThrow();
    expect((await submit.renew('p1', two)).applied.days).toBe(30);
    expect((await submit.renew('p1', two)).applied.days).toBe(60);
    expect(renewKeys()).toEqual(['key_1', 'key_1', 'key_2']);
  });

  it('keeps posts apart, and never creates one', async () => {
    api.renewMyPost
      .mockRejectedValueOnce(lost())
      .mockResolvedValueOnce(result('p2', null))
      .mockRejectedValueOnce(answer('not_found'));
    await expect(submit.renew('p1', month)).rejects.toThrow();
    await submit.renew('p2', month);
    await expect(submit.renew('p1', month)).rejects.toThrow('not_found');
    expect(renewKeys()).toEqual(['key_1', 'key_2', 'key_1']);
    expect(api.createPost).not.toHaveBeenCalled();
  });
});
