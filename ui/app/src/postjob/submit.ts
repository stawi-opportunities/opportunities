import { postsApi, toRpcError, type PostResult } from '@/api/posts';
import { newIdempotencyKey } from '@/postjob/form';
import {
  pendingStore,
  type PendingRequest,
  type PendingStore,
  type PostChoice,
  type PostJobRequest,
} from '@/postjob/pending';

export interface PostAttempt extends PostChoice, Omit<PostJobRequest, 'separate'> {
  /** Another opening of a job the poster already has. */
  separate?: boolean;
}

type Api = Pick<typeof postsApi, 'createPost' | 'renewMyPost' | 'getMyPost'>;

/** An answer, and the choice it is for: an earlier one when that took effect. */
export interface RenewResult extends PostResult {
  applied: PostChoice;
}

/** Refusals: the server looked at this request and did nothing. */
const REFUSED = [
  'invalid_argument',
  'failed_precondition',
  'permission_denied',
  'resource_exhausted',
  'not_found',
  'already_exists',
  'out_of_range',
  'unimplemented',
];

/**
 * Whether e proves that the request sent under this key had no effect. Once
 * a send of the key was lost, only a refusal of the request itself does: a
 * server that is down, or asks to sign in, says nothing of the lost send.
 */
function refused(e: unknown, lost: boolean): boolean {
  const err = toRpcError(e);
  if (!err.connect) return false;
  return (
    REFUSED.includes(err.code) ||
    (!lost && (err.code === 'unavailable' || err.code === 'unauthenticated'))
  );
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

export interface PostSubmitter {
  post: (attempt: PostAttempt) => Promise<PostResult>;
  renew: (postId: string, choice: PostChoice) => Promise<RenewResult>;
  /** The last job whose request got no answer, to offer it again after a reload. */
  unanswered: () => (PostJobRequest & PostChoice) | null;
  /** The poster moved on: no job is offered again. */
  settle: () => void;
}

/**
 * Posts a job, and pays for a post, at most once whichever button is tapped
 * after an answer was lost.
 *
 * A request key names one exact request. When its answer is lost the same
 * tap sends the same key again, also after a reload (store). Another choice
 * for the same job first repeats the lost request under its key, which
 * returns what it made (or makes it now), and then pays for that post the
 * way just chosen. A job whose post still waits for payment is paid for,
 * not posted again.
 *
 * Any change to the form is another request with its own key. The server
 * refuses it when the poster already has such a job (similarPostId), unless
 * they said it is a separate opening.
 */
export function createPostSubmitter(
  store: PendingStore = pendingStore(''),
  api: Api = postsApi,
  newKey: () => string = newIdempotencyKey
): PostSubmitter {
  const { open, made } = store.load();
  const save = () => store.save({ open, made });

  /** The post of job when it still waits for payment, else null. */
  const unpaidPost = async (job: string): Promise<string | null> => {
    const id = made[job];
    if (!id) return null;
    try {
      if ((await api.getMyPost(id)).status === 'awaiting_payment') return id;
    } catch (e) {
      if (toRpcError(e).code !== 'not_found') throw e;
    }
    delete made[job];
    return null;
  };

  const send = ({ key, choice, postId, job }: PendingRequest): Promise<PostResult> => {
    const { days, posts, currency, rateId } = choice;
    if (postId) return api.renewMyPost(postId, days, posts, currency, key, rateId);
    const { input, draftToken, separate } = job!;
    return api.createPost(input, days, posts, key, draftToken, currency, rateId, separate);
  };

  const run = async (
    id: string,
    postId: string | null,
    choice: PostChoice,
    job: PostJobRequest | null
  ): Promise<RenewResult> => {
    let current: string | null = postId;
    for (;;) {
      let req = open[id];
      if (!req) {
        const to = current ?? (await unpaidPost(id));
        req = open[id] = { key: newKey(), choice, postId: to, lost: false, job };
        save();
      }
      let res: PostResult;
      try {
        res = await send(req);
      } catch (e) {
        if (!refused(e, req.lost)) {
          req.lost = true;
          save();
          throw e;
        }
        delete open[id];
        // The post was closed or removed meanwhile: this is a new one.
        const gone =
          job && req.postId && ['not_found', 'failed_precondition'].includes(toRpcError(e).code);
        if (gone) {
          delete made[id];
          current = null;
        }
        save();
        // An earlier choice was refused: try the one just made.
        if (gone || !same(req.choice, choice)) continue;
        throw e;
      }
      delete open[id];
      // Already up (the free post, or one paid for earlier): nothing to pay.
      const done = same(req.choice, choice) || !res.payment;
      // Not paid yet: the same job goes on with this post.
      if (job && res.payment && !(done && job.separate)) made[id] = res.post.id;
      else delete made[id];
      save();
      if (done) return { ...res, applied: req.choice };
      current = res.post.id;
    }
  };

  const settle = () => {
    for (const r of Object.values(open)) r.quiet = true;
    save();
  };

  return {
    post: async ({ input, draftToken, separate = false, days, posts, currency, rateId }) => {
      const { post, payment } = await run(
        JSON.stringify([input, separate]),
        null,
        { days, posts, currency, rateId },
        { input, draftToken, separate }
      );
      settle();
      return { post, payment };
    },
    renew: (postId, { days, posts, currency, rateId }) =>
      run(`post:${postId}`, postId, { days, posts, currency, rateId }, null),
    unanswered: () => {
      const last = Object.values(open)
        .filter((r) => r.job && r.lost && !r.quiet)
        .at(-1);
      return last ? { ...last.job!, ...last.choice } : null;
    },
    settle,
  };
}
