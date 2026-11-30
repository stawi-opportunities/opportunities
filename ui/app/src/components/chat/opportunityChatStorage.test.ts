import { describe, expect, it } from 'vitest';
import {
  MAX_HISTORY_CHARS,
  MAX_HISTORY_MESSAGES,
  MAX_JOB_REFS,
  MAX_STORED_MESSAGES,
  appendEngagedTurn,
  dedupeJobs,
  historyForApi,
  jobRefFromSnap,
  loadOpportunityChat,
  migrateLegacy,
  startsJobRun,
  type OpportunityChatStore,
} from './opportunityChatStorage';

const empty: OpportunityChatStore = { messages: [], fields: {}, jobs: [], updated_at: '' };
const job = (n: number) => ({ id: `opp_${n}`, title: `Job ${n}`, company: `Co ${n}` });

describe('opportunity chat store', () => {
  it('records an engaged turn with a compact reference, deduped', () => {
    let s = appendEngagedTurn(empty, { user: 'Am I a fit?', reply: 'Yes', job: job(2) });
    s = appendEngagedTurn(s, { user: 'Salary?', reply: 'Not listed', job: job(2) });
    expect(s.jobs).toEqual([job(2)]);
    expect(s.messages).toHaveLength(4);
    expect(s.messages[0]).toEqual({ role: 'user', content: 'Am I a fit?', job: job(2) });
    expect(s.messages[1]).toEqual({ role: 'assistant', content: 'Yes' });
  });

  it('a turn without a job records none', () => {
    const s = appendEngagedTurn(empty, { user: 'Attached CV: cv.pdf', reply: 'Thanks' });
    expect(s.jobs).toEqual([]);
    expect(s.messages[0]?.job).toBeUndefined();
  });

  it('caps the transcript and the job list', () => {
    let s = empty;
    for (let i = 0; i < 40; i++)
      s = appendEngagedTurn(s, { user: `q${i}`, reply: `a${i}`, job: job(i) });
    expect(s.messages).toHaveLength(MAX_STORED_MESSAGES);
    expect(s.messages.at(-1)?.content).toBe('a39');
    expect(s.jobs).toHaveLength(MAX_JOB_REFS);
    expect(s.jobs.at(-1)?.id).toBe('opp_39');
  });

  it('dedupes jobs keeping the latest position', () => {
    expect(dedupeJobs([job(1), job(2), job(1)]).map((j) => j.id)).toEqual(['opp_2', 'opp_1']);
  });

  it('sends a bounded history tail', () => {
    const msgs = Array.from({ length: 50 }, (_, i) => ({
      role: (i % 2 ? 'assistant' : 'user') as 'user' | 'assistant',
      content: 'x'.repeat(100) + i,
    }));
    const h = historyForApi(msgs);
    expect(h).toHaveLength(MAX_HISTORY_MESSAGES);
    expect(h.at(-1)?.content.endsWith('49')).toBe(true);

    const big = Array.from({ length: 5 }, () => ({
      role: 'user' as const,
      content: 'y'.repeat(4000),
    }));
    const hb = historyForApi(big);
    expect(hb).toHaveLength(1);
    expect(hb.reduce((n, m) => n + m.content.length, 0)).toBeLessThanOrEqual(MAX_HISTORY_CHARS);
  });

  it('builds a reference without the description', () => {
    expect(jobRefFromSnap({ id: 'o1', slug: 's1', title: 'T', issuing_entity: 'C' })).toEqual({
      id: 'o1',
      slug: 's1',
      title: 'T',
      company: 'C',
    });
  });

  it('labels only the turn where the job changes', () => {
    const m = [
      { role: 'user' as const, content: 'a', job: job(1) },
      { role: 'assistant' as const, content: 'b' },
      { role: 'user' as const, content: 'c', job: job(1) },
      { role: 'user' as const, content: 'd', job: job(2) },
    ];
    expect([0, 2, 3].map((i) => startsJobRun(m, i))).toEqual([true, false, true]);
  });

  it('migrates a v1 store by dropping view-only turns', () => {
    const out = migrateLegacy({
      messages: [
        { role: 'assistant', content: "You're viewing X at Y." },
        { role: 'user', content: 'hi' },
        { role: 'assistant', content: 'hello', card: { title: 'X', href: '/x' } },
      ],
    });
    expect(out?.messages).toEqual([
      { role: 'user', content: 'hi' },
      { role: 'assistant', content: 'hello' },
    ]);
    expect(migrateLegacy(null)).toBeNull();
  });
});

describe('listing text in stored fields', () => {
  const listing = 'CURRENT LISTING (in view on the page)\nTitle: Data Analyst';

  it('is scrubbed when a v1 store is migrated', () => {
    const out = migrateLegacy({
      messages: [],
      fields: { extra_info: listing, target_job_title: 'PM' },
    });
    expect(out?.fields).toEqual({ target_job_title: 'PM' });
  });

  it('is scrubbed on load, and a leftover v1 key is removed', () => {
    sessionStorage.setItem(
      'stawi.opportunity.chat.v2',
      JSON.stringify({ messages: [], fields: { extra_info: listing }, jobs: [] })
    );
    sessionStorage.setItem('stawi.opportunity.chat.v1', JSON.stringify({ messages: [] }));
    expect(loadOpportunityChat()?.fields).toEqual({});
    expect(sessionStorage.getItem('stawi.opportunity.chat.v1')).toBeNull();
  });
});

describe('corrupt stored messages', () => {
  it('historyForApi and load skip malformed entries', () => {
    const corrupt = [
      { role: 'user', content: 42 },
      null,
      { role: 'system', content: 'x' },
      { role: 'user', content: 'ok', job: { id: 7, title: 'T' } },
      { role: 'assistant', content: 'fine', job: { id: 'j', title: 'Job', evil: '<script>' } },
    ] as unknown as Parameters<typeof historyForApi>[0];
    expect(historyForApi(corrupt)).toEqual([
      { role: 'user', content: 'ok' },
      { role: 'assistant', content: 'fine', job: { id: 'j', title: 'Job' } },
    ]);

    sessionStorage.setItem(
      'stawi.opportunity.chat.v2',
      JSON.stringify({ messages: corrupt, fields: {}, jobs: [{ id: 1 }, { id: 'a', title: 'A' }] })
    );
    const loaded = loadOpportunityChat();
    expect(loaded?.messages).toHaveLength(2);
    expect(loaded?.jobs).toEqual([{ id: 'a', title: 'A' }]);
  });
});
