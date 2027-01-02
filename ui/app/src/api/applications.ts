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
  deadline?: string;
  channel?: string;
  provenance: 'stawi_hire_platform' | 'candidate_update' | 'candidate' | 'opened' | string;
  stage_provenance?: string;
  outcome?: string;
  outcome_verification?: string;
  outcome_source?: string;
  outcome_disputed?: boolean;
  outcome_conflict?: string;
  outcome_provisional?: boolean;
}

export interface TrackerEvidence {
  evidence_id: string;
  event_type: string;
  outcome?: string;
  verification?: string;
  fused_verification?: string;
  disputed?: boolean;
  source?: string;
  occurred_at: string;
  recorded_at: string;
  signal_id?: string;
  signal_kind?: string;
  confidence?: number;
}

export interface TrackerMilestone {
  outcome: string;
  fused_verification: string;
  status?: string;
  counted: boolean;
  disputed?: boolean;
  dispute_reason?: string;
  cancelled_at?: string;
  first_occurred_at: string;
  latest_occurred_at: string;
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
  status: 'pending' | 'done' | 'cancelled' | 'dismissed' | string;
  kind?: 'followup' | 'interview' | string;
  interview_id?: string;
  note?: string;
  snoozed_until?: string;
  last_notified_at?: string;
  stop_reason?: string;
  opt_in_source?: string;
  completed_at?: string;
}

export interface TrackerReminderSettings {
  followup_opt_in: boolean;
  interview_opt_in: boolean;
  deadline_opt_in?: boolean;
  followup_delay_days: number;
  updated_at?: string;
  scheduled_count?: number;
  cancelled_count?: number;
}

export interface TrackerDraft {
  draft_id: string;
  application_id: string;
  kind: string;
  subject: string;
  body: string;
  facts: string[];
  missing: string[];
  created_at: string;
  updated_at: string;
}

export interface TrackerInterview {
  interview_id: string;
  application_id: string;
  stage_type: 'screening' | 'technical' | 'final' | 'other' | string;
  scheduled_at?: string;
  timezone?: string;
  location?: string;
  meeting_link?: string;
  notes?: string;
  status: 'scheduled' | 'completed' | 'cancelled' | string;
  created_at: string;
  updated_at: string;
}

export interface TrackerInterviewResponse {
  interview: TrackerInterview;
  reminders: TrackerReminder[];
  reminders_scheduled: number;
  reminders_skipped?: string;
}

export interface BriefFact {
  label: string;
  value: string;
  source: string;
}

export interface StarOutline {
  situation: string;
  task: string;
  action: string;
  result: string;
  evidence?: string[];
  missing: boolean;
}

export interface BriefQuestion {
  question: string;
  basis: string;
  evidence?: string;
  likelihood: string;
  gap_note?: string;
  answer_outline: StarOutline;
}

export interface QuestionToAsk {
  question: string;
  why: string;
  basis: string;
}

export interface TrackerInterviewBrief {
  generated_at: string;
  role_summary: string;
  job_snapshot: { title: string; employer?: string; url?: string; source?: string };
  facts: BriefFact[];
  inferences: BriefFact[];
  company_context: BriefFact[];
  company_context_note: string;
  likely_questions: BriefQuestion[];
  questions_to_ask: QuestionToAsk[];
  logistics: {
    scheduled_at?: string;
    local_time?: string;
    timezone?: string;
    location?: string;
    meeting_link?: string;
    stage_type?: string;
    missing?: string[];
  };
  checklist: string[];
  missing_evidence: string[];
  disclaimers: string[];
}

export interface TrackerInterviewPrep {
  prep_id: string;
  interview_id?: string;
  brief: TrackerInterviewBrief;
  user_feedback?: string;
  status: string;
  generated_at: string;
  updated_at: string;
}

export interface TrackerOfferGuidance {
  disclaimer: string;
  facts: BriefFact[];
  missing: string[];
  typically_negotiable: string[];
  usually_fixed: string[];
  questions_to_ask: QuestionToAsk[];
  script: string;
  market_data_note: string;
}

export interface TrackerOfferInput {
  base_salary?: string;
  bonus?: string;
  equity?: string;
  benefits?: string;
  location?: string;
  start_date?: string;
  currency?: string;
  notes?: string;
}

export interface TrackerOffer extends Required<TrackerOfferInput> {
  offer_id: string;
  application_id: string;
  guidance?: TrackerOfferGuidance;
  guidance_generated_at?: string;
  created_at: string;
  updated_at: string;
}

export interface TrackerDetail {
  application: TrackerApplication;
  events: TrackerEvent[];
  evidence?: TrackerEvidence[];
  milestones?: TrackerMilestone[];
  notes: TrackerNote[];
  reminders: TrackerReminder[];
  interviews: TrackerInterview[];
  interview_prep?: TrackerInterviewPrep;
  offer?: TrackerOffer;
  drafts: TrackerDraft[];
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
  deadline?: string;
  channel?: string;
}

export interface TrackerPatch {
  stage?: TrackerStage;
  channel?: string;
  confirm_submitted?: boolean;
  applied_at?: string;
  deadline?: string;
  job_title?: string;
  employer?: string;
  job_url?: string;
  job_source?: string;
}

export interface ExternalApplyPackFact {
  label: string;
  value: string;
  source: string;
}

export interface ExternalApplyPack {
  opportunity_id: string;
  job_id?: string;
  job_title: string;
  employer?: string;
  source?: string;
  target_kind: string;
  adapter_key: string;
  mode: string;
  eligible: boolean;
  blocked_reason?: string;
  apply_url?: string;
  deadline?: string;
  instructions?: string;
  facts: ExternalApplyPackFact[];
  checklist: string[];
  required_info: string[];
  required_documents: string[];
  missing: string[];
  warnings: string[];
  candidate_pack?: AutoApplyCandidatePack;
  text: string;
  notice: string;
  generated_at: string;
}

/** Explicitly prepare a grounded external application pack (never submits). */
export async function prepareExternalApplyPack(applicationId: string): Promise<ExternalApplyPack> {
  return authRuntime().fetch<ExternalApplyPack>(
    `/matching/me/applications/${encodeURIComponent(applicationId)}/apply-pack`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({}),
    }
  );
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
  input: { due_at: string; note?: string; kind?: string; interview_id?: string }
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
  patch: { due_at?: string; status?: string; note?: string; action?: string }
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

export async function fetchTrackerReminderSettings(): Promise<TrackerReminderSettings> {
  return authRuntime().fetch<TrackerReminderSettings>(
    '/matching/me/applications/reminder-settings'
  );
}

export async function updateTrackerReminderSettings(
  patch: Partial<
    Pick<
      TrackerReminderSettings,
      'followup_opt_in' | 'interview_opt_in' | 'deadline_opt_in' | 'followup_delay_days'
    >
  >
): Promise<TrackerReminderSettings> {
  return authRuntime().fetch<TrackerReminderSettings>(
    '/matching/me/applications/reminder-settings',
    {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(patch),
    }
  );
}

export async function generateFollowUpDraft(id: string, context?: string): Promise<TrackerDraft> {
  return authRuntime().fetch<TrackerDraft>(
    `/matching/me/applications/${encodeURIComponent(id)}/follow-up-draft`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(context ? { context } : {}),
    }
  );
}

export async function updateTrackerDraft(
  id: string,
  draftId: string,
  patch: { subject?: string; body?: string }
): Promise<TrackerDraft> {
  return authRuntime().fetch<TrackerDraft>(
    `/matching/me/applications/${encodeURIComponent(id)}/drafts/${encodeURIComponent(draftId)}`,
    {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(patch),
    }
  );
}

export interface TrackerInterviewInput {
  stage_type?: string;
  scheduled_at?: string;
  timezone?: string;
  location?: string;
  meeting_link?: string;
  notes?: string;
  status?: string;
  reminder_offsets_hours?: number[];
}

export async function createTrackerInterview(
  id: string,
  input: TrackerInterviewInput
): Promise<TrackerInterviewResponse> {
  return authRuntime().fetch<TrackerInterviewResponse>(
    `/matching/me/applications/${encodeURIComponent(id)}/interviews`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(input),
    }
  );
}

export async function updateTrackerInterview(
  id: string,
  interviewId: string,
  patch: TrackerInterviewInput
): Promise<TrackerInterviewResponse> {
  return authRuntime().fetch<TrackerInterviewResponse>(
    `/matching/me/applications/${encodeURIComponent(id)}/interviews/${encodeURIComponent(interviewId)}`,
    {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(patch),
    }
  );
}

export async function generateInterviewPrep(
  id: string,
  interviewId?: string
): Promise<TrackerInterviewPrep> {
  return authRuntime().fetch<TrackerInterviewPrep>(
    `/matching/me/applications/${encodeURIComponent(id)}/interview-prep`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(interviewId ? { interview_id: interviewId } : {}),
    }
  );
}

export async function updateInterviewPrep(
  id: string,
  prepId: string,
  patch: { user_feedback?: string; status?: string }
): Promise<TrackerInterviewPrep> {
  return authRuntime().fetch<TrackerInterviewPrep>(
    `/matching/me/applications/${encodeURIComponent(id)}/interview-prep/${encodeURIComponent(prepId)}`,
    {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(patch),
    }
  );
}

export async function saveTrackerOffer(
  id: string,
  input: TrackerOfferInput
): Promise<TrackerOffer> {
  return authRuntime().fetch<TrackerOffer>(
    `/matching/me/applications/${encodeURIComponent(id)}/offer`,
    {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(input),
    }
  );
}

export async function generateOfferGuidance(id: string): Promise<TrackerOffer> {
  return authRuntime().fetch<TrackerOffer>(
    `/matching/me/applications/${encodeURIComponent(id)}/offer-guidance`,
    { method: 'POST' }
  );
}

export async function generateOfferDraft(
  id: string,
  kind: 'accept' | 'negotiate' | 'decline'
): Promise<TrackerDraft> {
  return authRuntime().fetch<TrackerDraft>(
    `/matching/me/applications/${encodeURIComponent(id)}/offer-drafts`,
    {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ kind }),
    }
  );
}

/** Consent statement version the backend expects for opt-in. */
export const AUTO_APPLY_CONSENT_VERSION = 'application_submit_v1';

export type AutoApplyMode =
  | 'auto_submit'
  | 'assisted_prepare'
  | 'external_deeplink'
  | 'unsupported';

export interface AutoApplyPreferences {
  enabled: boolean;
  consent_version?: string;
  consent_at?: string;
  updated_at?: string;
}

export interface AutoApplyCapabilities {
  key: string;
  kind: string;
  modes: AutoApplyMode[];
  supports_server_submit: boolean;
  requires_consent: boolean;
  requires_confirmation: boolean;
  third_party_credentials: boolean;
  browser_automation: boolean;
}

export interface AutoApplyCandidatePack {
  name?: string;
  headline?: string;
  summary?: string;
  skills?: string[];
  education?: string;
  certifications?: string;
  languages?: string[];
}

export interface AutoApplyPlan {
  opportunity_id: string;
  job_id?: string;
  job_title: string;
  employer?: string;
  source?: string;
  target_kind: string;
  adapter_key: string;
  mode: AutoApplyMode;
  eligible: boolean;
  blocked_reason?: string;
  apply_url?: string;
  instructions?: string;
  required_info: string[];
  required_documents: string[];
  missing: string[];
  warnings: string[];
  consent_required: boolean;
  confirmation_required: boolean;
  consent_version: string;
  capabilities: AutoApplyCapabilities;
  pack?: AutoApplyCandidatePack;
  opted_in: boolean;
  consent_recorded: boolean;
}

export interface AutoApplySubmissionEvent {
  event_id: string;
  attempt_id: string;
  status: string;
  detail?: string;
  created_at: string;
}

export interface AutoApplySubmission {
  attempt_id: string;
  opportunity_id: string;
  job_title: string;
  employer?: string;
  job_url?: string;
  adapter_key: string;
  mode: AutoApplyMode;
  status: string;
  application_id?: string;
  source?: string;
  idempotency_key?: string;
  consent_version?: string;
  consent_at?: string;
  result?: {
    submitted?: boolean;
    created?: boolean;
    apply_url?: string;
    message?: string;
    warnings?: string[];
    pack?: AutoApplyCandidatePack;
  };
  error?: string;
  replayed?: boolean;
  created_at: string;
  updated_at: string;
  events: AutoApplySubmissionEvent[];
}

export async function fetchAutoApplyPreferences(): Promise<AutoApplyPreferences> {
  return authRuntime().fetch<AutoApplyPreferences>(
    '/matching/me/applications/auto-apply/preferences'
  );
}

export async function updateAutoApplyPreferences(input: {
  enabled: boolean;
  consent_version?: string;
  accept?: boolean;
}): Promise<AutoApplyPreferences> {
  return authRuntime().fetch<AutoApplyPreferences>(
    '/matching/me/applications/auto-apply/preferences',
    {
      method: 'PATCH',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(input),
    }
  );
}

export async function planAutoApply(opportunityId: string): Promise<AutoApplyPlan> {
  return authRuntime().fetch<AutoApplyPlan>('/matching/me/applications/auto-apply/plan', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ opportunity_id: opportunityId }),
  });
}

export async function submitAutoApply(input: {
  opportunity_id: string;
  confirmed: boolean;
  consent: boolean;
  cover_note?: string;
  idempotency_key: string;
}): Promise<AutoApplySubmission> {
  return authRuntime().fetch<AutoApplySubmission>('/matching/me/applications/auto-apply/submit', {
    method: 'POST',
    headers: {
      'Content-Type': 'application/json',
      'Idempotency-Key': input.idempotency_key,
    },
    body: JSON.stringify(input),
  });
}

export async function fetchAutoApplySubmissions(): Promise<AutoApplySubmission[]> {
  const body = await authRuntime().fetch<{ items?: AutoApplySubmission[] }>(
    '/matching/me/applications/auto-apply/submissions'
  );
  return body.items ?? [];
}
