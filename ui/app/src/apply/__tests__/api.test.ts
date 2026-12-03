import { afterEach, describe, expect, it, vi } from 'vitest';

const fetchMock = vi.fn();
vi.mock('@/auth/runtime', () => ({ authRuntime: () => ({ fetch: fetchMock }) }));

import { applyToJob, listMyApplications, newApplyKey, outcomeOf } from '../api';

afterEach(() => fetchMock.mockReset());

const apiError = (status: number, body: string) => new Error(`API ${status}: ${body}`);

describe('applyToJob', () => {
  it('sends consent, the trimmed note and the idempotency key to the ATS', async () => {
    fetchMock.mockResolvedValue({
      application: { id: 'a1', jobId: 'j1', createdAt: '2026-12-03T08:00:00Z' },
      created: true,
    });
    const r = await applyToJob('j1', '  I can start Monday.  ', 'apply_k1');
    expect(r).toMatchObject({ kind: 'applied', created: true, application: { id: 'a1' } });
    const [path, init] = fetchMock.mock.calls[0]!;
    expect(path).toBe('/ats/ats.v1.AtsService/ApplyToJob');
    expect(init.headers).toMatchObject({ 'Idempotency-Key': 'apply_k1' });
    expect(JSON.parse(init.body)).toEqual({
      job_id: 'j1',
      consent: true,
      cover_note: 'I can start Monday.',
    });
  });

  it('leaves an empty note out and reads created=false as already applied', async () => {
    fetchMock.mockResolvedValue({ application: { id: 'a1' } });
    const r = await applyToJob('j1', '   ', 'k');
    expect(r).toMatchObject({ kind: 'applied', created: false });
    expect(JSON.parse(fetchMock.mock.calls[0]![1].body)).toEqual({ job_id: 'j1', consent: true });
  });

  it.each([
    [apiError(404, '{"code":"not_found","message":"job is not open for applications"}'), 'closed'],
    [apiError(404, '404 page not found'), 'unavailable'],
    [
      apiError(429, '{"code":"resource_exhausted","message":"at most 20 applications per hour"}'),
      'limit',
    ],
    [apiError(401, '{"code":"unauthenticated"}'), 'signin'],
    [apiError(501, '{"code":"unimplemented"}'), 'unavailable'],
    [apiError(502, '<html>bad gateway</html>'), 'unavailable'],
    [apiError(500, '{"code":"internal","message":"boom"}'), 'error'],
    [apiError(400, '{"code":"invalid_argument","message":"consent required"}'), 'error'],
    [new TypeError('Failed to fetch'), 'unavailable'],
    // A post held for review or removed by a moderator is not open.
    [apiError(404, '{"code":"not_found","message":"job is not open for applications"}'), 'closed'],
    // The ATS could not check the catalog.
    [apiError(503, '{"code":"unavailable","message":"catalog unavailable"}'), 'unavailable'],
  ])('maps %s to %s', async (err, kind) => {
    fetchMock.mockRejectedValue(err);
    expect((await applyToJob('j1', '', 'k')).kind).toBe(kind);
    expect(outcomeOf(err).kind).toBe(kind);
  });
});

describe('listMyApplications', () => {
  it('follows next_page_token and fills defaults', async () => {
    fetchMock
      .mockResolvedValueOnce({ applications: [{ id: 'a', jobTitle: 'Cook' }], nextPageToken: 't2' })
      .mockResolvedValueOnce({ applications: [{ id: 'b', stage: 'screen' }] });
    const out = await listMyApplications();
    expect(out.map((a) => [a.id, a.stage])).toEqual([
      ['a', 'applied'],
      ['b', 'screen'],
    ]);
    expect(JSON.parse(fetchMock.mock.calls[1]![1].body)).toMatchObject({ page_token: 't2' });
  });
});

it('makes a fresh apply key each time', () => {
  expect(newApplyKey()).not.toBe(newApplyKey());
  expect(newApplyKey()).toMatch(/^apply_/);
});
