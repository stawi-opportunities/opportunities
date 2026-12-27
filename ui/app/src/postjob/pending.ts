import type { PostInput } from '@/api/posts';
import { authRuntime } from '@/auth/runtime';

/**
 * The post requests whose answer has not arrived, kept for this tab so that
 * a reload repeats them instead of posting again. They hold what the poster
 * typed: only the account that typed it reads them, and they are removed on
 * sign-out (AuthProvider).
 */

/** How a post is paid for: one tap on a pay (or post) button. */
export interface PostChoice {
  days: number;
  posts: number;
  /** "USD" pays by card in US dollars; omitted is the local price. */
  currency?: 'USD';
  /** The rate of the local amount on the button. */
  rateId?: string;
}

/** The job a request posts. */
export interface PostJobRequest {
  input: PostInput;
  draftToken: string | null;
  /** The poster said this is another opening, not one they already have. */
  separate: boolean;
}

/** One exact request: repeated only as it is, under its key. */
export interface PendingRequest {
  key: string;
  choice: PostChoice;
  /** The post to add days to; null creates it. */
  postId: string | null;
  /** A send of it got no answer, so it may have taken effect. */
  lost: boolean;
  /** The job it posts or pays for; null when it adds days to a listed post. */
  job: PostJobRequest | null;
  /** The poster moved on: not offered again after a reload. */
  quiet?: boolean;
}

export interface PendingState {
  /** Unanswered requests, by the job (or the post) they are for. */
  open: Record<string, PendingRequest>;
  /** The post a job already has, while it may not be paid for. */
  made: Record<string, string>;
}

export interface PendingStore {
  load: () => PendingState;
  save: (s: PendingState) => void;
}

export const PENDING_KEY = 'stawi.postPending';

const empty = (): PendingState => ({ open: {}, made: {} });

/** The store of account owner; without one nothing is kept or read. */
export function pendingStore(owner: string): PendingStore {
  return {
    load: () => {
      if (!owner) return empty();
      try {
        const raw = sessionStorage.getItem(PENDING_KEY);
        if (!raw) return empty();
        const s = JSON.parse(raw) as PendingState & { owner?: string };
        if (s.owner !== owner || !s.open || !s.made) {
          clearPendingPosts();
          return empty();
        }
        // Cut off by the reload: whether they arrived is not known.
        for (const r of Object.values(s.open)) r.lost = true;
        return { open: s.open, made: s.made };
      } catch {
        clearPendingPosts();
        return empty();
      }
    },
    save: (s) => {
      if (!owner) return;
      try {
        if (Object.keys(s.open).length + Object.keys(s.made).length === 0) clearPendingPosts();
        else sessionStorage.setItem(PENDING_KEY, JSON.stringify({ owner, ...s }));
      } catch {
        /* storage blocked: this page still remembers them */
      }
    },
  };
}

/** Forget every pending post (sign-out, or another account). */
export function clearPendingPosts() {
  try {
    sessionStorage.removeItem(PENDING_KEY);
  } catch {
    /* storage blocked */
  }
}

/** The signed-in account's id, "" when it cannot be read. */
export async function currentAccount(): Promise<string> {
  try {
    return String((await authRuntime().getClaims()).sub ?? '');
  } catch {
    return '';
  }
}
