import { describe, expect, it } from 'vitest';
import * as render from './render';

const NAMES = [
  'jobListNeeds',
  'renderJobList',
  'categoryNeeds',
  'renderCategory',
  'shardNeeds',
  'renderShard',
] as const;

const row = (n: number) => ({
  id: `j${n}`,
  slug: `job-${n}`,
  title: `Job title ${n}`,
  company: 'Acme',
  kind: 'job',
  location_text: 'Nairobi, Kenya',
  deadline: '',
});

describe('server renderer (functions import it through entry.js / entry.d.ts)', () => {
  it('exports every name entry.d.ts declares', () => {
    for (const n of NAMES) expect(typeof render[n]).toBe('function');
  });

  it('asks for the same first-page request the island makes, honouring the type and cursor', () => {
    const [need] = render.jobListNeeds({
      pathname: '/tenders/',
      search: '?cursor=abc&page=2',
      dataset: { kind: 'tender' },
    });
    expect(need!.path).toBe('/api/search');
    expect(need!.params).toEqual({ kind: 'tender', sort: 'recent', limit: '25', cursor: 'abc' });
    expect(need!.key[0]).toBe('search');
  });

  it('renders the list island with the rows, and returns the seeded query state', () => {
    const env = { pathname: '/jobs/', search: '', dataset: { kind: 'job' } };
    const out = render.renderJobList(env, [
      { results: [row(1), row(2)], total: 2, limit: 25, has_more: false, cursor_next: '' },
    ]);
    expect(out.html).toContain('role="search"');
    expect(out.html).toContain('Job title 1');
    expect(out.html).toContain('href="/jobs/job-2/"');
    const state = out.state;
    expect(state.queries.map((q) => q.queryKey[0])).toEqual(['search']);
  });

  it('renders a country page and a category page with their fixed filter', () => {
    const shard = { pathname: '/l/ke/', search: '', dataset: { kind: 'job', country: 'KE' } };
    const [need] = render.shardNeeds(shard);
    expect(need!.params).toEqual({ kind: 'job', country: 'KE', sort: 'recent', limit: '25' });
    const out = render.renderShard(shard, [
      { results: [row(3)], total: 1, limit: 25, has_more: false, cursor_next: '', facets: {} },
    ]);
    expect(out.html).toContain('Job title 3');
    // The fixed country is not offered as a removable chip.
    expect(out.html).not.toContain('Remove filter: Kenya');

    const cat = {
      pathname: '/categories/education/',
      search: '?kind=scholarship',
      dataset: { kind: 'job', categoryFromPath: '1', kindFromQuery: '1' },
    };
    expect(render.categoryNeeds(cat)[0]!.params).toEqual({
      kind: 'scholarship',
      category: 'education',
      sort: 'recent',
      limit: '25',
    });
  });
});
