import { describe, expect, it } from 'vitest';
import { listingHeading } from './ListingBrowser';

describe('list page heading', () => {
  const env = (pathname: string, search = '') => ({
    pathname,
    search,
    dataset: { categoryFromPath: '1', kindFromQuery: '1', kind: 'job' },
  });
  it('names the category and type', () => {
    expect(listingHeading(env('/categories/media_production/'))).toEqual({
      title: 'Media Production jobs',
      crumb: 'Media Production',
    });
    expect(listingHeading(env('/categories/education/', '?kind=scholarship'))?.title).toMatch(
      /^Education /
    );
  });
  it('leaves untitled pages alone', () => {
    expect(listingHeading({ pathname: '/jobs/', search: '', dataset: { kind: 'job' } })).toBeNull();
  });
  it('a bad slug gets no category name', () => {
    expect(listingHeading(env('/categories/%E0%A4%A/'))).toEqual({ title: 'Jobs', crumb: '' });
  });
});
