// UI-compat (not for commit): Pages Functions modules fed with responses
// captured from the v8.3.0 Go handlers (ui/e2e/uicompat/fixtures).
import { readFileSync } from 'node:fs';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { buildMeta, buildJobPosting, renderArticle, type JobSnapshot } from '../../../functions/_lib/job-page';
import { sanitizeDescription } from '../../../functions/_lib/sanitize';
import { chunkEntries, chunkTotal } from '../../../functions/_lib/sitemap';

const fx = (n: string) => JSON.parse(readFileSync(new URL(`../uicompat/fixtures/${n}.json`, import.meta.url), 'utf8'));
afterEach(() => vi.unstubAllGlobals());

describe('job page Function on the v8.3.0 detail body', () => {
  it('meta, JSON-LD and article read description from the detail endpoint', async () => {
    const snap = fx('detail') as JobSnapshot;
    const html = await sanitizeDescription(snap.description_html || snap.description || '');
    expect(html).toContain('Full body for src');
    const meta = buildMeta(snap, 'https://stawicv.com/jobs/src/');
    expect(meta.description).toContain('Full body for src');
    const ld = buildJobPosting(snap, { url: 'https://stawicv.com/jobs/src/', descriptionHtml: html, now: Date.now(), siteUrl: 'https://stawicv.com' });
    expect(ld).not.toBeNull();
    expect(renderArticle(snap, html, Date.now())).toContain('Senior Accountant');
  });
});

describe('sitemap Function on the v8.3.0 search body', () => {
  it('reads slug/kind/posted_at/total from real rows', async () => {
    const body = fx('search_recent');
    vi.stubGlobal('fetch', async () => new Response(JSON.stringify(body), { status: 200 }));
    const env = { JOBS_API_URL: 'https://api.test/opportunities', SITEMAP_PAGES_PER_CHUNK: '1' } as never;
    expect(await chunkTotal(env)).toBeGreaterThanOrEqual(1);
    const entries = await chunkEntries(env, 1, { get: async () => undefined, put: async () => {} });
    expect(entries.map((e) => e.path)).toEqual(body.results.map((r: { slug: string }) => `/jobs/${r.slug}/`));
    expect(entries.every((e) => /^\d{4}-\d{2}-\d{2}$/.test(e.lastmod ?? ''))).toBe(true);
  });
});
