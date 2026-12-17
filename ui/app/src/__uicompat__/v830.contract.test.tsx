/**
 * UI-compat (not for commit): origin/main UI code paths fed with raw
 * responses captured from the v8.3.0 Go handlers
 * (ui/e2e/uicompat/fixtures, see the zz_uicompat capture tests under apps).
 */
import { readFileSync } from 'node:fs';
import path from 'node:path';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactNode } from 'react';

const FIX = path.resolve(__dirname, '../../../e2e/uicompat/fixtures');
const raw = (n: string) => readFileSync(path.join(FIX, `${n}.json`), 'utf8');
const fx = (n: string) => JSON.parse(raw(n));

// The auth runtime: a fake whose answers are the captured Go responses.
// Errors are thrown the way @stawi/auth-runtime does: "API <status>: <body[:200]>".
type Answer = { status: number; body: string };
const routes = new Map<string, Answer[]>();
const calls: { method: string; path: string; headers?: Record<string, string> }[] = [];
function answer(key: string): unknown {
  const q = routes.get(key);
  if (!q || q.length === 0) throw Object.assign(new Error(`API 404: no fixture for ${key}`), { code: 'API_NOT_FOUND' });
  const a = q.length > 1 ? q.shift()! : q[0]!;
  if (a.status >= 400) throw Object.assign(new Error(`API ${a.status}: ${a.body.slice(0, 200)}`), {});
  return a.body ? JSON.parse(a.body) : undefined;
}
vi.mock('@/auth/runtime', () => ({
  authRuntime: () => ({
    fetch: async (p: string, init?: { method?: string; headers?: Record<string, string> }) => {
      const method = init?.method ?? 'GET';
      calls.push({ method, path: p, headers: init?.headers });
      return answer(`${method} ${p}`);
    },
    upload: async (p: string) => {
      calls.push({ method: 'PUT', path: p });
      return answer(`PUT ${p}`);
    },
  }),
}));
vi.mock('@/hooks/useCandidateProfile', () => ({ useCandidateProfile: () => ({ data: undefined }) }));
const toasts: { msg: string; kind?: string }[] = [];
vi.mock('@/hooks/useToast', () => ({
  useToast: () => ({ push: (msg: string, kind?: string) => toasts.push({ msg, kind }) }),
}));

beforeEach(() => {
  routes.clear();
  calls.length = 0;
  toasts.length = 0;
});
afterEach(() => vi.unstubAllGlobals());

function wrap(node: ReactNode) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(<QueryClientProvider client={client}>{node}</QueryClientProvider>);
}

describe('#256 list rows without description', () => {
  it('fixtures really have no description on list rows, and the detail has it', () => {
    for (const n of ['search', 'search_recent', 'latest', 'top', 'category_jobs', 'related', 'feed', 'feed_tier'])
      expect(raw(n)).not.toContain('"description"');
    expect(fx('detail').description).toContain('Full body for src');
    expect(fx('search').results[0].snippet).toBeTruthy();
  });

  it('SSR list island (functions/_lib/lists.ts → ssr/render) renders v8.3.0 search rows', async () => {
    const r = await import('@/ssr/render');
    const env = { pathname: '/jobs/', search: '', dataset: { kind: 'job' } };
    const out = r.renderJobList(env, [fx('search_recent')]);
    for (const row of fx('search_recent').results) {
      expect(out.html).toContain(row.title);
      expect(out.html).toContain(`href="/jobs/${row.slug}/"`);
    }
    expect(out.html).not.toContain('undefined');
  });

  it('category and search-with-query pages render too', async () => {
    const r = await import('@/ssr/render');
    const out = r.renderCategory(
      { pathname: '/categories/finance/', search: '?q=accountant', dataset: { kind: 'job', category: 'finance' } },
      [fx('search')]
    );
    expect(out.html).toContain('Senior Accountant');
  });
});

describe('#256 /related split', () => {
  it('splitRelated reads similar + same_company from the v8.3.0 body', async () => {
    const { splitRelated } = await import('@/api/related');
    expect(splitRelated(fx('related'), 'src')).toMatchObject({
      similar: [{ slug: 'near' }],
      sameCompany: [{ slug: 'acme-clerk' }],
      companyName: 'Acme Ltd',
    });
    const noemb = splitRelated(fx('related_noemb'), 'noemb');
    expect(noemb.similar.length).toBeGreaterThan(0);
    expect(noemb.similar.every((s) => s.slug !== 'noemb')).toBe(true);
  });

  it('RelatedOpportunities renders both rails from the real response', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(raw('related'), { status: 200, headers: { 'Content-Type': 'application/json' } })));
    const { RelatedOpportunities } = await import('@/components/RelatedOpportunities');
    wrap(<RelatedOpportunities snap={{ ...fx('detail'), kind: 'job' }} />);
    expect(await screen.findByText('Financial Accountant')).toBeTruthy();
    expect(screen.getByText('Accounts Clerk')).toBeTruthy();
    expect(screen.getByText(/More from Acme Ltd/i)).toBeTruthy();
  });

  it('a 404 related answer renders nothing (no crash)', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response(raw('related_404'), { status: 404 })));
    const { fetchRelated } = await import('@/api/related');
    expect(await fetchRelated('missing')).toEqual({ similar: [], sameCompany: [], companyName: '' });
  });
});

describe('#259 one-month passes', () => {
  it('both MeSubscription readers take access_until', async () => {
    routes.set('GET /matching/me/subscription', [{ status: 200, body: raw('me_subscription_active') }]);
    const a = await (await import('@/api/candidates')).fetchMeSubscription();
    const b = await (await import('@/api/profile')).fetchMeSubscription();
    expect(a.access_until).toBe('2026-12-30T00:00:00Z');
    expect(b.access_until).toBe('2026-12-30T00:00:00Z');
    expect(b.cancel_at_period_end).toBe(true);
  });

  it('cancel and change-plan read access_until (shape from billing_subscription.go)', async () => {
    routes.set('POST /matching/billing/cancel', [
      { status: 200, body: JSON.stringify({ success: true, effective_date: '2026-12-30T00:00:00Z', access_until: '2026-12-30T00:00:00Z' }) },
    ]);
    routes.set('POST /matching/billing/change-plan', [
      { status: 200, body: JSON.stringify({ success: true, new_plan: 'pro', prorated_amount: 0, prorated_credit: 0, access_until: '2026-12-30T00:00:00Z' }) },
    ]);
    const billing = await import('@/api/billing');
    expect((await billing.cancelSubscription({ reason: 'x' } as never)).access_until).toBe('2026-12-30T00:00:00Z');
    expect((await billing.changePlan({ plan_id: 'pro' } as never)).access_until).toBe('2026-12-30T00:00:00Z');
  });
});

describe('#260/#273 async CV sectioning', () => {
  it('waitForCVStructure returns the done document for the 202 job id', async () => {
    const put = fx('me_cv_put_202');
    const seq = [fx('me_cv_get_processing'), fx('me_cv_get_done')];
    const { waitForCVStructure } = await import('@/api/profile');
    const doc = await waitForCVStructure(put.structure_job_id, { intervalMs: 1, fetchDoc: async () => seq.shift() ?? null });
    expect(doc?.structure_status).toBe('done');
    expect(doc?.profile_fields?.current_title).toBe('Senior Go Engineer');
  });

  it('upload error wording for the real 429 / 503 problem bodies and 413', async () => {
    const { uploadErrorMessage } = await import('@/api/profile');
    const e = (s: number, b: string) => new Error(`API ${s}: ${b.slice(0, 200)}`);
    expect(uploadErrorMessage(e(429, raw('me_cv_put_429'))).text).toMatch(/about 10 minutes/);
    expect(uploadErrorMessage(e(503, raw('me_cv_put_503'))).text).toMatch(/could not start reading/);
    expect(
      uploadErrorMessage(e(413, '{"type":"about:blank","title":"document_too_large","status":413,"detail":"cv document exceeds size limits"}')).text
    ).toMatch(/too large/);
  });

  it('CVDetailsTab: PUT 202 → polls GET /me/cv → hydrates from profile_fields', async () => {
    routes.set('GET /matching/me/profile-fields', [{ status: 200, body: '{}' }]);
    routes.set('GET /matching/api/me/profile-fields', [{ status: 200, body: '{}' }]);
    routes.set('GET /matching/me/cv', [
      { status: 200, body: raw('me_cv_get_none') },
      { status: 200, body: raw('me_cv_get_processing') },
      { status: 200, body: raw('me_cv_get_done') },
    ]);
    routes.set('PUT /matching/me/cv', [{ status: 202, body: raw('me_cv_put_202') }]);
    // The 202 job id must equal the GET's job id for the poll to finish.
    const put = fx('me_cv_put_202');
    const done = fx('me_cv_get_done');
    put.structure_job_id = done.structure_job_id;
    routes.set('PUT /matching/me/cv', [{ status: 202, body: JSON.stringify(put) }]);
    const { CVDetailsTab } = await import('@/components/cv/CVDetailsTab');
    const { container } = wrap(<CVDetailsTab />);
    await waitFor(() => expect(calls.some((c) => c.path === '/matching/me/cv')).toBe(true));
    const input = container.querySelector('input[type="file"]') as HTMLInputElement;
    await act(async () => {
      fireEvent.change(input, { target: { files: [new File(['%PDF-1.4'], 'resume.pdf', { type: 'application/pdf' })] } });
    });
    expect(await screen.findByTestId('cv-reading')).toBeTruthy();
    await waitFor(() => expect(toasts.some((t) => /Your CV is read\. We filled 5/.test(t.msg))).toBe(true), { timeout: 8000 });
    expect(screen.getByDisplayValue('Senior Go Engineer')).toBeTruthy();
  }, 15000);

  it('CVDetailsTab: a failed job shows the failure callout', async () => {
    const put = fx('me_cv_put_202');
    const failed = fx('me_cv_get_failed');
    put.structure_job_id = failed.structure_job_id;
    routes.set('GET /matching/me/profile-fields', [{ status: 200, body: '{}' }]);
    routes.set('GET /matching/me/cv', [{ status: 200, body: raw('me_cv_get_none') }, { status: 200, body: JSON.stringify(failed) }]);
    routes.set('PUT /matching/me/cv', [{ status: 202, body: JSON.stringify(put) }]);
    const { CVDetailsTab } = await import('@/components/cv/CVDetailsTab');
    const { container } = wrap(<CVDetailsTab />);
    await waitFor(() => expect(calls.some((c) => c.path === '/matching/me/cv')).toBe(true));
    const input = container.querySelector('input[type="file"]') as HTMLInputElement;
    await act(async () => {
      fireEvent.change(input, { target: { files: [new File(['%PDF-1.4'], 'resume.pdf', { type: 'application/pdf' })] } });
    });
    await waitFor(() => expect(screen.getByTestId('cv-reading').textContent).toMatch(/could not read the sections/), { timeout: 8000 });
  }, 15000);

  it('CVDetailsTab: a 429 upload shows the rate-limit wording', async () => {
    routes.set('GET /matching/me/profile-fields', [{ status: 200, body: '{}' }]);
    routes.set('GET /matching/me/cv', [{ status: 200, body: raw('me_cv_get_none') }]);
    routes.set('PUT /matching/me/cv', [{ status: 429, body: raw('me_cv_put_429') }]);
    const { CVDetailsTab } = await import('@/components/cv/CVDetailsTab');
    const { container } = wrap(<CVDetailsTab />);
    await waitFor(() => expect(calls.some((c) => c.path === '/matching/me/cv')).toBe(true));
    const input = container.querySelector('input[type="file"]') as HTMLInputElement;
    await act(async () => {
      fireEvent.change(input, { target: { files: [new File(['%PDF-1.4'], 'resume.pdf', { type: 'application/pdf' })] } });
    });
    await waitFor(() => expect(toasts.some((t) => /about 10 minutes/.test(t.msg))).toBe(true));
  });
});

describe('#249 report a listing', () => {
  async function submitWith(a: Answer) {
    routes.set('POST /opportunities/opportunities/live/flag', [a]);
    const FlagModal = (await import('@/components/FlagModal')).default;
    const { container } = wrap(<FlagModal slug="live" />);
    fireEvent.click(container.querySelector('button')!);
    await act(async () => {
      fireEvent.submit(container.querySelector('form')!);
    });
    return container;
  }
  const meta = (n: string) => readFileSync(path.join(FIX, `${n}.meta`), 'utf8');
  const status = (n: string) => ({ Created: 201, Unauthorized: 401, 'Not Found': 404, Conflict: 409, 'Too Many Requests': 429 })[meta(n).split('|')[0]!]!;

  it('201 → thank you, sent through the auth runtime (Bearer) to the gateway path', async () => {
    const c = await submitWith({ status: status('flag_201'), body: raw('flag_201') });
    await waitFor(() => expect(c.textContent).toMatch(/thank/i));
    expect(calls.at(-1)).toMatchObject({ method: 'POST', path: '/opportunities/opportunities/live/flag' });
  });
  it('401 → sign in again', async () => {
    const c = await submitWith({ status: status('flag_401'), body: raw('flag_401') });
    await waitFor(() => expect(c.textContent).toMatch(/signed in/i));
  });
  it('409 → already flagged', async () => {
    const c = await submitWith({ status: status('flag_409'), body: raw('flag_409') });
    await waitFor(() => expect(c.textContent).toMatch(/already/i));
  });
  it('404 and 429 → generic error text (shows the raw API message)', async () => {
    let c = await submitWith({ status: status('flag_404'), body: raw('flag_404') });
    await waitFor(() => expect(c.textContent).toMatch(/Could not submit flag/));
    console.log('404 UI text:', c.querySelector('form')?.textContent?.match(/Could not submit flag:[^]*?(?=Cancel)/)?.[0]);
    c.remove();
    c = await submitWith({ status: status('flag_429'), body: raw('flag_429') });
    await waitFor(() => expect(c.textContent).toMatch(/Could not submit flag/));
    console.log('429 UI text:', c.querySelector('form')?.textContent?.match(/Could not submit flag:[^]*?(?=Cancel)/)?.[0]);
  });
});
