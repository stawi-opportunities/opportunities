import { describe, expect, it } from 'vitest';
import { kindRoute, listHref, opportunityHref, routeForPrefix } from './opportunityHref';

describe('opportunityHref', () => {
  it.each([
    ['job', '/jobs/a/'],
    ['scholarship', '/scholarships/a/'],
    ['tender', '/tenders/a/'],
    ['deal', '/deals/a/'],
    ['funding', '/funding/a/'],
    ['SCHOLARSHIP', '/scholarships/a/'],
  ])('%s → %s', (kind, href) => {
    expect(opportunityHref(kind, 'a')).toBe(href);
  });

  it('treats a missing or unknown kind as a job', () => {
    expect(opportunityHref(undefined, 'a')).toBe('/jobs/a/');
    expect(opportunityHref('', 'a')).toBe('/jobs/a/');
    expect(opportunityHref('gig', 'a')).toBe('/jobs/a/');
  });

  it('encodes the slug and needs one', () => {
    expect(opportunityHref('job', 'it-officer-andamp;-x')).toBe('/jobs/it-officer-andamp%3B-x/');
    expect(opportunityHref('job', '')).toBeUndefined();
    expect(opportunityHref('job', undefined)).toBeUndefined();
  });
});

describe('list routes', () => {
  it('maps kinds to list pages and prefixes back to kinds', () => {
    expect(listHref('tender')).toBe('/tenders/');
    expect(listHref(undefined)).toBe('/jobs/');
    expect(routeForPrefix('funding')?.kind).toBe('funding');
    expect(routeForPrefix('job')).toBeUndefined();
    expect(kindRoute('deal').plural).toBe('Deals');
  });
});
