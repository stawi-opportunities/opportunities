import { describe, expect, it } from 'vitest';
import { isLinkedKind, opportunityHref } from './opportunityHref';

describe('opportunityHref', () => {
  it('links jobs to /jobs/<slug>/', () => {
    expect(opportunityHref('job', 'qa-engineer-1')).toBe('/jobs/qa-engineer-1/');
  });

  it('treats a missing kind as a job (search results omit kind for jobs)', () => {
    expect(opportunityHref(undefined, 'a')).toBe('/jobs/a/');
    expect(opportunityHref('', 'a')).toBe('/jobs/a/');
  });

  it('encodes the slug', () => {
    expect(opportunityHref('job', 'it-officer-andamp;-x')).toBe('/jobs/it-officer-andamp%3B-x/');
  });

  it.each(['scholarship', 'tender', 'deal', 'funding', 'SCHOLARSHIP'])(
    'gives %s no link while those kinds redirect to search',
    (kind) => {
      expect(opportunityHref(kind, 'x')).toBeUndefined();
      expect(isLinkedKind(kind)).toBe(false);
    }
  );

  it('gives no link without a slug', () => {
    expect(opportunityHref('job', '')).toBeUndefined();
    expect(opportunityHref('job', undefined)).toBeUndefined();
  });
});
