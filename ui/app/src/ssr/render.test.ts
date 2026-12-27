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

  it('dates rows from the server clock when one is given (E2E_NOW), not the deployment clock', () => {
    const env = {
      pathname: '/jobs/',
      search: '',
      dataset: { kind: 'job' },
      now: Date.parse('2026-11-29T09:00:00Z'),
    };
    const out = render.renderJobList(env, [
      {
        results: [{ ...row(1), deadline: '2026-12-27T09:00:00Z' }],
        total: 1,
        limit: 25,
        has_more: false,
        cursor_next: '',
      },
    ]);
    expect(out.html).toContain('28 days left');
    expect(out.html).not.toContain('opacity-75');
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

  it('orders the default listing by the visitor country the server put on the mount', () => {
    const env = { pathname: '/jobs/', search: '', dataset: { kind: 'job', near: 'KE' } };
    const [need] = render.jobListNeeds(env);
    expect(need!.params).toEqual({ kind: 'job', sort: 'recent', limit: '25', near: 'KE' });
    expect(need!.key).toContainEqual(expect.objectContaining({ near: 'KE' }));
    const out = render.renderJobList(env, [
      { results: [row(1)], total: 1, limit: 25, has_more: false, cursor_next: '' },
    ]);
    expect(out.state.queries[0]!.queryKey).toEqual(need!.key);
  });

  it('sends no visitor country with a filter, a query, another sort or a fixed filter', () => {
    for (const [search, dataset] of [
      ['?category=data', { kind: 'job', near: 'KE' }],
      ['?q=cook', { kind: 'job', near: 'KE' }],
      ['?sort=closing_soon', { kind: 'job', near: 'KE' }],
      ['', { kind: 'job', country: 'NG', near: 'KE' }],
    ] as const) {
      const [need] = render.jobListNeeds({ pathname: '/jobs/', search, dataset: { ...dataset } });
      expect(need!.params.near).toBeUndefined();
    }
  });

  it('ignores a malformed or unknown visitor country on the mount', () => {
    for (const near of ['EU', 'XX', 'k', "'x"]) {
      const [need] = render.jobListNeeds({
        pathname: '/jobs/',
        search: '',
        dataset: { kind: 'job', near },
      });
      expect(need!.params.near).toBeUndefined();
    }
  });
});
