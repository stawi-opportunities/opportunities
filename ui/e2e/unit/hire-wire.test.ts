// Hire (ui/ats) against the real ATS wire format. fixtures/hire-recorded.json
// is recorded from the Go server (apps/ats/tests/wire_record_test.go with
// HIRE_RECORD_OUT=...), so these tests break if either side drifts.
import { describe, expect, it } from 'vitest';
import recorded from '../fixtures/hire-recorded.json' with { type: 'json' };
import { hireBackend, toWire } from '../support/hire';
import {
  toApplication,
  toAvailability,
  toDashboard,
  toInterview,
  toJob,
  toSlot,
  toInvite,
  toMember,
  toWorkspace,
  toCompanyProfile,
  type WireCompanyProfile,
  type WireApplication,
  type WireAvailability,
  type WireDashboard,
  type WireInterview,
  type WireJob,
  type WireSlot,
} from '../../ats/src/wire';
import { RpcError, toRpcError } from '../../ats/src/api';
import { candidateName, errorText, serverReason } from '../../ats/src/format';

const R = recorded as unknown as Record<string, Record<string, unknown>>;

describe('mapping real responses', () => {
  it('jobs: camelCase fields land in the app shape', () => {
    const closed = toJob(R.CloseJob!.job as WireJob);
    expect(closed).toMatchObject({ status: 'closed', visibility: 'private', title: 'Wire Role', location: 'Nairobi' });
    // The listing id is the job id.
    expect(closed.opportunity_id).toBe(closed.id);
    expect(closed.employer_name).toBe('Acme Dairies');
    // Never published: opportunityId is a zero value and absent on the wire.
    expect(toJob(R.CreateJob!.job as WireJob).opportunity_id).toBeUndefined();
    expect(toJob(R.PublishJob!.job as WireJob).visibility).toBe('published');
  });

  it('applications and the candidate list carry ids and the job title', () => {
    const app = toApplication(R.CreateApplication!.application as WireApplication);
    expect(app.job_id).toBeTruthy();
    expect(app.profile_id).toBe('prof_jane_doe');
    const mine = (R.ListMyApplications!.applications as WireApplication[]).map(toApplication);
    expect(mine[0]!.job_title).toBe('Wire Role');
    expect(mine[0]!.employer_name).toBe('Acme Dairies');
    const applied = (R.ListApplications!.applications as WireApplication[]).map(toApplication).find((a) => a.source === 'apply_form')!;
    expect(applied.cover_note).toBe('Keen to join the dairy team.');
    expect(applied.consent_at).toBeTruthy();
    expect(candidateName(mine[0]!.profile_id)).toBeTruthy();
  });

  it('interviews, slots and the dashboard default what the wire leaves out', () => {
    const iv = toInterview(R.BookInterview!.interview as WireInterview);
    expect(iv).toMatchObject({ status: 'scheduled', duration_min: 30, panel: ['rec-1'] });
    expect(iv.slot_start).toBeTruthy();
    const slot = toSlot((R.ListInterviewSlots!.slots as WireSlot[])[0]);
    expect(slot.start && slot.end).toBeTruthy();
    const dash = toDashboard(R.GetDashboard!.dashboard as WireDashboard);
    // A fresh tenant: every count is zero, so none of them is on the wire.
    expect(R.GetDashboard!.dashboard).not.toHaveProperty('openJobs');
    expect(dash).toMatchObject({ open_jobs: 0, active_applications: 0, interviews_this_week: 0, upcoming_interviews: [] });
    expect(dash.needs_attention).toEqual(['Create an open job to start hiring']);
  });

  it('availability: Sunday (weekday 0) is absent on the wire and comes back as 0', () => {
    const a = toAvailability(R.GetMyAvailability!.availability as WireAvailability)!;
    expect(a.timezone).toBe('UTC');
    expect(a.rules.map((r) => r.weekday)).toEqual([0, 1, 2, 3, 4, 5, 6]);
    expect(toAvailability(undefined)).toBeNull();
  });
});

describe('the e2e mock speaks the recorded wire format', () => {
  /** Every key path in a JSON value, arrays collapsed to []. */
  function paths(v: unknown, at = ''): string[] {
    if (Array.isArray(v)) return v.flatMap((x) => paths(x, `${at}[]`));
    if (v && typeof v === 'object') {
      return Object.entries(v).flatMap(([k, x]) => [`${at}.${k}`, ...paths(x, `${at}.${k}`)]);
    }
    return [];
  }

  const job = { id: 'job_1', title: 'Accounts', description: 'Books', location: 'Nairobi', status: 'open', visibility: 'private' };
  const app = { id: 'app_1', job_id: 'job_1', profile_id: 'prof_jane_doe', stage: 'applied', source: 'manual', status: 'active', summary: 'Good' };

  it.each([
    ['ListJobs', {}],
    ['CreateJob', { title: 'New', description: 'D', location: 'Kisumu' }],
    ['PublishJob', { id: 'job_1' }],
    ['UnpublishJob', { id: 'job_1' }],
    ['CloseJob', { id: 'job_1' }],
    ['ListApplications', { job_id: 'job_1' }],
    ['AdvanceApplication', { id: 'app_1', to_stage: 'screen' }],
    ['ListMyWorkspaces', {}],
    ['ListMembers', {}],
    ['InviteMember', { email: 'x@y.co', role: 'recruiter' }],
    ['ListInvites', {}],
  ])('%s: every key the mock sends is one the server sends', (method, body) => {
    const mock = hireBackend({ jobs: [{ ...job }], apps: [{ ...app }] });
    const ours = new Set(paths(mock.respond(method, body)));
    const real = new Set(paths(R[method]));
    expect([...ours].filter((p) => !real.has(p))).toEqual([]);
  });

  it('toWire camelCases keys and drops zero values', () => {
    expect(toWire({ job_id: 'x', score: 0, panel: [], ok: false, n: 2, nested: [{ slot_start: 'a', blank: '' }] })).toEqual({
      jobId: 'x',
      n: 2,
      nested: [{ slotStart: 'a' }],
    });
  });
});

// Company workspaces (ats.v1 Workspace, Member, Invite).
describe('workspace mappers', () => {
  it('map the protojson shape and default what the wire leaves out', () => {
    expect(toWorkspace({ id: 'ws_1', name: 'Acme', partitionId: 'p1', role: 'recruiter', createdAt: 't' })).toEqual({
      id: 'ws_1',
      name: 'Acme',
      partition_id: 'p1',
      role: 'recruiter',
      kind: 'company',
      created_at: 't',
    });
    // A poster's workspace for free job posts; anything else (or nothing, as
    // from an older server) is a company workspace.
    expect(toWorkspace({ id: 'ws_p', name: 'My job posts', kind: 'personal' }).kind).toBe('personal');
    expect(toWorkspace({ id: 'ws_x', kind: 'other' }).kind).toBe('company');
    // An unknown role is the least-privileged one, never owner.
    expect(toWorkspace({ id: 'ws_2', role: 'admin' }).role).toBe('interviewer');
    expect(toWorkspace(undefined)).toMatchObject({ id: '', name: '', role: 'interviewer' });
    expect(toMember({ profileId: 'prof_a', role: 'owner' })).toMatchObject({ profile_id: 'prof_a', role: 'owner' });
    expect(toInvite({ id: 'inv_1', email: 'a@b.co', role: 'recruiter', status: 'accepted', acceptedBy: 'prof_b' })).toMatchObject({
      status: 'accepted',
      accepted_by: 'prof_b',
    });
    expect(toInvite({ id: 'inv_2', status: 'weird' }).status).toBe('pending');
  });

  it('the mock answers workspace calls in protojson that the mappers read', () => {
    const mock = hireBackend();
    // respond() acts as the seeded owner in the first workspace.
    const members = mock.respond('ListMembers', {}) as { members: object[] };
    expect(members.members.map(toMember)).toEqual([{ profile_id: 'prof_e2e_recruiter', role: 'owner', created_at: undefined }]);
    const inv = mock.respond('InviteMember', { email: 'x@y.co', role: 'recruiter' }) as { invite: object; inviteUrl: string };
    expect(toInvite(inv.invite)).toMatchObject({ email: 'x@y.co', role: 'recruiter', status: 'pending' });
    expect(inv.inviteUrl).toMatch(/\/ats\/invite\?token=tok_/);
  });
});

describe('errors use the Connect code', () => {
  const api400 = (body: unknown) => new Error(`API 400: ${JSON.stringify(body)}`);

  it('reads the code and message from the recorded error bodies', () => {
    const bad = toRpcError(new Error(`API 400: ${JSON.stringify(R['CreateJob:error'])}`));
    expect(bad).toBeInstanceOf(RpcError);
    expect(bad.code).toBe('invalid_argument');
    expect(toRpcError(new Error(`API 404: ${JSON.stringify(R['CloseJob:error'])}`)).code).toBe('not_found');
  });

  it('falls back to the HTTP status when the body is not Connect JSON', () => {
    expect(toRpcError(new Error('API 401: <html>')).code).toBe('unauthenticated');
    expect(toRpcError(new Error('API 503: ')).code).toBe('unavailable');
    expect(toRpcError(new Error('API 500: oops')).code).toBe('internal');
  });

  it('transport failures are "unavailable", expired sessions "unauthenticated"', () => {
    expect(toRpcError(new TypeError('Failed to fetch')).code).toBe('unavailable');
    expect(toRpcError(Object.assign(new Error('x'), { code: 'OFFLINE' })).code).toBe('unavailable');
    expect(toRpcError(Object.assign(new Error('x'), { code: 'TOKEN_EXPIRED' })).code).toBe('unauthenticated');
  });

  it('shows the server reason for validation errors, never internal detail', () => {
    expect(errorText(api400({ code: 'invalid_argument', message: 'ats: invalid: title required' }))).toBe('Title required.');
    expect(errorText(api400({ code: 'invalid_argument', message: 'ats: invalid: closed job' }))).toBe('Closed job.');
    expect(errorText(new Error('API 500: {"code":"internal","message":"pq: relation \\"x\\" does not exist"}'))).toBe(
      'Something went wrong. Try again in a moment.'
    );
    expect(errorText(new Error('API 403: {"code":"permission_denied","message":"ats: forbidden"}'))).toMatch(/do not have access/);
    expect(errorText(new Error('API 401: {"code":"unauthenticated","message":"jwt expired"}'))).toMatch(/Sign in again/);
    expect(errorText(new TypeError('Failed to fetch'))).toMatch(/could not reach Hire/);
    // The old regex matched "401" anywhere: a validation message mentioning it is not a sign-out.
    expect(errorText(api400({ code: 'invalid_argument', message: 'ats: invalid: room 401 is taken' }))).toBe('Room 401 is taken.');
  });

  it('serverReason strips only the error-class prefixes', () => {
    expect(serverReason('ats: invalid: job_id and profile_id required')).toBe('Job_id and profile_id required.');
    expect(serverReason('ats: invalid')).toBe('');
  });
});

describe('candidateName', () => {
  it('never crashes on a missing id', () => {
    expect(candidateName(undefined)).toBe('Candidate');
    expect(candidateName('')).toBe('Candidate');
    expect(candidateName('prof_jane_doe')).toBe('Jane Doe');
  });
});

describe('Hire OIDC redirect', () => {
  const PROD = 'https://opportunities.stawi.org/ats/auth/callback/';
  it('uses the configured callback on its own host', async () => {
    const { oidcRedirectUri } = await import('../../ats/src/auth');
    expect(oidcRedirectUri(PROD, 'https://opportunities.stawi.org', '/ats/')).toBe(PROD);
  });
  it('stays on a preview or local host instead of bouncing to production', async () => {
    const { oidcRedirectUri } = await import('../../ats/src/auth');
    expect(oidcRedirectUri(PROD, 'https://abc.opportunities-dev.pages.dev', '/ats/')).toBe(
      'https://abc.opportunities-dev.pages.dev/ats/auth/callback/'
    );
    expect(oidcRedirectUri(undefined, 'http://127.0.0.1:8788', '/ats/')).toBe('http://127.0.0.1:8788/ats/auth/callback/');
    expect(oidcRedirectUri('not a url', 'http://127.0.0.1:8788', '/ats/')).toBe('http://127.0.0.1:8788/ats/auth/callback/');
  });
});


describe('company profile mapper', () => {
  it('maps the protojson shape and defaults missing fields', () => {
    const cp = toCompanyProfile({
      profileId: 'cp_1',
      name: 'Acme Dairies',
      logoUrl: 'https://cdn.acme.test/logo.png',
      description: 'A dairy co-operative.',
      website: 'https://acme.test',
      industry: 'Dairy',
      country: 'KE',
      city: 'Nakuru',
      verified: true,
      verificationStatus: 'verified',
      verifiedAt: '2027-01-02T09:00:00Z',
    } as WireCompanyProfile);
    expect(cp).toEqual({
      profile_id: 'cp_1',
      name: 'Acme Dairies',
      logo_url: 'https://cdn.acme.test/logo.png',
      description: 'A dairy co-operative.',
      website: 'https://acme.test',
      industry: 'Dairy',
      country: 'KE',
      city: 'Nakuru',
      verified: true,
      verification_status: 'verified',
      verified_at: '2027-01-02T09:00:00Z',
    });
    expect(toCompanyProfile(undefined)).toMatchObject({
      profile_id: '',
      name: '',
      logo_url: '',
      verified: false,
      verification_status: 'unverified',
    });
    // A verification flag without the matching status, or an unknown status,
    // never renders as verified.
    expect(toCompanyProfile({ verified: true, verificationStatus: 'revoked' })).toMatchObject({
      verified: false,
      verification_status: 'revoked',
    });
    expect(toCompanyProfile({ verified: true, verificationStatus: 'weird' })).toMatchObject({
      verified: false,
      verification_status: 'unverified',
    });
  });
});
