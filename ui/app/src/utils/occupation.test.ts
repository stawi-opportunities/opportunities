import { describe, expect, it } from 'vitest';
import { isInformalSeeker, workQuestionsFor } from './occupation';

describe('isInformalSeeker', () => {
  it.each([
    [{ target_job_title: 'House help' }, true],
    [{ target_job_title: 'cook' }, true],
    [{ target_job_title: '', preferred_roles: ['Motorbike rider'] }, true],
    [{ target_job_title: 'Nurse' }, false],
    [{ target_job_title: 'Software developer' }, false],
    [{ target_job_title: 'Welder', work_details: { years: '3to5' } }, true],
    [{ target_job_title: 'Product Manager' }, false],
    [{}, false],
  ])('%o → %s', (pf, want) => {
    expect(isInformalSeeker(pf)).toBe(want);
  });
});

describe('workQuestionsFor', () => {
  it('asks what fits the work', () => {
    expect(workQuestionsFor({ target_job_title: 'Nanny' })).toEqual(['years', 'live_in']);
    expect(
      workQuestionsFor({ target_job_title: 'Driver', preferred_roles: ['Motorbike rider'] })
    ).toEqual(['years', 'driving_licence', 'own_motorbike']);
    expect(workQuestionsFor({ target_job_title: 'Cook' })).toEqual(['years']);
  });
});
