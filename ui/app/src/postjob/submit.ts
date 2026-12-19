import { postsApi, toRpcError, type Post, type PostInput, type PostResult } from '@/api/posts';
import { newIdempotencyKey } from '@/postjob/form';

/** What one tap on a pay (or post) button asks for. */
export interface PostAttempt {
  input: PostInput;
  days: number;
  posts: number;
  draftToken: string | null;
  /** "USD" pays by card in US dollars; omitted is the local price. */
  currency?: 'USD';
  /** The rate of the local amount on the button. */
  rateId?: string;
}

type Api = Pick<typeof postsApi, 'createPost' | 'updateMyPost' | 'renewMyPost'>;

/** The server's own answer: the request is over and its key is free again. */
function answered(e: unknown): boolean {
  const err = toRpcError(e);
  return err.connect && !['aborted', 'deadline_exceeded', 'canceled', 'unknown'].includes(err.code);
}

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/**
 * Posts a job at most once, whichever button is tapped and whatever changed
 * after an answer was lost.
 *
 * A request key names one exact request. When its answer is lost the same
 * tap sends the same key again. Another tap (the other way to pay, or an
 * edited form) first repeats the lost request under its key, which returns
 * the post it made (or makes it now), and then works on that post: its
 * content is updated and a payment is started for the choice just made.
 * It never creates a second post.
 */
export function createPostSubmitter(
  api: Api = postsApi,
  newKey: () => string = newIdempotencyKey
): (attempt: PostAttempt) => Promise<PostResult> {
  let open: { key: string; attempt: PostAttempt; saved?: PostResult } | null = null;

  const submit = async (attempt: PostAttempt): Promise<PostResult> => {
    const current = (open ??= { key: newKey(), attempt });
    if (!current.saved) {
      const first = current.attempt;
      let res: PostResult;
      try {
        res = await api.createPost(
          first.input,
          first.days,
          first.posts,
          current.key,
          first.draftToken,
          first.currency,
          first.rateId
        );
      } catch (e) {
        if (!answered(e)) throw e;
        open = null;
        // The earlier request was refused: nothing was posted.
        if (!same(first, attempt)) return submit(attempt);
        throw e;
      }
      if (same(first, attempt)) {
        open = null;
        return res;
      }
      current.saved = res;
    }
    try {
      let post: Post = current.saved.post;
      if (!same(current.attempt.input, attempt.input)) {
        post = await api.updateMyPost(post.id, attempt.input);
        current.attempt = { ...current.attempt, input: attempt.input };
      }
      // Already up (the free post, or one paid for earlier): nothing to pay.
      const res = current.saved.payment
        ? await api.renewMyPost(
            post.id,
            attempt.days,
            attempt.posts,
            attempt.currency,
            attempt.rateId
          )
        : { post, payment: null };
      open = null;
      return res;
    } catch (e) {
      // Closed or removed meanwhile: this is a new post.
      if (answered(e) && ['not_found', 'failed_precondition'].includes(toRpcError(e).code)) {
        open = null;
        return submit(attempt);
      }
      throw e;
    }
  };
  return submit;
}
