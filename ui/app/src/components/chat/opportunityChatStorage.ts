/**
 * Client-side persistence for the shared multi-job opportunity chat.
 *
 * The listing in view is ephemeral: it is sent with a turn as context and
 * never stored. A job enters the transcript only when the seeker writes about
 * it while it is open, as a compact reference (id, title, company) on that
 * user turn. The stored transcript is bounded.
 */

import type { OnboardingChatFields, OnboardingChatMessage } from '@/api/candidates';

/** Compact record of a job the seeker engaged with in chat. */
export type ChatJobRef = {
  id: string;
  slug?: string;
  title: string;
  company?: string;
};

export type OpportunityChatMessage = OnboardingChatMessage & {
  /** Set on a user turn: the job it was written about. */
  job?: ChatJobRef;
};

const STORAGE_KEY = 'stawi.opportunity.chat.v2';
/** v1 stored a "You're viewing …" turn and a full job card per listing view. */
const LEGACY_KEY = 'stawi.opportunity.chat.v1';

/** Messages kept in the stored transcript. */
export const MAX_STORED_MESSAGES = 40;
/** Messages and characters sent to the server as history with a turn. */
export const MAX_HISTORY_MESSAGES = 12;
export const MAX_HISTORY_CHARS = 6000;
/** Distinct jobs remembered for one conversation. */
export const MAX_JOB_REFS = 10;

export type OpportunityChatStore = {
  messages: OpportunityChatMessage[];
  fields: OnboardingChatFields;
  /** Each job discussed, once, most recent last. */
  jobs: ChatJobRef[];
  updated_at: string;
};

const LISTING_MARKER = 'CURRENT LISTING (in view on the page)';

/** Drops CV fields that hold a job listing (older code stored them there). */
export function scrubListingFields(fields: OnboardingChatFields | undefined): OnboardingChatFields {
  const out: Record<string, unknown> = { ...(fields ?? {}) };
  for (const key of ['extra_info', 'capabilities']) {
    const v = out[key];
    if (typeof v === 'string' && v.trim().startsWith(LISTING_MARKER)) delete out[key];
  }
  return out as OnboardingChatFields;
}

function isViewOnlyTurn(m: { role?: string; content?: string }): boolean {
  const c = (m.content ?? '').trim();
  if (!c) return true;
  if (c.startsWith('[Viewing opportunity:')) return true;
  return m.role === 'assistant' && c.startsWith("You're viewing ");
}

/** Drops what a v1 store auto-collected on every listing view. */
export function migrateLegacy(raw: unknown): OpportunityChatStore | null {
  if (!raw || typeof raw !== 'object') return null;
  const legacy = raw as { messages?: unknown; fields?: OnboardingChatFields };
  if (!Array.isArray(legacy.messages)) return null;
  const messages = validMessages(legacy.messages)
    .filter((m) => !isViewOnlyTurn(m))
    .map((m) => ({ role: m.role, content: m.content }));
  return {
    messages: capMessages(messages),
    fields: scrubListingFields(legacy.fields),
    jobs: [],
    updated_at: '',
  };
}

export function loadOpportunityChat(): OpportunityChatStore | null {
  if (typeof window === 'undefined') return null;
  try {
    const raw = sessionStorage.getItem(STORAGE_KEY);
    const legacy = sessionStorage.getItem(LEGACY_KEY);
    if (legacy) sessionStorage.removeItem(LEGACY_KEY);
    if (raw) {
      const parsed = JSON.parse(raw) as OpportunityChatStore;
      if (!parsed || !Array.isArray(parsed.messages)) return null;
      return {
        messages: capMessages(validMessages(parsed.messages)),
        fields: scrubListingFields(parsed.fields),
        jobs: dedupeJobs(
          (Array.isArray(parsed.jobs) ? parsed.jobs : [])
            .map(validJob)
            .filter((j): j is ChatJobRef => !!j)
        ),
        updated_at: parsed.updated_at ?? '',
      };
    }
    if (!legacy) return null;
    const migrated = migrateLegacy(JSON.parse(legacy));
    if (migrated) saveOpportunityChat(migrated);
    return migrated;
  } catch {
    return null;
  }
}

export function saveOpportunityChat(store: OpportunityChatStore): void {
  if (typeof window === 'undefined') return;
  try {
    sessionStorage.setItem(
      STORAGE_KEY,
      JSON.stringify({
        messages: capMessages(store.messages),
        fields: store.fields,
        jobs: dedupeJobs(store.jobs),
        updated_at: new Date().toISOString(),
      })
    );
  } catch {
    /* quota / private mode */
  }
}

/** Drops stored messages that are not well formed (a corrupt or tampered store). */
export function validMessages(raw: unknown): OpportunityChatMessage[] {
  if (!Array.isArray(raw)) return [];
  const out: OpportunityChatMessage[] = [];
  for (const m of raw) {
    if (!m || typeof m !== 'object') continue;
    const { role, content, job } = m as Record<string, unknown>;
    if ((role !== 'user' && role !== 'assistant') || typeof content !== 'string') continue;
    const ref = validJob(job);
    out.push({ role, content, ...(ref ? { job: ref } : {}) });
  }
  return out;
}

function validJob(raw: unknown): ChatJobRef | undefined {
  if (!raw || typeof raw !== 'object') return undefined;
  const { id, slug, title, company } = raw as Record<string, unknown>;
  if (typeof id !== 'string' || !id || typeof title !== 'string' || !title) return undefined;
  return {
    id,
    title,
    ...(typeof slug === 'string' && slug ? { slug } : {}),
    ...(typeof company === 'string' && company ? { company } : {}),
  };
}

export function capMessages(messages: OpportunityChatMessage[]): OpportunityChatMessage[] {
  return messages.length > MAX_STORED_MESSAGES
    ? messages.slice(messages.length - MAX_STORED_MESSAGES)
    : messages;
}

/** Each job once (latest position wins), capped to the most recent. */
export function dedupeJobs(jobs: ChatJobRef[]): ChatJobRef[] {
  const out: ChatJobRef[] = [];
  for (const j of jobs) {
    if (!j?.id || !j.title) continue;
    const i = out.findIndex((o) => o.id === j.id);
    if (i >= 0) out.splice(i, 1);
    out.push(j);
  }
  return out.length > MAX_JOB_REFS ? out.slice(out.length - MAX_JOB_REFS) : out;
}

/** The compact reference for a listing: never its description. */
export function jobRefFromSnap(snap: {
  id?: string;
  slug: string;
  title: string;
  issuing_entity?: string;
}): ChatJobRef {
  return {
    id: snap.id || snap.slug,
    slug: snap.slug,
    title: snap.title,
    company: snap.issuing_entity || undefined,
  };
}

/**
 * Records one engaged turn: the user's message tagged with the job in view,
 * then the assistant's reply. The job is added to the store's job list once.
 */
export function appendEngagedTurn(
  store: OpportunityChatStore,
  turn: { user: string; reply: string; job?: ChatJobRef; fields?: OnboardingChatFields }
): OpportunityChatStore {
  const messages: OpportunityChatMessage[] = [
    ...store.messages,
    { role: 'user', content: turn.user, ...(turn.job ? { job: turn.job } : {}) },
    { role: 'assistant', content: turn.reply },
  ];
  return {
    messages: capMessages(messages),
    fields: turn.fields ?? store.fields,
    jobs: turn.job ? dedupeJobs([...store.jobs, turn.job]) : store.jobs,
    updated_at: store.updated_at,
  };
}

/** Bounded tail of the transcript sent with a turn. */
export function historyForApi(raw: OpportunityChatMessage[]): OpportunityChatMessage[] {
  const messages = validMessages(raw);
  const out: OpportunityChatMessage[] = [];
  let chars = 0;
  for (let i = messages.length - 1; i >= 0 && out.length < MAX_HISTORY_MESSAGES; i--) {
    const m = messages[i];
    if (!m) continue;
    if (out.length > 0 && chars + m.content.length > MAX_HISTORY_CHARS) break;
    chars += m.content.length;
    out.unshift({
      role: m.role,
      content: m.content.slice(0, MAX_HISTORY_CHARS),
      ...(m.job ? { job: m.job } : {}),
    });
  }
  return out;
}

/** Whether a user turn's job differs from the previous user turn's job. */
export function startsJobRun(messages: OpportunityChatMessage[], index: number): boolean {
  const job = messages[index]?.job;
  if (!job) return false;
  for (let i = index - 1; i >= 0; i--) {
    const prev = messages[i];
    if (prev?.role === 'user') return prev.job?.id !== job.id;
  }
  return true;
}
