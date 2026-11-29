import { describe, expect, it } from 'vitest';
import {
  employmentTypeLabel,
  humanizeEnum,
  remoteTypeLabel,
  schemaOrgEmploymentType,
  seniorityLabel,
} from './labels';

describe('employmentTypeLabel', () => {
  it.each([
    ['full_time', 'Full-time'],
    ['FULL_TIME', 'Full-time'],
    ['Full Time', 'Full-time'],
    ['full-time', 'Full-time'],
    ['part_time', 'Part-time'],
    ['contract', 'Contract'],
    ['internship', 'Internship'],
  ])('%s → %s', (raw, want) => {
    expect(employmentTypeLabel(raw)).toBe(want);
  });

  it('humanises values it has no curated label for instead of leaking snake_case', () => {
    expect(employmentTypeLabel('seasonal_work')).toBe('Seasonal work');
  });

  it('returns empty string for empty input', () => {
    expect(employmentTypeLabel('')).toBe('');
    expect(employmentTypeLabel(undefined)).toBe('');
    expect(employmentTypeLabel(null)).toBe('');
  });
});

describe('seniorityLabel / remoteTypeLabel', () => {
  it('maps known values', () => {
    expect(seniorityLabel('mid_level')).toBe('Mid level');
    expect(seniorityLabel('senior')).toBe('Senior');
    expect(remoteTypeLabel('on_site')).toBe('On-site');
    expect(remoteTypeLabel('remote')).toBe('Remote');
  });
});

describe('humanizeEnum', () => {
  it('splits underscores and dashes and capitalises the first word only', () => {
    expect(humanizeEnum('NOT_SPECIFIED')).toBe('Not specified');
    expect(humanizeEnum('a--b__c')).toBe('A b c');
  });
});

describe('schemaOrgEmploymentType', () => {
  it.each([
    ['full_time', 'FULL_TIME'],
    ['Full-time', 'FULL_TIME'],
    ['part_time', 'PART_TIME'],
    ['contract', 'CONTRACTOR'],
    ['temporary', 'TEMPORARY'],
    ['internship', 'INTERN'],
    ['volunteer', 'VOLUNTEER'],
    ['per_diem', 'PER_DIEM'],
    ['other', 'OTHER'],
  ])('%s → %s', (raw, want) => {
    expect(schemaOrgEmploymentType(raw)).toBe(want);
  });

  it('returns undefined for values schema.org does not define', () => {
    expect(schemaOrgEmploymentType('seasonal_work')).toBeUndefined();
    expect(schemaOrgEmploymentType('')).toBeUndefined();
    expect(schemaOrgEmploymentType(undefined)).toBeUndefined();
  });
});
