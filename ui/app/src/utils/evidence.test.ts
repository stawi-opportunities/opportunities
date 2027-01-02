import { describe, expect, it } from 'vitest';
import {
  evidenceHeadline,
  evidenceSourceLabel,
  normalizeVerification,
  outcomeLabel,
  verificationLabel,
} from './evidence';

describe('evidence labels', () => {
  it.each([
    ['ats_reported', 'Employer/platform verified'],
    ['platform_confirmed', 'Employer/platform verified'],
    ['email_detected', 'Detected from email'],
    ['email_confirmed', 'Confirmed from email'],
    ['corroborated', 'Verified by employer and email'],
    ['candidate_reported', 'Reported by you'],
    ['self_reported', 'Reported by you'],
  ])('%s → %s', (raw, want) => {
    expect(verificationLabel(raw)).toBe(want);
  });

  it('normalizes legacy verification values', () => {
    expect(normalizeVerification('platform_confirmed')).toBe('ats_reported');
    expect(normalizeVerification('self_reported')).toBe('candidate_reported');
    expect(normalizeVerification('email_detected')).toBe('email_detected');
  });

  it('labels evidence rows safely from structured fields', () => {
    expect(evidenceHeadline({ signal_kind: 'interview_invite', outcome: 'interview' })).toBe(
      'Interview invitation'
    );
    expect(evidenceHeadline({ outcome: 'offer' })).toBe('Offer');
    expect(evidenceHeadline({ event_type: 'employer_milestone' })).toBe('Employer milestone');
    expect(outcomeLabel('not_selected')).toBe('Not selected');
    expect(evidenceSourceLabel('external')).toBe('External');
    expect(evidenceSourceLabel('stawi_hire')).toBe('Stawi Hire');
  });
});
