import { postsApi, toRpcError, type PostInput, type PostResult } from '@/api/posts';
import { newIdempotencyKey } from '@/postjob/form';

/** How a post is paid for: one tap on a pay (or post) button. */
export interface PostChoice {
  days: number;
  posts: number;
  /** "USD" pays by card in US dollars; omitted is the local price. */
  currency?: 'USD';
  /** The rate of the local amount on the button. */
  rateId?: string;
}

export interface PostAttempt extends PostChoice {
  input: PostInput;
  draftToken: string | null;
}

type Api = Pick<typeof postsApi, 'createPost' | 'renewMyPost'>;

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

/** A request whose answer has not arrived: repeated only exactly, under its key. */
interface Request {
  key: string;
  choice: PostChoice;
  /** The post to add days to; null creates it. */
  postId: string | null;
  /** A send of it got no answer, so it may have taken effect. */
  lost: boolean;
}

/**
 * Posts a job, and pays for a post, at most once whichever button is tapped
 * after an answer was lost.
 *
 * A request key names one exact request. When its answer is lost the same
 * tap sends the same key again. Another choice for the same job first
 * repeats the lost request under its key, which returns what it made (or
 * makes it now), and then pays for that post the way just chosen. Another
 * job (any change to the form) is a post of its own, with its own key: an
 * earlier post is never overwritten.
 */
export function createPostSubmitter(
  api: Api = postsApi,
  newKey: () => string = newIdempotencyKey
): {
  post: (attempt: PostAttempt) => Promise<PostResult>;
  renew: (postId: string, choice: PostChoice) => Promise<RenewResult>;
} {
  /** Unanswered requests, by the job (or the post) they are for. */
  const open = new Map<string, Request>();
  /** The post a job already has while it is not paid for: never made again. */
  const made = new Map<string, string>();

  const run = async (
    job: string,
    postId: string | null,
    choice: PostChoice,
    create: ((r: Request) => Promise<PostResult>) | null
  ): Promise<RenewResult> => {
    for (;;) {
      let req = open.get(job);
      if (!req) {
        req = { key: newKey(), choice, postId: postId ?? made.get(job) ?? null, lost: false };
        open.set(job, req);
      }
      let res: PostResult;
      try {
        const { days, posts, currency, rateId } = req.choice;
        res = req.postId
          ? await api.renewMyPost(req.postId, days, posts, currency, req.key, rateId)
          : await create!(req);
      } catch (e) {
        if (!refused(e, req.lost)) {
          req.lost = true;
          throw e;
        }
        open.delete(job);
        // The post was closed or removed meanwhile: this is a new one.
        const gone =
          create && req.postId && ['not_found', 'failed_precondition'].includes(toRpcError(e).code);
        if (gone) made.delete(job);
        // An earlier choice was refused: try the one just made.
        if (gone || !same(req.choice, choice)) continue;
        throw e;
      }
      open.delete(job);
      // Already up (the free post, or one paid for earlier): nothing to pay.
      if (same(req.choice, choice) || !res.payment) {
        made.delete(job);
        return { ...res, applied: req.choice };
      }
      made.set(job, res.post.id);
    }
  };

  return {
    post: async ({ input, draftToken, days, posts, currency, rateId }) => {
      const { post, payment } = await run(
        JSON.stringify([input, draftToken]),
        null,
        { days, posts, currency, rateId },
        ({ key, choice: c }) =>
          api.createPost(input, c.days, c.posts, key, draftToken, c.currency, c.rateId)
      );
      return { post, payment };
    },
    renew: (postId, { days, posts, currency, rateId }) =>
      run(`post:${postId}`, postId, { days, posts, currency, rateId }, null),
  };
}
