import { describe, expect, it } from 'vitest';
import { intakeOpeningReply, isChatReady, missingChatFields } from './chatHeuristic';

const miniCV = `CURRICULUM VITAE
Jane Doe — Senior Software Engineer
EXPERIENCE
2019-2024 Senior Engineer at Acme. Built APIs in Go.
EDUCATION
BSc Computer Science
SKILLS
Go, Kubernetes`;

describe('chatHeuristic', () => {
  it('does not treat LinkedIn alone as capabilities', () => {
    // No role title: the CV is what we would match on, and LinkedIn is not one.
    expect(missingChatFields({ linkedin: 'https://linkedin.com/in/jane' })).toEqual(
      expect.arrayContaining(['target_job_title', 'capabilities'])
    );
  });

  it('does not require a CV once there is a role title (seekers without a CV)', () => {
    const missing = missingChatFields({
      target_job_title: 'Senior software engineer',
      job_types: ['Full-time'],
      country: 'BR',
    });
    expect(missing).toContain('salary_expectation');
    expect(missing).not.toContain('capabilities');
  });

  it('treats AI salary_expectation free-text as salary complete', () => {
    // Production readiness for open/market pay is AI-extracted salary_expectation
    // on the server — not local phrase lists. Local heuristic honors the field
    // when already present on the draft (as matching maps agent → fields).
    const draft = {
      target_job_title: 'Senior Software Developer',
      experience_level: 'senior',
      job_types: ['Full-time' as const],
      preferred_countries: ['UG'],
      extra_info: miniCV,
      salary_expectation: 'open / market rates',
    };
    expect(missingChatFields(draft as never)).not.toContain('salary_expectation');
    expect(isChatReady(draft as never)).toBe(true);
  });

  it('intakeOpeningReply leads with guidance and the first required ask', () => {
    const reply = intakeOpeningReply({});
    expect(reply).toMatch(/I'll guide you through setup/i);
    expect(reply.toLowerCase()).toMatch(/role|match you to/);
  });

  it('intakeOpeningReply grounds on known fields when partially filled', () => {
    const reply = intakeOpeningReply({
      target_job_title: 'Product Manager',
      extra_info: miniCV,
    });
    expect(reply).toMatch(/I'll guide you through setup/i);
    expect(reply.toLowerCase()).toMatch(/product manager|cv on file|got it/);
    expect(reply.toLowerCase()).toMatch(/full-time|job|kinds/);
  });

  it('treats stored CV-on-file markers as capabilities without re-upload', () => {
    const f = {
      target_job_title: 'Engineer',
      experience_level: 'senior',
      job_types: ['Full-time'],
      salary_min: 90000,
      preferred_countries: ['KE'],
      extra_info:
        'Uploaded CV on file. Resume document stored for matching (experience, education, skills).',
    };
    expect(missingChatFields(f)).not.toContain('capabilities');
    expect(isChatReady(f)).toBe(true);
  });

  it('treats substantial free-form resume text as capabilities', () => {
    const long = 'A'.repeat(400) + ' professional background summary for matching.';
    expect(missingChatFields({ extra_info: long })).not.toContain('capabilities');
  });
});
