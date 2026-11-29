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
    expect(out.html).toMatch(/All (<!-- -->)?jobs/);
    expect(out.html).toContain('Job title 1');
    expect(out.html).toContain('href="/jobs/job-2/"');
    const state = out.state;
    expect(state.queries.map((q) => q.queryKey[0])).toEqual(['search']);
  });

  it('renders a country shard for an anonymous visitor from the feed', () => {
    const env = {
      pathname: '/l/ke/',
      search: '',
      dataset: { localeCountry: 'KE', localeLanguages: 'en,sw' },
    };
    const [need] = render.shardNeeds(env);
    expect(need!.params).toMatchObject({
      country: 'KE',
      lang: 'en,sw',
      sort: 'recent',
      tier_limit: '25',
    });
    const out = render.renderShard(env, [
      {
        context: { country: 'KE', languages: ['en', 'sw'], region: '' },
        tiers: [
          {
            id: 'local',
            label: 'Near you',
            cursor: '',
            has_more: false,
            country: 'KE',
            jobs: [row(3)],
          },
        ],
        facets: {},
        sort: 'recent',
      },
    ]);
    expect(out.html).toContain('Near you');
    expect(out.html).toContain('Job title 3');
  });
});
