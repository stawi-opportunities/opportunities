import { describe, expect, it } from 'vitest';
import { cvAnswersToPayload, cvReviewFrom, cvReviewMissing } from './cvPath';

describe('cvReviewFrom', () => {
  it('pre-fills everything the CV reading found', () => {
    const r = cvReviewFrom({
      current_title: 'Staff Nurse',
      target_job_title: 'Registered Nurse',
      preferred_roles: ['Registered Nurse', 'Midwife', 'Clinical officer'],
      experience_level: 'mid',
      years_experience: 4,
      preferred_countries: ['ke'],
      preferred_locations: ['Kisumu', 'Nairobi'],
      languages: ['English', 'Kiswahili'],
      strong_skills: ['Triage', 'Wound care'],
      skills: ['Triage', 'IV therapy', 'Patient records'],
      education_history: [{ degree: 'Diploma', field: 'Nursing', school: 'KMTC Kisumu' }],
      cv_contact_ids: ['c1', 'c2'],
      job_search_status: 'open_to_offers',
    });
    expect(r).toEqual({
      job: 'Registered Nurse',
      roles: ['Midwife', 'Clinical officer'],
      experience: 'mid',
      years: 4,
      country: 'KE',
      town: 'Kisumu',
      languages: ['en', 'sw'],
      availability: 'open_to_offers',
      skills: ['Triage', 'Wound care', 'IV therapy', 'Patient records'],
      education: 'Diploma, Nursing, KMTC Kisumu',
      contacts: 2,
    });
    expect(cvReviewMissing(r)).toEqual([]);
  });

  it('uses the current title when no target is found, and the seniority as the level', () => {
    const r = cvReviewFrom({ current_title: 'Accountant', seniority: 'senior' });
    expect(r.job).toBe('Accountant');
    expect(r.experience).toBe('senior');
  });

  it('a remote-only profile reads as Remote', () => {
    expect(cvReviewFrom({ preferred_regions: ['remote'] }).country).toBe('REMOTE');
  });

  it('only the job and the country are asked when missing', () => {
    const r = cvReviewFrom({ skills: ['Excel'] });
    expect(cvReviewMissing(r)).toEqual(['job', 'country']);
    expect(r.languages).toEqual(['en']);
    expect(r.availability).toBe('actively_looking');
  });

  it('nothing found is an empty review, never a crash', () => {
    const r = cvReviewFrom(null);
    expect(r.job).toBe('');
    expect(r.skills).toEqual([]);
    expect(r.contacts).toBe(0);
  });

  it('caps the skills shown', () => {
    const skills = Array.from({ length: 30 }, (_, i) => `Skill ${i}`);
    expect(cvReviewFrom({ skills }).skills).toHaveLength(10);
  });
});

describe('cvAnswersToPayload', () => {
  it('sends the confirmed answers', () => {
    const p = cvAnswersToPayload({
      job: ' Registered Nurse ',
      roles: ['Midwife'],
      experience: 'mid',
      years: 4,
      country: 'KE',
      town: 'Kisumu',
      languages: ['en', 'sw'],
      availability: 'open_to_offers',
      skills: [],
      education: '',
      contacts: 0,
    });
    expect(p).toMatchObject({
      target_job_title: 'Registered Nurse',
      job_types: ['Midwife'],
      experience_level: 'mid',
      country: 'KE',
      town: 'Kisumu',
      preferred_languages: ['en', 'sw'],
      job_search_status: 'open_to_offers',
      preferred_regions: [],
      plan: 'starter',
      agree_terms: true,
    });
  });

  it('remote: no country, the remote region', () => {
    const p = cvAnswersToPayload({ ...cvReviewFrom(null), job: 'Developer', country: 'REMOTE' });
    expect(p.country).toBe('');
    expect(p.preferred_regions).toEqual(['remote']);
  });
});
