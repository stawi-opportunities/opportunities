import { rpc, toRpcError } from '@/api/posts';

/** An application as the seeker sees it (ats.v1.Application, the parts we use). */
export interface MyApplication {
  id: string;
  jobId: string;
  jobTitle: string;
  employerName: string;
  stage: string;
  status: string;
  createdAt: string;
}

const str = (v: unknown): string => (typeof v === 'string' ? v : '');

export function toApplication(w: Record<string, unknown> | undefined): MyApplication {
  const a = w ?? {};
  return {
    id: str(a.id),
    jobId: str(a.jobId),
    jobTitle: str(a.jobTitle),
    employerName: str(a.employerName),
    stage: str(a.stage) || 'applied',
    status: str(a.status) || 'active',
    createdAt: str(a.createdAt),
  };
}

export const COVER_NOTE_MAX = 4000;

/** What applying ended in, as something the panel can show. */
export type ApplyOutcome =
  | { kind: 'applied'; application: MyApplication; created: boolean }
  /** The job is not open (closed, expired, or not listed). */
  | { kind: 'closed' }
  /** 20 applications an hour at most. */
  | { kind: 'limit' }
  | { kind: 'signin' }
  /** The ATS cannot be reached, or has no ApplyToJob (an older backend). */
  | { kind: 'unavailable' }
  | { kind: 'error' };

/**
 * AtsService.ApplyToJob: apply with consent (the statement is stored on the
 * application) and an optional note. The idempotency key makes a resend
 * after a lost answer the same application.
 */
export async function applyToJob(
  jobId: string,
  coverNote: string,
  idempotencyKey: string
): Promise<ApplyOutcome> {
  try {
    const note = coverNote.trim();
    const r = await rpc<{ application?: Record<string, unknown>; created?: boolean }>(
      'ApplyToJob',
      { job_id: jobId, consent: true, ...(note ? { cover_note: note } : {}) },
      { idempotencyKey }
    );
    return {
      kind: 'applied',
      application: toApplication(r.application),
      created: r.created === true,
    };
  } catch (e) {
    return outcomeOf(e);
  }
}

export function outcomeOf(e: unknown): ApplyOutcome {
  const err = toRpcError(e);
  switch (err.code) {
    case 'not_found':
      // A Connect not_found is "not open"; a plain 404 is no RPC at all.
      return err.connect ? { kind: 'closed' } : { kind: 'unavailable' };
    case 'resource_exhausted':
      return { kind: 'limit' };
    case 'unauthenticated':
      return { kind: 'signin' };
    case 'unimplemented':
    case 'unavailable':
    case 'deadline_exceeded':
      return { kind: 'unavailable' };
    case 'internal':
      // A 5xx without a Connect body is a gateway/proxy failure.
      return err.connect ? { kind: 'error' } : { kind: 'unavailable' };
    default:
      return { kind: 'error' };
  }
}

/** A per-attempt key, so a resend after a dropped answer applies once. */
export function newApplyKey(): string {
  const r =
    typeof crypto !== 'undefined' && 'randomUUID' in crypto
      ? crypto.randomUUID()
      : `${Date.now()}-${Math.random().toString(36).slice(2, 12)}`;
  return `apply_${r}`;
}

/** AtsService.ListMyApplications, newest first (follows next_page_token). */
export async function listMyApplications(): Promise<MyApplication[]> {
  const out: MyApplication[] = [];
  let token = '';
  for (let i = 0; i < 5; i++) {
    const r = await rpc<{ applications?: Record<string, unknown>[]; nextPageToken?: string }>(
      'ListMyApplications',
      { page_size: 100, ...(token ? { page_token: token } : {}) }
    );
    out.push(...(r.applications ?? []).map(toApplication));
    const next = r.nextPageToken ?? '';
    if (!next || next === token) break;
    token = next;
  }
  return out;
}
