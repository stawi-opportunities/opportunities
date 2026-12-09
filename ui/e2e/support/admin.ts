import type { Page, Route } from '@playwright/test';
import { API } from './mock';

const OVERVIEW = {
  counts: {
    active_jobs: 5566, hidden_jobs: 41, sources_active: 118, sources_paused: 6, sources_total: 124,
    queue_pending: 212, queue_processing: 8, queue_dead: 3, rejected_24h: 57, published_24h: 431,
    crawl_jobs_24h: 380, crawl_failed_24h: 12, active_runs: 4,
  },
  rejection_reasons: { duplicate: 31, expired: 14, low_quality: 12 },
  recent: [
    { canonical_id: 'c1', slug: 'accounts-assistant-at-hr-studio-1a2b', kind: 'job', title: 'Accounts Assistant', country: 'UG', remote: false, apply_url: 'https://example.com', last_seen_at: '2026-11-29T08:10:00Z', hidden: false },
    { canonical_id: 'c2', slug: 'qa-automation-engineer-at-watu-3c4d', kind: 'job', title: 'QA Automation Engineer', country: 'KE', remote: false, apply_url: 'https://example.com', last_seen_at: '2026-11-29T07:55:00Z', hidden: true },
  ],
  generated_at: '2026-11-29T09:00:00Z',
};

type Setting = {
  key: string; group: string; label: string; description: string; type: string; default: string; env: string;
  enum?: string[]; min?: string; max?: string; consumers: string[]; apply: 'live' | 'restart'; confirm: boolean;
  override: string | null; version: number; updated_by?: string; updated_at?: string; confirm_when?: string;
  effective?: Record<string, { value: string; reported_at: string; stale: boolean; instances?: number; disagree?: boolean; values?: string[] }>;
};

function settings(): Setting[] {
  return [
    {
      key: 'how_to_apply.unpeeled_mode', group: 'how_to_apply', label: 'Unpeeled listing text',
      description: 'What a listing shows until the how-to-apply backfill has peeled it.',
      type: 'enum', enum: ['hold', 'excerpt', 'publish'], default: 'hold', env: 'HOW_TO_APPLY_UNPEELED_MODE',
      consumers: ['worker'], apply: 'live', confirm: true, override: null, version: 0,
    },
    {
      key: 'how_to_apply.backfill_limit', group: 'how_to_apply', label: 'Backfill rows per tick',
      description: 'Rows the backfill peels per tick.', type: 'int', default: '25', min: '1', max: '200',
      env: 'HOW_TO_APPLY_BACKFILL_LIMIT', consumers: ['crawler'], apply: 'live', confirm: false,
      override: '40', version: 3, updated_by: 'prof_other', updated_at: '2026-11-28T10:00:00Z',
    },
    {
      key: 'reconcile.grace', group: 'reconcile', label: 'Grace period',
      description: 'How long a listing may be missing before reconcile hides it.', type: 'duration', default: '48h',
      min: '0s', max: '720h', env: 'RECONCILE_GRACE', consumers: ['worker'], apply: 'live', confirm: false,
      override: null, version: 0,
    },
    {
      key: 'crawl.host_interval', group: 'crawl', label: 'Per-host spacing',
      description: 'Minimum time between two requests to one host.', type: 'duration', default: '1s',
      min: '250ms', max: '60s', env: 'CRAWL_HOST_INTERVAL', consumers: ['crawler'], apply: 'restart', confirm: false,
      override: '2s', version: 1, updated_by: 'prof_other', updated_at: '2026-11-29T10:00:00Z',
      // The crawler started before the override: it still runs with what it loaded then.
      effective: { crawler: { value: '1s', reported_at: '2026-11-30T08:59:30Z', stale: false, instances: 2, disagree: false, values: ['1s'] } },
    },
    {
      key: 'reconcile.max_fraction', group: 'reconcile', label: 'Breaker: largest share hidden',
      description: 'Reconcile parks instead of hiding more than this share of a source.', type: 'float', default: '0.3',
      min: '0', max: '1', env: 'RECONCILE_MAX_FRACTION', consumers: ['worker'], apply: 'live', confirm: false,
      confirm_when: 'above the default', override: null, version: 0,
      effective: { worker: { value: '0.3', reported_at: '2026-11-30T08:59:30Z', stale: false, instances: 1, disagree: false, values: ['0.3'] } },
    },
    {
      key: 'reconcile.max_rows', group: 'reconcile', label: 'Breaker: most rows hidden',
      description: 'Reconcile parks instead of hiding more than this many listings of a source in one run.', type: 'int',
      default: '500', min: '0', max: '100000', env: 'RECONCILE_MAX_ROWS', consumers: ['worker'], apply: 'live', confirm: false,
      confirm_when: '0 (no limit)', override: null, version: 0,
    },
    {
      key: 'crawl.slice_pages', group: 'crawl', label: 'Pages per slice',
      description: 'Listing pages one crawl slice fetches.', type: 'int', default: '4', min: '1', max: '50',
      env: 'CRAWL_SLICE_PAGES', consumers: ['crawler'], apply: 'live', confirm: false, override: '4', version: 2,
      updated_by: 'prof_other', updated_at: '2026-11-30T08:58:00Z',
      // Mid-rollout: one crawler pod has refreshed, the other still runs the old value.
      effective: { crawler: { value: '4', reported_at: '2026-11-30T08:59:30Z', stale: false, instances: 2, disagree: true, values: ['2', '4'] } },
    },
  ];
}

type ClosedPark = { source_id: string; waiting_state: string; waiting_since: string; active: number; would_hide: number; parked_at: string };

function closedParks(): ClosedPark[] {
  return [
    { source_id: 'src_closed_board', waiting_state: 'opted_out', waiting_since: '2026-11-10T08:00:00Z', active: 140, would_hide: 132, parked_at: '2026-11-24T08:00:00Z' },
    { source_id: 'src_closed_busy', waiting_state: 'authorization_pending', waiting_since: '2026-11-12T08:00:00Z', active: 60, would_hide: 60, parked_at: '2026-11-26T08:00:00Z' },
    { source_id: 'src_closed_huge', waiting_state: 'terms_withdrawn', waiting_since: '2026-11-01T08:00:00Z', active: 15000, would_hide: 14200, parked_at: '2026-11-15T08:00:00Z' },
  ];
}

export const DRY_RUN_REPORT = {
  mode: 'recipe', verdict: 'ok',
  pages: [{ index: 0, status: 200, items: 12 }, { index: 1, status: 200, items: 9 }],
  found: 21, accepted: 18, rejected: 3, reject_reasons: { missing_apply_url: 2, expired: 1 },
  completeness: { title: 1, employer: 0.94, apply_url: 1, country: 0.5, location: 0.72, posted_at: 0.33, deadline: 0.1, description: 1 },
  samples: [
    { kind: 'job', title: 'Field Officer, Nakuru', issuing_entity: 'Example Org', country: 'KE', location: 'Nakuru', remote: false,
      posted_at: '2026-11-20', apply_url: 'https://careers.example.org/jobs/1', description: 'Support farmer groups across the county.' },
    { kind: 'job', title: 'Data Analyst', issuing_entity: 'Example Org', country: 'KE', location: 'Nairobi', remote: true,
      apply_url: 'https://careers.example.org/jobs/2', description: 'Own reporting for the programme.' },
  ],
};

function opportunities() {
  const base = { kind: 'job', country: 'KE', remote: false, status: 'active', first_seen_at: '2026-11-30T08:00:00Z',
    last_seen_at: '2026-11-30T08:00:00Z', updated_at: '2026-11-30T08:00:00Z' };
  return [
    { ...base, canonical_id: 'post-1', slug: 'house-help-kisumu-66666666', source_id: 'stawi-hire', title: 'House help', issuing_entity: '',
      city: 'Kisumu', apply_url: 'https://stawicv.com/jobs/house-help-kisumu-66666666/#contact', hidden: true,
      hidden_reason: 'held: new poster review', is_post: true,
      attributes: { apply_channel: 'stawi_post', poster: 'household', contact_method: 'both' } },
    { ...base, canonical_id: 'job-1', slug: 'data-analyst-at-safaricom-11223344', source_id: 'src_brighter', title: 'Data Analyst',
      issuing_entity: 'Safaricom', apply_url: 'https://www.brightermonday.co.ke/listings/x', hidden: false, is_post: false, attributes: {} },
  ] as Array<Record<string, unknown> & { slug: string; hidden: boolean; hidden_reason?: string; source_id: string }>;
}

export type AdminCall = { method: string; path: string; query: URLSearchParams; body: unknown; headers: Record<string, string> };

export type AdminMock = {
  /** Every non-GET admin call, in order (path relative to the api: /admin/...). */
  calls: AdminCall[];
  /**
   * Admin calls made against the bare api root (api.stawi.org/admin/*), which
   * the gateway does not route: any entry here is a wrong base URL.
   */
  stray: string[];
  /** Server-side bounds that differ from what the page loaded (a bound tightened by a deploy). */
  serverMax: Record<string, number>;
  /** Simulates another operator's write: bumps the stored version and value. */
  changeElsewhere: (key: string, value: string) => void;
};

/**
 * Admin API: the gateway routes api.stawi.org/opportunities/admin/* to the
 * api's /admin/*, so that is the only prefix served here. The ops overview plus a small stateful
 * crawl-control backend (settings with versions and confirm gates, an audit
 * log, and one source's create → verify → approve lifecycle). Anything else
 * answers an empty object.
 */
export async function mockAdminApi(page: Page): Promise<AdminMock> {
  const state = {
    settings: settings(),
    audit: [] as Array<Record<string, unknown>>,
    sources: new Map<string, Record<string, unknown>>(),
    closedParks: closedParks(),
    opportunities: opportunities(),
    optOuts: [] as Array<Record<string, unknown>>,
  };
  const mock: AdminMock = {
    calls: [],
    stray: [],
    serverMax: {},
    changeElsewhere: (key, value) => {
      const s = state.settings.find((x) => x.key === key)!;
      s.override = value;
      s.version += 1;
      s.updated_by = 'prof_other';
      s.updated_at = '2026-11-30T08:59:00Z';
    },
  };
  let seq = 0;
  const audit = (action: string, type: string, id: string, before: unknown, after: unknown, reason = '') => {
    seq++;
    state.audit.unshift({
      id: `aud${seq}`, created_at: new Date(Date.UTC(2026, 10, 30, 9, 0, seq)).toISOString(), actor_id: 'prof_e2e_recruiter',
      action, resource_type: type, resource_id: id, before, after, reason,
    });
  };

  // The bare root is not routed by the gateway: record and refuse.
  await page.route(`${API}/admin/**`, async (r: Route) => {
    mock.stray.push(`${r.request().method()} ${new URL(r.request().url()).pathname}`);
    return r.fulfill({ status: 404, headers: { 'access-control-allow-origin': '*' }, json: { error: 'not routed' } });
  });

  await page.route(`${API}/opportunities/admin/**`, async (r: Route) => {
    const headers = {
      'access-control-allow-origin': '*',
      // No custom headers: an audit reason travels in the body or the query.
      'access-control-allow-headers': 'Authorization, Content-Type',
      'access-control-allow-methods': 'GET, POST, PUT, PATCH, DELETE, OPTIONS',
    };
    const req = r.request();
    const method = req.method();
    if (method === 'OPTIONS') return r.fulfill({ status: 204, headers });
    const url = new URL(req.url());
    // Strip the gateway prefix: assertions name the api's own /admin/* path.
    const path = url.pathname.replace(/^\/opportunities(?=\/admin\/)/, '');
    const body = req.postData() ? JSON.parse(req.postData()!) : undefined;
    const json = (status: number, j: unknown) => r.fulfill({ status, headers, json: j });
    const err = (status: number, code: string, message: string) => json(status, { error: { code, message } });
    if (method !== 'GET') mock.calls.push({ method, path, query: url.searchParams, body, headers: req.headers() });

    if (path === '/admin/ops/overview') return json(200, OVERVIEW);

    // ── Crawl opt-out list ──
    if (path === '/admin/opt-outs' && method === 'GET') return json(200, { items: state.optOuts, kinds: ['domain', 'brand', 'url_prefix'] });
    if (path === '/admin/opt-outs' && method === 'POST') {
      const reason = String(body?.reason ?? '').trim();
      if (!reason) return err(400, 'invalid_opt_out', 'optout: a reason is required (who asked, and how)');
      const entry = {
        id: `oo${state.optOuts.length + 1}`, kind: body.kind, value: String(body.value).trim().toLowerCase(), reason,
        requested_at: `${body.requested_at ?? '2026-12-09'}T00:00:00Z`, added_by: 'prof_e2e_recruiter', created_at: '2026-12-09T09:00:00Z',
      };
      state.optOuts.push(entry);
      audit('opt_out.add', 'opt_out', entry.id, null, entry, reason);
      return json(201, { entry, stopped_sources: ['src_jobberman_ng'] });
    }
    const oo = /^\/admin\/opt-outs\/([^/]+)$/.exec(path);
    if (oo && method === 'DELETE') {
      const i = state.optOuts.findIndex((o) => o.id === oo[1]);
      if (i < 0) return err(404, 'not_found', 'optout: entry not found');
      const [gone] = state.optOuts.splice(i, 1);
      audit('opt_out.remove', 'opt_out', oo[1], gone, null, url.searchParams.get('reason') ?? '');
      return json(200, { ok: true, id: oo[1] });
    }

    // ── Settings ──
    if (path === '/admin/settings' && method === 'GET') return json(200, { settings: state.settings, refresh_interval: '30s' });
    const sm = /^\/admin\/settings\/([^/]+)$/.exec(path);
    if (sm) {
      const key = decodeURIComponent(sm[1]);
      const s = state.settings.find((x) => x.key === key);
      if (!s) return err(404, 'unknown_setting', `unknown setting ${key}`);
      const expected = method === 'PUT' ? body.expected_version : Number(url.searchParams.get('expected_version'));
      const confirmed = method === 'PUT' ? !!body.confirm : url.searchParams.get('confirm') === 'true';
      const reason = method === 'PUT' ? body.reason ?? '' : url.searchParams.get('reason') ?? '';
      // A reset of any safety knob always asks: the env fallback is invisible to the api.
      if (method === 'DELETE' && (s.confirm || s.confirm_when) && !confirmed) {
        return err(428, 'confirm_required', `resetting ${s.label} applies the deploy env value, which the api cannot see; resend with confirm=true`);
      }
      if (method === 'PUT') {
        const v = String(body.value).trim();
        if (s.type === 'int' && mock.serverMax[key] !== undefined && Number(v) > mock.serverMax[key]) {
          return err(400, 'invalid_value', `${key}: ${v} is above the maximum ${mock.serverMax[key]}`);
        }
      }
      if (s.confirm && !confirmed) return err(428, 'confirm_required', 'this switch can hide or expose listings in bulk; resend with confirm=true');
      // The server, not the page, decides when loosening a breaker needs confirming.
      if (method === 'PUT' && s.confirm_when && !confirmed) {
        const v = Number(body.value);
        const d = Number(s.default);
        const loosens =
          (s.confirm_when === 'above the default' && v > d) ||
          (s.confirm_when === 'below the default' && v < d) ||
          (s.confirm_when === '0 (no limit)' && v === 0);
        if (loosens) return err(428, 'confirm_required', `this value loosens ${s.label} beyond its default (${s.default}); resend with confirm=true`);
      }
      if (expected !== s.version) return err(409, 'version_conflict', 'crawlsettings: setting changed since it was read; reload and retry');
      const before = s.override === null ? null : { value: s.override, version: s.version };
      if (method === 'PUT') {
        s.override = String(body.value).trim();
        s.version += 1;
        s.updated_by = 'prof_e2e_recruiter';
        s.updated_at = '2026-11-30T09:00:00Z';
        audit('setting.update', 'setting', key, before, { value: s.override, version: s.version }, reason);
        return json(200, { id: 'row1', key, value: s.override, version: s.version, updated_by: s.updated_by, updated_at: s.updated_at });
      }
      if (method === 'DELETE') {
        s.override = null;
        s.version = 0;
        delete s.updated_by;
        delete s.updated_at;
        audit('setting.reset', 'setting', key, before, null, reason);
        return json(200, { ok: true, key });
      }
    }

    // ── Operations ──
    if (path === '/admin/ops/how-to-apply') return json(200, { backlog: { pending: 120, stale: 4, legacy: 30 }, total: 154, given_up: 7 });
    if (path === '/admin/ops/how-to-apply/retry-given-up') return json(200, { ok: true, requeued: Math.min(7, body.limit) });
    if (path === '/admin/ops/catalog-commands') {
      return json(200, { commands: [{ id: 'cmd1', kind: 'reconcile_source', source_id: 'src_brighter', status: 'dead', outcome: '', reason: '',
        run_id: 'run9', jobs_emitted: 3, force: false, attempt: 1, last_error: 'breaker: would hide 412 of 600 (69%)', cutoff_at: null,
        created_at: '2026-11-29T06:00:00Z', processed_at: null }] });
    }
    if (/^\/admin\/ops\/catalog-commands\/[^/]+\/release$/.test(path)) {
      if (!body?.confirm) return err(428, 'confirm_required', 'resend with confirm=true');
      return json(200, { ok: true, command: { id: 'cmd1', status: 'pending' } });
    }
    if (path === '/admin/ops/expiry/preview') {
      return json(200, { mode: 'dry_run', policy: { Mode: 'dry_run', MinAge: 604800000000000, MissedRuns: 2, MaxAge: 2592000000000000, MaxFraction: 0.3, MaxRows: 500, MinRows: 5, MaxTotal: 1000 },
        sources: [{ source_id: 'src_old_board', stale_before: '2026-11-23T09:00:00Z', active: 300, would_expire: 220, parked: true, skipped: false }] });
    }
    // Closed-source parks: src_closed_board releases, src_closed_busy is mid-sweep,
    // src_closed_huge has more stale listings than one release may hide.
    if (path === '/admin/ops/expiry/closed' && method === 'GET') {
      return json(200, { parks: state.closedParks });
    }
    const cm = /^\/admin\/ops\/expiry\/closed\/([^/]+)\/release$/.exec(path);
    if (cm && method === 'POST') {
      const id = decodeURIComponent(cm[1]);
      if (!body?.confirm) return err(428, 'confirm_required', 'releasing a closed source takes down its listings; resend with confirm=true');
      const park = state.closedParks.find((p) => p.source_id === id);
      if (!park) return err(409, 'not_parked', 'this source is not parked (it may have been released already)');
      if (id === 'src_closed_busy') return err(409, 'release_busy', 'an expiry sweep is running on this source right now; nothing was released, retry in a minute');
      if (id === 'src_closed_huge') return err(409, 'release_too_large', 'this source has more stale listings than one release may hide (10000); nothing was released');
      state.closedParks = state.closedParks.filter((p) => p.source_id !== id);
      audit('expiry.release_closed', 'source', id, null, { expired: park.would_hide }, body.reason ?? '');
      return json(200, { ok: true, result: { source_id: id, stale_before: '2026-11-20T09:00:00Z', active: park.active, would_expire: park.would_hide,
        expired: park.would_hide, parked: false, skipped: false, deferred: false, closed: false } });
    }
    if (path === '/admin/ops/refanout') {
      const dry = url.searchParams.get('dry_run') === 'true';
      if (!dry && url.searchParams.get('confirm') !== 'true') return err(428, 'confirm_required', 'run with dry_run=true first; applying needs confirm=true');
      return json(200, dry
        ? { ok: true, dry_run: true, scanned: 50, published: 0, retire: true, evaluated: 120, would_retire: 17, next_after_id: 'opp_50', done: false }
        : { ok: true, dry_run: false, scanned: 50, published: 0, retire: true, evaluated: 120, retired: 17, next_after_id: 'opp_50', done: false });
    }

    // ── Opportunities (Jobs page): a held free post and a crawled job ──
    if (path === '/admin/opportunities' && method === 'GET') {
      let rows = state.opportunities;
      const hidden = url.searchParams.get('hidden');
      if (hidden) rows = rows.filter((o) => o.hidden === (hidden === 'true'));
      if (url.searchParams.get('held') === 'true') rows = rows.filter((o) => o.hidden && String(o.hidden_reason).startsWith('held:'));
      const src = url.searchParams.get('source_id');
      if (src) rows = rows.filter((o) => o.source_id === src);
      return json(200, { opportunities: rows, total: rows.length, limit: 25, offset: 0 });
    }
    const om = /^\/admin\/opportunities\/([^/]+)(\/unhide)?$/.exec(path);
    if (om) {
      const o = state.opportunities.find((x) => x.slug === decodeURIComponent(om[1]));
      if (!o) return err(404, 'not_found', 'opportunity not found');
      if (method === 'GET') return json(200, o);
      if (method === 'POST' && om[2]) {
        o.hidden = false;
        o.hidden_reason = '';
        return json(200, { ok: true, slug: o.slug, hidden: false });
      }
      if (method === 'DELETE') {
        o.hidden = true;
        o.hidden_reason = url.searchParams.get('reason') ?? 'operator_removed';
        return json(200, { ok: true, slug: o.slug, hidden: true });
      }
    }

    // ── Audit ──
    if (path === '/admin/audit') {
      let entries = state.audit;
      for (const k of ['resource_type', 'resource_id', 'action'] as const) {
        const v = url.searchParams.get(k);
        if (v) entries = entries.filter((e) => e[k] === v);
      }
      return json(200, { entries, next_before: '' });
    }

    // ── Sources ──
    if (path === '/admin/sources/dry-run' && method === 'POST') {
      if (!body?.base_url || !body?.type) return err(400, 'missing_field', 'type and base_url are required');
      return json(200, DRY_RUN_REPORT);
    }
    if (path === '/admin/sources/health') return json(200, { health: {}, listings_available: true });
    if (path === '/admin/sources' && method === 'POST') {
      const id = 'src_e2e_new';
      const src = { id, type: body.type, base_url: body.base_url, name: body.name ?? '', country: body.country ?? '', language: body.language ?? 'en',
        kinds: body.kinds ?? ['job'], crawl_interval_sec: body.crawl_interval_sec, priority: body.priority, listing_path: body.listing_path ?? '',
        status: 'pending', health_score: 1, auto_approve: !!body.auto_approve };
      state.sources.set(id, src);
      audit('source.create', 'source', id, null, { status: 'pending', base_url: body.base_url });
      return json(201, src);
    }
    if (path === '/admin/sources' && method === 'GET') {
      const all = [...state.sources.values()];
      return json(200, { sources: all, total: all.length, limit: 25, offset: 0 });
    }
    const lm = /^\/admin\/sources\/([^/]+)(?:\/([^/]+))?$/.exec(path);
    if (lm && state.sources.has(lm[1])) {
      const src = state.sources.get(lm[1])!;
      const action = lm[2];
      if (!action && method === 'GET') return json(200, src);
      if (action === 'verify' && method === 'POST') {
        src.status = 'verified';
        return json(200, { overall_pass: true, reachable: true, opt_out_clear: true, sample_extracted: true });
      }
      if (action === 'approve' && method === 'POST') {
        if (src.status !== 'verified') return err(409, 'invalid_transition', `source must be in "verified" to approve (current: "${src.status}")`);
        audit('source.approve', 'source', lm[1], { status: 'verified' }, { status: 'active' }, body?.reason ?? '');
        src.status = 'active';
        return json(200, { ok: true, id: lm[1], status: 'active' });
      }
      if (action === 'stop' && method === 'POST') {
        audit('source.stop', 'source', lm[1], { status: src.status }, { status: 'disabled' }, body?.reason ?? '');
        src.status = 'disabled';
        return json(200, { ok: true, id: lm[1], status: 'disabled' });
      }
      if (!action && method === 'PUT') {
        const { reason = '', ...patch } = body ?? {};
        Object.assign(src, patch);
        audit('source.update', 'source', lm[1], null, patch, reason);
        return json(200, src);
      }
      if (!action && method === 'DELETE') {
        audit('source.delete', 'source', lm[1], { status: src.status }, null, url.searchParams.get('reason') ?? '');
        state.sources.delete(lm[1]);
        return json(200, { ok: true, id: lm[1], hard: false });
      }
      if (action === 'dry-run' && method === 'POST') return json(200, DRY_RUN_REPORT);
      if (action === 'recipe' && method === 'GET') return json(200, { source_id: lm[1], has_recipe: false, recipe: null });
    }
    return json(200, {});
  });
  return mock;
}
