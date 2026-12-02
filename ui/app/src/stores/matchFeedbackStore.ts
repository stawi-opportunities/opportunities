import { create } from 'zustand';
import {
  clearMatchFeedback,
  fetchMatchFeedback,
  putMatchFeedback,
  type FeedbackSource,
  type MatchFeedback,
  type MatchVote,
  type NotForMeReason,
  type PutFeedbackResult,
} from '@/api/matchFeedback';

/**
 * The seeker's match votes, shared by every island on the page (the
 * shortlist cards and both copies of the listing page's fit panel), so a
 * vote shows the same everywhere. `available` is null until the first
 * lookup answers; false means the endpoint is not deployed and no button is
 * shown.
 */
interface MatchFeedbackState {
  available: boolean | null;
  votes: Record<string, MatchFeedback | undefined>;
  /** Listings with a vote being saved: one change at a time per listing. */
  saving: Record<string, boolean>;
  /**
   * The vote each listing had before its last change of vote (what Undo
   * puts back). Refining a not-for-me with a reason keeps the original.
   */
  undoTo: Record<string, MatchFeedback | null>;
  /** The location nudge as the last vote or lookup reported it (null: unknown). */
  avoidCountries: string[] | null;
  setAvoidCountries: (c: string[] | null) => void;
  load: (ids: string[]) => Promise<void>;
  /** Records a vote; resolves with the server's answer and the vote it replaced. */
  vote: (
    id: string,
    vote: MatchVote,
    opts: FeedbackSource & { reason?: NotForMeReason; reason_text?: string }
  ) => Promise<{ result: PutFeedbackResult; previous: MatchFeedback | undefined }>;
  /** Puts back the vote a change replaced (undefined clears it). */
  restore: (
    id: string,
    previous: MatchFeedback | undefined,
    source: FeedbackSource
  ) => Promise<void>;
}

// Listings whose votes are being read, so islands mounting together (the
// listing page renders the fit panel twice) share one request.
const inFlight = new Set<string>();

export const useMatchFeedbackStore = create<MatchFeedbackState>((set, get) => ({
  available: null,
  votes: {},
  saving: {},
  undoTo: {},
  avoidCountries: null,
  setAvoidCountries: (c) => set({ avoidCountries: c }),
  load: async (ids) => {
    const st = get();
    if (st.available === false) return;
    const want = Array.from(new Set(ids)).filter((id) => !(id in st.votes) && !inFlight.has(id));
    if (want.length === 0) return;
    want.forEach((id) => inFlight.add(id));
    try {
      const res = await fetchMatchFeedback(want);
      set((s) => {
        // A transient failure leaves things as they were: the next load retries.
        if (res.available === null) return {};
        if (!res.available) return { available: s.available === true ? true : false };
        const votes = { ...s.votes };
        for (const id of want) if (!(id in votes)) votes[id] = res.items[id];
        return { available: true, votes };
      });
    } finally {
      want.forEach((id) => inFlight.delete(id));
    }
  },
  vote: async (id, vote, opts) => {
    const previous = get().votes[id];
    const priorUndo = get().undoTo[id];
    set((s) => ({
      saving: { ...s.saving, [id]: true },
      // A new kind of vote is undone back to what was there before it.
      undoTo: previous?.vote === vote ? s.undoTo : { ...s.undoTo, [id]: previous ?? null },
    }));
    const optimistic: MatchFeedback = {
      opportunity_id: id,
      vote,
      reason: vote === 'not_for_me' ? (opts.reason ?? '') : '',
      reason_text: opts.reason === 'other' ? opts.reason_text : undefined,
    };
    set((s) => ({ votes: { ...s.votes, [id]: optimistic } }));
    try {
      const result = await putMatchFeedback(id, {
        vote,
        source: opts.source,
        ...(vote === 'not_for_me' && opts.reason ? { reason: opts.reason } : {}),
        ...(vote === 'not_for_me' && opts.reason === 'other' && opts.reason_text
          ? { reason_text: opts.reason_text }
          : {}),
      });
      if (result.feedback) {
        set((s) => ({ votes: { ...s.votes, [id]: result.feedback ?? undefined } }));
      }
      if (result?.avoid_changed) set({ avoidCountries: result.avoid_countries });
      return { result, previous };
    } catch (err) {
      set((s) => ({
        votes: { ...s.votes, [id]: previous },
        undoTo:
          priorUndo === undefined
            ? Object.fromEntries(Object.entries(s.undoTo).filter(([k]) => k !== id))
            : { ...s.undoTo, [id]: priorUndo },
      }));
      throw err;
    } finally {
      set((s) => ({ saving: { ...s.saving, [id]: false } }));
    }
  },
  restore: async (id, previous, source) => {
    const current = get().votes[id];
    set((s) => ({ votes: { ...s.votes, [id]: previous }, saving: { ...s.saving, [id]: true } }));
    try {
      if (!previous) {
        const res = await clearMatchFeedback(id);
        if (res?.avoid_changed) set({ avoidCountries: res.avoid_countries });
      } else {
        const res = await putMatchFeedback(id, {
          vote: previous.vote,
          source: source.source,
          ...(previous.vote === 'not_for_me' && previous.reason
            ? { reason: previous.reason as NotForMeReason }
            : {}),
          ...(previous.reason === 'other' && previous.reason_text
            ? { reason_text: previous.reason_text }
            : {}),
        });
        if (res?.avoid_changed) set({ avoidCountries: res.avoid_countries });
      }
      set((s) => ({
        undoTo: Object.fromEntries(Object.entries(s.undoTo).filter(([k]) => k !== id)),
      }));
    } catch (err) {
      set((s) => ({ votes: { ...s.votes, [id]: current } }));
      throw err;
    } finally {
      set((s) => ({ saving: { ...s.saving, [id]: false } }));
    }
  },
}));

/** Test helper: forget every vote and the endpoint's availability. */
export function resetMatchFeedbackStore() {
  inFlight.clear();
  useMatchFeedbackStore.setState({
    available: null,
    votes: {},
    saving: {},
    undoTo: {},
    avoidCountries: null,
  });
}
