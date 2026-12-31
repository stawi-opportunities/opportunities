import { authRuntime } from '@/auth/runtime';

/** Where one tracked application came from (provenance, not a split product). */
export type TrackerSource = 'stawi_hire' | 'external';

/** Clean candidate-visible stages for the unified Stawi CV tracker. */
export type TrackerStage =
  | 'applied'
  | 'in_review'
  | 'interview'
  | 'offer'
  | 'hired'
  | 'not_selected'
  | 'withdrawn';

export const TRACKER_STAGES: { id: TrackerStage; label: string }[] = [
  { id: 'applied', label: 'Applied' },
  { id: 'in_review', label: 'In review' },
  { id: 'interview', label: 'Interview' },
  { id: 'offer', label: 'Offer' },
  { id: 'hired', label: 'Hired' },
  { id: 'not_selected', label: 'Not selected' },
  { id: 'withdrawn', label: 'Withdrawn' },
];

export const TRACKER_CHANNELS: { id: string; label: string }[] = [
  { id: 'online', label: 'Online' },
  { id: 'phone', label: 'By phone' },
  { id: 'in_person', label: 'In person' },
];

export interface TrackerApplication {
  application_id: string;
  opportunity_id: string;
  source: TrackerSource;
  source_label: string;
  source_ref?: string;
  job_title: string;
  employer?: string;
  job_url?: string;
  job_source?: string;
  stage: TrackerStage | '';
  submission_confirmed: boolean;
  submission_state: 'confirmed' | 'opened';
  applied_at?: string;
  opened_at: string;
  last_update_at: string;
  last_employer_event_at?: string;
  confirmed_at?: string;
  channel?: string;
  provenance: 'stawi_hire_platform' | 'candidate_update' | 'candidate' | 'opened' | string;
  stage_provenance?: string;
  outcome_verification?: string;
}

export interface TrackerEvent {
  event_id: string;
  occurred_at: string;
  kind: string;
  actor: string;
  data?: Record<string, unknown>;
}

export interface TrackerNote {
  note_id: string;
  body: string;
  created_at: string;
  updated_at: string;
}

export interface TrackerReminder {
  reminder_id: string;
  due_at: string;
  status: 'pending' | 'done' | 'cancelled' | string;
  note?: string;
  completed_at?: string;
}

export interface TrackerDetail {
  application: TrackerApplication;
  events: TrackerEvent[];
  notes: TrackerNote[];
  reminders: TrackerReminder[];
}

export interface CreateExternalInput {
  job_title: string;
  employer?: string;
  job_url?: string;
  job_source?: string;
  opportunity_id?: string;
  confirmed?: boolean;
  stage?: TrackerStage;
  applied_at?: string;
  channel?: string;
}

export interface TrackerPatch {
  stage?: TrackerStage;
  channel?: string;
  confirm_submitted?: boolean;
  applied_at?: string;
  job_title?: string;
  employer?: string;
  job_url?: string;
  job_source?: string;
}

export async function fetchTrackerApplications(
  source?: TrackerSource
): Promise<TrackerApplication[]> {
  const query = source ? `?source=${encodeURIComponent(source)}` : '';
  const body = await authRuntime().fetch<{ items?: TrackerApplication[] }>(
    `/matching/me/applications${query}`
  );
  return body.items ?? [];
}

export async function fetchTrackerDetail(id: string): Promise<TrackerDetail> {
  return authRuntime().fetch<TrackerDetail>(`/matching/me/applications/${encodeURIComponent(id)}`);
}

export async function createExternalApplication(
  input: CreateExternalInput
): Promise<TrackerApplication> {
  return authRuntime().fetch<TrackerApplication>('/matching/me/applications/external', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(input),
  });
}

export async function confirmTrackerApplication(
  id: string,
  body: { applied_at?: string; stage?: TrackerStage } = {}
): Promise<TrackerApplication> {
  return authRuntime().fetch<TrackerApplication>(
    `/matching/me/applications/${encodeURIComponent(id)}/confirm`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }
  );
}

export async function patchTrackerApplication(
  id: string,
  patch: TrackerPatch
): Promise<TrackerApplication> {
  return authRuntime().fetch<TrackerApplication>(
    `/matching/me/applications/${encodeURIComponent(id)}`,
    {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(patch),
    }
  );
}

export async function addTrackerNote(id: string, body: string): Promise<TrackerNote> {
  return authRuntime().fetch<TrackerNote>(
    `/matching/me/applications/${encodeURIComponent(id)}/notes`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ body }),
    }
  );
}

export async function deleteTrackerNote(id: string, noteId: string): Promise<void> {
  await authRuntime().fetch(
    `/matching/me/applications/${encodeURIComponent(id)}/notes/${encodeURIComponent(noteId)}`,
    { method: 'DELETE' }
  );
}

export async function addTrackerReminder(
  id: string,
  input: { due_at: string; note?: string }
): Promise<TrackerReminder> {
  return authRuntime().fetch<TrackerReminder>(
    `/matching/me/applications/${encodeURIComponent(id)}/reminders`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(input),
    }
  );
}

export async function updateTrackerReminder(
  id: string,
  reminderId: string,
  patch: { due_at?: string; status?: string; note?: string }
): Promise<TrackerReminder> {
  return authRuntime().fetch<TrackerReminder>(
    `/matching/me/applications/${encodeURIComponent(id)}/reminders/${encodeURIComponent(reminderId)}`,
    {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(patch),
    }
  );
}

export async function deleteTrackerReminder(id: string, reminderId: string): Promise<void> {
  await authRuntime().fetch(
    `/matching/me/applications/${encodeURIComponent(id)}/reminders/${encodeURIComponent(reminderId)}`,
    { method: 'DELETE' }
  );
}
