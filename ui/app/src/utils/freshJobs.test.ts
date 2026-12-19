import { describe, expect, it } from 'vitest';
import { drawFresh, FRESH_SLOTS, isFresh, jobKey, readSeen, seenCookie } from './freshJobs';
import type { FeedTier, SearchResult } from '@/types/search';

const NOW = Date.parse('2026-12-19T12:00:00Z');
const DAY = 86_400_000;

/** A repeatable random source (mulberry32). */
function seeded(seed: number) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

const WORK = ['healthcare', 'retail', 'logistics', 'education', 'hospitality', 'finance'];

function pool(cc: string, n: number, over: (i: number) => Partial<SearchResult> = () => ({})) {
  return Array.from({ length: n }, (_, i) => {
    const slug = `job-${cc.toLowerCase()}${String(i).padStart(6, '0')}`;
    return {
      id: slug,
      slug,
      title: `Job ${i}`,
      company: `Employer ${cc} ${i}`,
      country: cc,
      category: WORK[i % WORK.length],
      kind: 'job',
      posted_at: new Date(NOW - (i % 10) * DAY - 3600_000).toISOString(),
      ...over(i),
    } as SearchResult;
  });
}

const tier = (id: string, jobs: SearchResult[], label = '') =>
  ({ id, label, jobs, cursor: '', has_more: false }) as unknown as FeedTier;
const feedOf = (country: string, ...tiers: FeedTier[]) => ({
  context: { country, languages: [], region: '' } as never,
  tiers,
});
const draw = (feed: ReturnType<typeof feedOf>, seed: number, seen?: ReadonlySet<string>) =>
  drawFresh(feed, { random: seeded(seed), now: NOW, seen });
const ids = (d: ReturnType<typeof drawFresh>) => d.sections.flatMap((s) => s.jobs.map((j) => j.id));
const sorted = (d: ReturnType<typeof drawFresh>) => ids(d).sort();

describe('drawFresh', () => {
  it.each(['US', 'IN', 'KE'])('%s: two visits see different jobs, all from there', (cc) => {
    const feed = feedOf(cc, tier('local', pool(cc, 40)), tier('global', pool('BR', 20)));
    const [a, b] = [draw(feed, 1), draw(feed, 2)];
    expect(sorted(a)).not.toEqual(sorted(b));
    for (const d of [a, b]) {
      expect(d.sections.map((s) => s.tier)).toEqual(['local']);
      expect(d.sections[0]!.jobs.every((j) => j.country === cc)).toBe(true);
      expect(new Set(ids(d)).size).toBe(FRESH_SLOTS);
    }
  });

  it('the same random source gives the same pick (stable baselines)', () => {
    const feed = feedOf('DE', tier('local', pool('DE', 40)));
    expect(ids(draw(feed, 7))).toEqual(ids(draw(feed, 7)));
  });

  it('never shows an old, undated, future, closed or non-job listing', () => {
    const bad: Partial<SearchResult>[] = [
      { posted_at: new Date(NOW - 15 * DAY).toISOString() },
      { posted_at: undefined },
      { posted_at: new Date(NOW + DAY).toISOString() },
      { deadline: new Date(NOW - 2 * DAY).toISOString() },
      { kind: 'tender' },
    ];
    const jobs = [...pool('US', 3), ...pool('US', 5, (i) => ({ id: `bad${i}`, ...bad[i] }))];
    for (let seed = 0; seed < 20; seed++) {
      expect(sorted(draw(feedOf('US', tier('local', jobs)), seed))).toEqual(
        pool('US', 3).map((j) => j.id)
      );
    }
  });

  it('puts only the visitor’s country under its heading, whatever the API sent', () => {
    const mixed = [...pool('BR', 2), ...pool('KE', 10)];
    const d = draw(
      feedOf('BR', tier('local', mixed), tier('global', [...mixed, ...pool('US', 9)])),
      3
    );
    expect(d.sections[0]!.jobs.map((j) => j.country)).toEqual(['BR', 'BR']);
    expect(d.sections[1]!.jobs.some((j) => j.country === 'BR')).toBe(false);
    expect(new Set(ids(d)).size).toBe(FRESH_SLOTS);
  });

  it('a small pool shows all it has, then the region, then a world that varies by visit', () => {
    const feed = feedOf(
      'DE',
      tier('local', pool('DE', 2)),
      tier('regional', pool('FR', 1), 'Western Europe'),
      tier(
        'global',
        ['US', 'IN', 'KE', 'PH', 'GB', 'CA'].flatMap((c) => pool(c, 3))
      )
    );
    const a = draw(feed, 1);
    expect(a.sections.map((s) => [s.tier, s.label, s.jobs.length])).toEqual([
      ['local', '', 2],
      ['regional', 'Western Europe', 1],
      ['global', '', 5],
    ]);
    expect(new Set(a.sections[2]!.jobs.map((j) => j.country)).size).toBe(5);
    expect(sorted(a)).not.toEqual(sorted(draw(feed, 5)));
  });

  it('spreads employers and kinds of work, and caps an employer at two', () => {
    const bulk = pool('US', 30, () => ({ company: 'Mega Corp', category: 'retail' }));
    const others = pool('US', 5, (i) => ({ id: `o${i}`, slug: `other-${i}0000000` }));
    const d = draw(feedOf('US', tier('local', [...bulk, ...others])), 4);
    expect(ids(d).filter((id) => id.startsWith('o'))).toHaveLength(5);
    expect(d.sections[0]!.jobs.filter((j) => j.company === 'Mega Corp')).toHaveLength(2);

    const wide = draw(feedOf('US', tier('local', pool('US', 40))), 9);
    expect(new Set(wide.sections[0]!.jobs.map((j) => j.category)).size).toBe(WORK.length);
  });

  it('leaves out what the last visits showed while the pool has others', () => {
    const feed = feedOf('IN', tier('local', pool('IN', 40)));
    const first = draw(feed, 1).sections[0]!.jobs;
    const seen = new Set(first.map(jobKey));
    for (let s = 0; s < 20; s++) {
      expect(draw(feed, s, seen).sections[0]!.jobs.some((j) => seen.has(jobKey(j)))).toBe(false);
    }
    // Too few others: the seen ones come back rather than an empty list.
    expect(ids(draw(feedOf('IN', tier('local', first)), 1, seen))).toHaveLength(FRESH_SLOTS);
  });

  it.each(['', 'XX', 'T1'])('an unknown country (%j) is no country', (cc) => {
    const d = draw(feedOf(cc, tier('global', pool('US', 9))), 1);
    expect(d.country).toBe('');
    expect(d.sections.map((s) => s.tier)).toEqual(['global']);
  });

  it('empty pools draw nothing', () => {
    expect(draw(feedOf('BR'), 1).sections).toEqual([]);
  });
});

describe('isFresh', () => {
  it('keeps two weeks and no more', () => {
    const at = (ms: number) =>
      pool('US', 1, () => ({ posted_at: new Date(NOW - ms).toISOString() }))[0]!;
    expect(isFresh(at(14 * DAY), NOW)).toBe(true);
    expect(isFresh(at(14 * DAY + 1000), NOW)).toBe(false);
  });
});

describe('the seen cookie', () => {
  it('holds the newest three visits and ignores anything else', () => {
    const of = (cc: string) => draw(feedOf(cc, tier('local', pool(cc, 8))), 1);
    const first = seenCookie(of('US'), [], true);
    expect(first).toMatch(/; path=\/; SameSite=Lax; Secure$/);
    const keys = readSeen(`x=1; ${first.split(';')[0]}; y=2`);
    expect(keys).toEqual(of('US').sections[0]!.jobs.map(jobKey));
    let prev = keys;
    for (const cc of ['DE', 'IN', 'BR']) prev = readSeen(seenCookie(of(cc), prev, false));
    expect(prev).toHaveLength(24);
    expect(prev.slice(0, 8)).toEqual(of('BR').sections[0]!.jobs.map(jobKey));
    expect(prev.some((k) => keys.includes(k))).toBe(false);
    expect(readSeen('fresh_jobs=<script>')).toEqual([]);
    expect(readSeen(null)).toEqual([]);
  });
});
