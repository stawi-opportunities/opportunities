/**
 * Where a seeker's application stands, and how they applied. Both live on
 * the server (PUT /matching/me/applications/{opportunity_id}/stage) so they
 * follow the seeker to any device. Older versions kept stages in this
 * browser only; migrateLocalStages moves those to the server once.
 */

export type ApplicationStage =
  | 'applied'
  | 'responded'
  | 'interview'
  | 'offer'
  | 'hired'
  | 'rejected';

export type ApplyChannel = 'online' | 'phone' | 'in_person';

export const STAGES: { id: ApplicationStage; label: string }[] = [
  { id: 'applied', label: 'Applied' },
  { id: 'responded', label: 'They replied' },
  { id: 'interview', label: 'Interview' },
  { id: 'offer', label: 'Offer' },
  { id: 'hired', label: 'Got the job' },
  { id: 'rejected', label: 'Not chosen' },
];

export const CHANNELS: { id: ApplyChannel; label: string }[] = [
  { id: 'online', label: 'Online' },
  { id: 'phone', label: 'By phone' },
  { id: 'in_person', label: 'In person' },
];

/** The key older versions kept stages under, by opportunity id. */
export const LOCAL_STAGES_KEY = 'stawi.application.stage.overrides.v1';

export function isStage(v: unknown): v is ApplicationStage {
  return typeof v === 'string' && STAGES.some((s) => s.id === v);
}

export function isChannel(v: unknown): v is ApplyChannel {
  return typeof v === 'string' && CHANNELS.some((c) => c.id === v);
}

export function stageLabel(stage: ApplicationStage): string {
  return STAGES.find((s) => s.id === stage)?.label ?? stage;
}

/** Platform statuses (pkg/applications) that say where an application stands. */
const STATUS_STAGE: Record<string, ApplicationStage> = {
  screening: 'responded',
  interview: 'interview',
  offer: 'offer',
  accepted: 'hired',
  rejected: 'rejected',
};

/**
 * The stage to show: the server's stage, else (an older server without it)
 * what the platform status says, else applied.
 */
export function stageOfApplication(app?: { stage?: string; status?: string }): ApplicationStage {
  if (isStage(app?.stage)) return app.stage;
  return (app?.status && STATUS_STAGE[app.status]) || 'applied';
}

function readLocal(): Record<string, unknown> | null {
  try {
    const raw = localStorage.getItem(LOCAL_STAGES_KEY);
    if (!raw) return null;
    try {
      const parsed = JSON.parse(raw);
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? parsed : {};
    } catch {
      return {};
    }
  } catch {
    return null; // storage blocked: nothing we can read
  }
}

function writeLocal(left: Record<string, ApplicationStage>): void {
  try {
    if (Object.keys(left).length === 0) localStorage.removeItem(LOCAL_STAGES_KEY);
    else localStorage.setItem(LOCAL_STAGES_KEY, JSON.stringify(left));
  } catch {
    /* storage blocked */
  }
}

/**
 * The API's answer that this seeker has no application for the opportunity,
 * so the stage has nowhere to go. A bare 404 (an older server without the
 * endpoint, a gateway) is not that, and keeps the stage for a later load.
 */
function isApplicationGone(err: unknown): boolean {
  return (
    err instanceof Error &&
    /^API 404\b/.test(err.message) &&
    err.message.includes('application_not_found')
  );
}

/**
 * Pushes stages kept in this browser by older versions to the server, then
 * clears them. `push` should only fill a stage the server does not have yet
 * (if_unset), so a newer stage set on another device wins. A stage the
 * server could not take (offline, 5xx) stays here and is retried on the
 * next load; one for an application the server does not know is dropped.
 */
export async function migrateLocalStages(
  push: (opportunityId: string, stage: ApplicationStage) => Promise<unknown>
): Promise<void> {
  const local = readLocal();
  if (local === null) return;
  const entries = Object.entries(local).filter((e): e is [string, ApplicationStage] =>
    isStage(e[1])
  );
  const results = await Promise.allSettled(entries.map(([id, stage]) => push(id, stage)));
  const left: Record<string, ApplicationStage> = {};
  results.forEach((r, i) => {
    if (r.status === 'rejected' && !isApplicationGone(r.reason)) {
      const [id, stage] = entries[i]!;
      left[id] = stage;
    }
  });
  writeLocal(left);
}
