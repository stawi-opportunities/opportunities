import { humanizeEnum } from './labels';

/** Candidate-facing wording for the outcome evidence ladder. */
const VERIFICATION_LABELS: Record<string, string> = {
  ats_reported: 'Employer/platform verified',
  email_detected: 'Detected from email',
  email_confirmed: 'Confirmed from email',
  corroborated: 'Verified by employer and email',
  candidate_reported: 'Reported by you',
};

const OUTCOME_LABELS: Record<string, string> = {
  applied: 'Applied',
  in_review: 'In review',
  interview: 'Interview',
  offer: 'Offer',
  hired: 'Hired',
  not_selected: 'Not selected',
  withdrawn: 'Withdrawn',
  job_closed: 'Job closed',
};

const SIGNAL_KIND_LABELS: Record<string, string> = {
  acknowledgement: 'Application received',
  screening: 'Screening / response',
  info_request: 'More information requested',
  assessment: 'Assessment / task',
  interview_invite: 'Interview invitation',
  interview_change: 'Interview changed',
  interview_cancel: 'Interview cancelled',
  offer: 'Offer',
  rejection: 'Not selected',
  recruiter_reply: 'Recruiter reply',
  unrelated: 'Unrelated',
};

/** Legacy ledger values map onto the five evidence levels. */
export function normalizeVerification(value?: string): string {
  const raw = (value ?? '').trim();
  if (raw === 'platform_confirmed') return 'ats_reported';
  if (raw === 'self_reported') return 'candidate_reported';
  return raw;
}

export function verificationLabel(value?: string): string {
  const normalized = normalizeVerification(value);
  if (!normalized) return '';
  return VERIFICATION_LABELS[normalized] ?? humanizeEnum(normalized);
}

export function verificationVariant(value?: string): 'success' | 'info' | 'neutral' | 'warning' {
  switch (normalizeVerification(value)) {
    case 'ats_reported':
    case 'corroborated':
      return 'success';
    case 'email_confirmed':
      return 'info';
    case 'email_detected':
      return 'warning';
    case 'candidate_reported':
      return 'neutral';
    default:
      return 'neutral';
  }
}

export function isEmailVerification(value?: string): boolean {
  const normalized = normalizeVerification(value);
  return normalized === 'email_detected' || normalized === 'email_confirmed';
}

export function outcomeLabel(value?: string): string {
  if (!value) return '';
  return OUTCOME_LABELS[value] ?? humanizeEnum(value);
}

export function signalKindLabel(kind?: string): string {
  if (!kind) return '';
  return SIGNAL_KIND_LABELS[kind] ?? humanizeEnum(kind);
}

export function evidenceHeadline(row: {
  signal_kind?: string;
  outcome?: string;
  event_type?: string;
}): string {
  if (row.signal_kind) return signalKindLabel(row.signal_kind);
  if (row.outcome) return outcomeLabel(row.outcome);
  if (row.event_type) return humanizeEnum(row.event_type);
  return 'Update';
}

export function evidenceSourceLabel(source?: string): string {
  if (source === 'external') return 'External';
  if (source === 'stawi_hire') return 'Stawi Hire';
  return source ?? '';
}
