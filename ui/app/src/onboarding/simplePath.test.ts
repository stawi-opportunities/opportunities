import { describe, expect, it } from 'vitest';
import {
  SIMPLE_COPY,
  allowsRemote,
  EMPTY_SIMPLE_ANSWERS,
  simpleAnswersFromFields,
  simpleAnswersToPayload,
  simpleSteps,
  type SimpleAnswers,
} from './simplePath';
import { OCCUPATIONS } from './basics';

const base: SimpleAnswers = EMPTY_SIMPLE_ANSWERS;

describe('simpleSteps', () => {
  it.each([
    ['House help', ['job', 'years', 'live_in', 'country', 'town', 'languages', 'phone']],
    ['Nanny', ['job', 'years', 'live_in', 'country', 'town', 'languages', 'phone']],
    ['Driver', ['job', 'years', 'licence', 'country', 'town', 'languages', 'phone']],
    [
      'Motorbike rider',
      ['job', 'years', 'licence', 'motorbike', 'country', 'town', 'languages', 'phone'],
    ],
    ['Cook', ['job', 'years', 'country', 'town', 'languages', 'phone']],
    ['Nurse', ['job', 'years', 'country', 'town', 'languages', 'phone']],
  ])('%s gets only the questions that fit the work', (job, steps) => {
    expect(simpleSteps({ ...base, occupations: [job] })).toEqual(steps);
  });

  it('asks every question that fits any of the picks, once', () => {
    expect(simpleSteps({ ...base, occupations: ['House help', 'Motorbike rider'] })).toEqual([
      'job',
      'years',
      'live_in',
      'licence',
      'motorbike',
      'country',
      'town',
      'languages',
      'phone',
    ]);
  });

  it('a typed job gets the common questions only', () => {
    expect(simpleSteps({ ...base, otherJob: 'Welder' })).toEqual([
      'job',
      'years',
      'country',
      'town',
      'languages',
      'phone',
    ]);
  });
});

describe('allowsRemote', () => {
  it('offers remote work only for jobs that can be done from anywhere', () => {
    expect(allowsRemote(['Software developer'])).toBe(true);
    expect(allowsRemote(['Customer service agent'])).toBe(true);
    expect(allowsRemote(['Teacher'])).toBe(true);
    expect(allowsRemote(['Sales agent'])).toBe(true);
    expect(allowsRemote(['Nurse'])).toBe(false);
    expect(allowsRemote(['House help'])).toBe(false);
    expect(allowsRemote(['Cook', 'Software developer'])).toBe(true);
    expect(allowsRemote([])).toBe(false);
  });
});

describe('occupations', () => {
  it('every occupation has an icon, a Kiswahili name and a kind', () => {
    for (const o of OCCUPATIONS) {
      expect(o.icon, o.label).toBeTruthy();
      expect(o.sw, o.label).toBeTruthy();
      expect(['informal', 'formal']).toContain(o.kind);
    }
  });
});

describe('simpleAnswersToPayload', () => {
  it('sends the occupation answers as work details and never office-only fields', () => {
    const p = simpleAnswersToPayload({
      ...base,
      occupations: ['Motorbike rider'],
      years: '3to5',
      licence: 'yes',
      motorbike: 'no',
      country: 'KE',
      town: ' Kisumu ',
      phone: '0700 111222',
      phoneCountry: 'KE',
      languages: ['en', 'sw'],
      whatsapp: true,
    });
    expect(p).toMatchObject({
      target_job_title: 'Motorbike rider',
      job_types: ['Motorbike rider'],
      country: 'KE',
      town: 'Kisumu',
      phone: '0700 111222',
      phone_country: 'KE',
      whatsapp_alerts: true,
      preferred_languages: ['en', 'sw'],
      job_search_status: 'actively_looking',
      work_details: { years: '3to5', driving_licence: 'yes', own_motorbike: 'no' },
      experience_level: '',
      preferred_timezones: [],
      preferred_regions: [],
    });
    expect(p.salary_min).toBeUndefined();
    expect(p.us_work_auth).toBeUndefined();
  });

  it('a typed job is the title; answers to questions not asked are not sent', () => {
    const p = simpleAnswersToPayload({
      ...base,
      occupations: [],
      otherJob: ' Welder ',
      years: 'gt5',
      liveIn: 'yes',
      country: 'UG',
    });
    expect(p.target_job_title).toBe('Welder');
    expect(p.job_types).toEqual([]);
    expect(p.work_details).toEqual({ years: 'gt5' });
    // Nothing is assumed: not the country's language, nor English alone.
    expect(p.preferred_languages).toEqual([]);
    expect(p.phone_country).toBeUndefined();
  });

  it('remote: no country, the remote region', () => {
    const p = simpleAnswersToPayload({
      ...base,
      occupations: ['Software developer'],
      country: 'REMOTE',
    });
    expect(p.country).toBe('');
    expect(p.preferred_regions).toEqual(['remote']);
  });
});

describe('copy', () => {
  it('is plain words: no office jargon on the simple path', () => {
    const all = Object.values(SIMPLE_COPY).join(' ').toLowerCase();
    for (const word of ['seniority', 'salary', 'timezone', 'executive', 'intern', 'sponsorship']) {
      expect(all).not.toContain(word);
    }
  });
});

describe('simpleAnswersFromFields', () => {
  it('resumes from a saved draft: known picks, the country, the town', () => {
    const a = simpleAnswersFromFields({
      target_job_title: 'Cook',
      job_types: ['Cook', 'House help'],
      preferred_countries: ['ke'],
      town: 'Kisumu',
    });
    expect(a.occupations).toEqual(['Cook', 'House help']);
    expect(a.otherJob).toBe('');
    expect(a.country).toBe('KE');
    expect(a.town).toBe('Kisumu');
  });

  it('a title that is not a tile is the typed job', () => {
    const a = simpleAnswersFromFields({ target_job_title: 'Welder' });
    expect(a.occupations).toEqual([]);
    expect(a.otherJob).toBe('Welder');
  });

  it('a remote profile resumes as remote', () => {
    expect(simpleAnswersFromFields({ preferred_regions: ['remote'] }).country).toBe('REMOTE');
  });
});
