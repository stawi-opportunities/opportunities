import type { Page, Route } from '@playwright/test';
import { API } from './mock';

/** workspace_id: the workspace the job is in (left out: every workspace sees it). Never sent. */
type Job = { id: string; title: string; description: string; location: string; status: string; visibility: string; opportunity_id?: string; employer_name?: string; workspace_id?: string };
type Role = 'owner' | 'recruiter' | 'interviewer';
/** kind personal: a poster's workspace for free job posts (left out: company). */
type WS = { id: string; name: string; kind?: 'company' | 'personal'; members: { profile_id: string; role: Role }[] };
type CompanyProfile = { profile_id: string; name: string; logo_url: string; description: string; website: string; industry: string; country: string; city: string; verified?: boolean; verification_status?: string; verified_at?: string };
type Inv = { id: string; workspace_id: string; email: string; role: Role; status: string; token: string; accepted_by?: string };

/** The workspace every signed-in test starts in unless it seeds its own. */
export const DEFAULT_WORKSPACES: WS[] = [{ id: 'ws_1', name: 'Acme Ltd', members: [{ profile_id: 'prof_e2e_recruiter', role: 'owner' }] }];

/** Methods any signed-in person may call; every other one needs X-Workspace-Id. */
const SELF_SERVICE = new Set([
  'CreateWorkspace',
  'ListMyWorkspaces',
  'AcceptInvite',
  'ApplyToJob',
  'ListMyApplications',
  'ListMyInterviews',
  'ListMyInterviewSlots',
  'BookMyInterview',
]);

/** What each role may do (apps/ats proto role_bindings, coarsely). */
const MANAGE = new Set(['InviteMember', 'ListInvites', 'RevokeInvite', 'ChangeMemberRole', 'RemoveMember']);
const WRITE = new Set(['CreateJob', 'PublishJob', 'UnpublishJob', 'CloseJob', 'AdvanceApplication', 'HireApplication', 'UpdateCompanyProfile', 'UploadCompanyLogo']);
/** Refused in a personal workspace: posts are managed on the Post a job page (apps/ats). */
const POST_MANAGED = new Set(['CreateJob', 'UpdateJob', 'PublishJob', 'UnpublishJob', 'CloseJob']);

class RpcError extends Error {
  constructor(
    readonly code: string,
    readonly status: number,
    message: string
  ) {
    super(message);
  }
}

type App = { id: string; job_id: string; profile_id: string; stage: string; source: string; status: string; summary?: string; cover_note?: string; consent_at?: string; employer_name?: string };

/**
 * protojson as the real server writes it: lowerCamelCase keys, zero values
 * ("", 0, false, []) left out. fixtures/hire-recorded.json holds real
 * responses; unit/hire-wire.test.ts checks this mock against them.
 */
export function toWire(v: unknown): unknown {
  if (Array.isArray(v)) return v.map(toWire);
  if (v && typeof v === 'object') {
    const out: Record<string, unknown> = {};
    for (const [k, val] of Object.entries(v)) {
      if (val === undefined || val === null || val === '' || val === 0 || val === false) continue;
      if (Array.isArray(val) && val.length === 0) continue;
      out[k.replace(/_([a-z])/g, (_, c: string) => c.toUpperCase())] = toWire(val);
    }
    return out;
  }
  return v;
}

/**
 * Stateful in-memory ATS (ats.v1.AtsService over Connect JSON) for the
 * Hire e2e tests. State is kept with proto field names; every response goes
 * out through toWire. Mutations persist for the page's lifetime, so a test can
 * post a job and then find it in the list. `calls` records every method.
 */
export function hireBackend(
  seed: {
    jobs?: Job[];
    apps?: App[];
    /** Candidate side: the signed-in person's own applications (with job_title). */
    myApps?: (App & { job_title?: string })[];
    /** Interviews per application id; slots per interview id. */
    interviews?: Record<string, { id: string; status: string; slot_start?: string }[]>;
    slots?: Record<string, { start: string; end: string }[]>;
    /** Company workspaces; DEFAULT_WORKSPACES when left out. */
    workspaces?: WS[];
    /** Profiles without a verified email (they cannot create a workspace). */
    unverified?: string[];
    /** Each profile's verified email; a profile not listed may accept any invite. */
    emailOf?: Record<string, string>;
    /** ListMyInterviews fails (a candidate sees an error, not "none"). */
    failMyInterviews?: boolean;
    /** GetApplicantPortfolio answers by application id (proto field names). */
    portfolios?: Record<string, { photos?: object[]; work?: object[]; links?: object[] }>;
    /** GetApplicantPortfolio fails with this Connect code and HTTP status. */
    portfolioError?: { code: string; status: number };
    /** Company profile details per workspace id (name defaults to the workspace name). */
    companyProfiles?: Record<string, Partial<CompanyProfile>>;
  } = {}
) {
  const jobs: Job[] = [...(seed.jobs ?? [])];
  const apps: App[] = [...(seed.apps ?? [])];
  const workspaces: WS[] = structuredClone(seed.workspaces ?? DEFAULT_WORKSPACES);
  const companyProfiles: Record<string, CompanyProfile> = {};
  for (const w of workspaces) {
    companyProfiles[w.id] = {
      profile_id: `cp_${w.id}`,
      name: w.name,
      logo_url: '',
      description: '',
      website: '',
      industry: '',
      country: '',
      city: '',
      verified: false,
      verification_status: 'unverified',
      ...(seed.companyProfiles?.[w.id] ?? {}),
    };
  }
  const invites: Inv[] = [];
  const calls: { method: string; body: Record<string, unknown>; profile: string; workspace: string }[] = [];
  let n = 100;
  // The caller of the request being handled, and the workspace it acts in.
  let caller = '';
  let site = '';
  let ws: WS | undefined;

  // kind only for a personal workspace: the recorded wire (fixtures/hire-recorded.json) predates it.
  const wsOut = (w: WS) => ({
    id: w.id,
    name: w.name,
    partition_id: `part_${w.id}`,
    role: w.members.find((m) => m.profile_id === caller)?.role,
    ...(w.kind === 'personal' ? { kind: 'personal' } : {}),
  });
  const jobOut = ({ workspace_id: _ws, ...j }: Job) => j;
  const inWs = (j: Job) => !j.workspace_id || j.workspace_id === ws?.id;
  const invOut = (i: Inv) => ({ id: i.id, email: i.email, role: i.role, status: i.status, accepted_by: i.accepted_by });
  const storedLogoURL = () => `https://api.stawi.org/files/v1/public/media/service_file/logo-${n++}`;
  const companyFor = (id: string) => companyProfiles[id] ?? (companyProfiles[id] = {
    profile_id: `cp_${id}`, name: workspaces.find((w) => w.id === id)?.name ?? '', logo_url: '', description: '',
    website: '', industry: '', country: '', city: '', verified: false, verification_status: 'unverified',
  });

  const listMine = (b: Record<string, unknown>) => ({ interviews: ownApp(String(b.application_id)) ? (seed.interviews?.[String(b.application_id)] ?? []) : [] });

  const handlers: Record<string, (b: Record<string, unknown>) => unknown> = {
    ListMyWorkspaces: () => ({ workspaces: workspaces.filter((w) => w.members.some((m) => m.profile_id === caller)).map(wsOut) }),
    CreateWorkspace: (b) => {
      if (seed.unverified?.includes(caller)) throw new RpcError('permission_denied', 403, 'verify your email address before creating a company workspace');
      const name = String(b.name ?? '').trim();
      if (name.length < 2) throw new RpcError('invalid_argument', 400, 'name must be 2-100 characters');
      const w: WS = { id: `ws_${n++}`, name, members: [{ profile_id: caller, role: 'owner' }] };
      workspaces.push(w);
      companyProfiles[w.id] = { profile_id: `cp_${w.id}`, name, logo_url: '', description: '', website: '', industry: '', country: '', city: '', verified: false, verification_status: 'unverified' };
      return { workspace: wsOut(w), created: true };
    },
    AcceptInvite: (b) => {
      const inv = invites.find((i) => i.token === b.token && i.status === 'pending');
      if (!inv) throw new RpcError('not_found', 404, 'invite not found');
      // As apps/ats: only the invited address (a verified email of the caller).
      const mine = seed.emailOf?.[caller];
      if (mine !== undefined && mine.toLowerCase() !== inv.email.toLowerCase()) {
        throw new RpcError('permission_denied', 403, 'ats: forbidden: sign in with the email the invite was sent to, then open the link again');
      }
      const w = workspaces.find((x) => x.id === inv.workspace_id)!;
      inv.status = 'accepted';
      inv.accepted_by = caller;
      if (!w.members.some((m) => m.profile_id === caller)) w.members.push({ profile_id: caller, role: inv.role });
      return { workspace: wsOut(w) };
    },
    ListMembers: () => ({ members: ws!.members }),
    InviteMember: (b) => {
      const inv: Inv = {
        id: `inv_${n++}`,
        workspace_id: ws!.id,
        email: String(b.email),
        role: (b.role as Role) ?? 'recruiter',
        status: 'pending',
        token: `tok_${n++}`,
      };
      invites.push(inv);
      return { invite: invOut(inv), invite_url: `${site}/ats/invite?token=${inv.token}` };
    },
    ListInvites: () => ({ invites: invites.filter((i) => i.workspace_id === ws!.id).map(invOut) }),
    RevokeInvite: (b) => {
      const inv = invites.find((i) => i.id === b.id && i.workspace_id === ws!.id);
      if (!inv) throw new RpcError('not_found', 404, 'invite not found');
      inv.status = 'revoked';
      return {};
    },
    ChangeMemberRole: (b) => {
      const m = ws!.members.find((x) => x.profile_id === b.profile_id);
      if (!m) throw new RpcError('not_found', 404, 'member not found');
      m.role = b.role as Role;
      return { member: m };
    },
    RemoveMember: (b) => {
      ws!.members = ws!.members.filter((x) => x.profile_id !== b.profile_id);
      return {};
    },
    GetCompanyProfile: () => {
      if (ws!.kind === 'personal') throw new RpcError('failed_precondition', 412, 'ats: company profiles are for company workspaces');
      return { company: companyFor(ws!.id) };
    },
    UpdateCompanyProfile: (b) => {
      if (ws!.kind === 'personal') throw new RpcError('failed_precondition', 412, 'ats: company profiles are for company workspaces');
      const name = String(b.name ?? '').trim();
      if (name.length < 2) throw new RpcError('invalid_argument', 400, 'ats: invalid: company name must be 2-100 characters');
      const logo = String(b.logo_url ?? '').trim();
      if (logo && !/^https:\/\//.test(logo)) throw new RpcError('invalid_argument', 400, 'ats: invalid: logo must be an https URL');
      const cp = companyFor(ws!.id);
      const stored = logo && !logo.startsWith('https://api.stawi.org/files/v1/public/media/') ? storedLogoURL() : logo;
      Object.assign(cp, {
        name,
        logo_url: stored,
        description: String(b.description ?? '').trim(),
        website: String(b.website ?? '').trim(),
        industry: String(b.industry ?? '').trim(),
        country: String(b.country ?? '').trim().toUpperCase(),
        city: String(b.city ?? '').trim(),
      });
      ws!.name = name;
      for (const j of jobs) if (inWs(j)) j.employer_name = name;
      return { company: cp };
    },
    UploadCompanyLogo: (b) => {
      if (ws!.kind === 'personal') throw new RpcError('failed_precondition', 412, 'ats: company profiles are for company workspaces');
      if (!String(b.data ?? '')) throw new RpcError('invalid_argument', 400, 'ats: invalid: logo file is empty');
      const cp = companyFor(ws!.id);
      cp.logo_url = storedLogoURL();
      return { company: cp };
    },
    GetDashboard: () => ({
      dashboard: {
        open_jobs: jobs.filter((j) => inWs(j) && j.status !== 'closed').length,
        active_applications: apps.filter((a) => a.status === 'active').length,
        interviews_this_week: 0,
        upcoming_interviews: [],
        needs_attention: [],
      },
    }),
    ListJobs: () => ({ jobs: jobs.filter(inWs).map(jobOut) }),
    CreateJob: (b) => {
      const job = {
        id: `job_${n++}`,
        title: String(b.title),
        description: String(b.description ?? ''),
        location: String(b.location ?? ''),
        employer_name: ws!.kind === 'personal' ? String(b.employer_name ?? '') : companyFor(ws!.id).name,
        status: 'open',
        visibility: 'private',
      };
      jobs.unshift(job);
      return { job };
    },
    PublishJob: (b) => {
      const j = jobs.find((x) => x.id === b.id)!;
      // The listing id is the job id (apps/ats #262).
      return { job: jobOut(Object.assign(j, { visibility: 'published', opportunity_id: j.id, status: j.status === 'draft' ? 'open' : j.status })) };
    },
    UnpublishJob: (b) => ({ job: jobOut(Object.assign(jobs.find((j) => j.id === b.id)!, { visibility: 'private' })) }),
    // Closing also takes the job off the board (apps/ats CloseJob).
    CloseJob: (b) => ({ job: jobOut(Object.assign(jobs.find((j) => j.id === b.id)!, { status: 'closed', visibility: 'private' })) }),
    ListApplications: (b) => ({ applications: apps.filter((a) => a.job_id === b.job_id) }),
    ListTalent: () => ({ talent: [] }),
    AdvanceApplication: (b) => {
      const a = apps.find((x) => x.id === b.id)!;
      a.stage = String(b.to_stage);
      if (a.stage === 'rejected') a.status = 'rejected';
      return { application: a };
    },
    HireApplication: (b) => ({ application: Object.assign(apps.find((x) => x.id === b.id)!, { stage: 'hired' }) }),
    ListMyApplications: () => ({ applications: seed.myApps ?? [] }),
    // As apps/ats: the application in this workspace, with consent, then matching.
    GetApplicantPortfolio: (b) => {
      if (seed.portfolioError) throw new RpcError(seed.portfolioError.code, seed.portfolioError.status, 'portfolio unavailable');
      const a = apps.find((x) => x.id === b.application_id);
      if (!a) throw new RpcError('not_found', 404, 'application not found');
      if (!a.consent_at) throw new RpcError('failed_precondition', 400, 'the candidate has not shared their profile');
      return seed.portfolios?.[a.id] ?? { photos: [], work: [], links: [] };
    },
    ListInterviews: (b) => ({ interviews: seed.interviews?.[String(b.application_id)] ?? [] }),
    ListInterviewSlots: (b) => ({ slots: seed.slots?.[String(b.interview_id)] ?? [] }),
    // Candidate side: only the caller's own application (as apps/ats).
    ListMyInterviews: (b) => {
      if (seed.failMyInterviews) throw new RpcError('unavailable', 503, 'calendar down');
      return listMine(b);
    },
    ListMyInterviewSlots: (b) => {
      ownInterview(String(b.application_id), String(b.interview_id));
      return { slots: seed.slots?.[String(b.interview_id)] ?? [] };
    },
    BookMyInterview: (b) => {
      const iv = ownInterview(String(b.application_id), String(b.interview_id));
      Object.assign(iv, { status: 'scheduled', slot_start: String(b.start) });
      return { interview: iv };
    },
  };

  async function install(page: Page) {
    await page.route(`${API}/ats/**`, async (r: Route) => {
      const req = r.request();
      if (req.method() === 'OPTIONS') return r.fulfill({ status: 204, headers: cors() });
      const method = new URL(req.url()).pathname.split('/').pop()!;
      const body = (req.postDataJSON() ?? {}) as Record<string, unknown>;
      const headers = await req.allHeaders();
      caller = subject(headers['authorization']);
      site = headers['origin'] ?? new URL(page.url()).origin;
      const wsId = headers['x-workspace-id'] ?? '';
      calls.push({ method, body, profile: caller, workspace: wsId });
      const h = handlers[method];
      if (!h) return r.fulfill({ status: 501, headers: cors(), json: { code: 'unimplemented', message: `${method} is not mocked` } });
      try {
        ws = SELF_SERVICE.has(method) ? undefined : authorize(method, wsId);
        return r.fulfill({ status: 200, headers: cors(), json: toWire(h(body)) });
      } catch (e) {
        if (!(e instanceof RpcError)) throw e;
        return r.fulfill({ status: e.status, headers: cors(), json: { code: e.code, message: e.message } });
      }
    });
  }

  function ownApp(applicationId: string): boolean {
    if (!(seed.myApps ?? []).some((a) => a.id === applicationId)) throw new RpcError('not_found', 404, 'application not found');
    return true;
  }
  function ownInterview(applicationId: string, interviewId: string) {
    ownApp(applicationId);
    const iv = (seed.interviews?.[applicationId] ?? []).find((x) => x.id === interviewId);
    if (!iv) throw new RpcError('not_found', 404, 'interview not found');
    return iv;
  }

  /** As apps/ats WorkspaceInterceptor: name a workspace, be a member, hold the role. */
  function authorize(method: string, wsId: string): WS {
    if (!wsId) throw new RpcError('invalid_argument', 400, 'X-Workspace-Id is required');
    const w = workspaces.find((x) => x.id === wsId);
    const role = w?.members.find((m) => m.profile_id === caller)?.role;
    if (!w || !role) throw new RpcError('permission_denied', 403, 'not a member of this workspace');
    if (MANAGE.has(method) && role !== 'owner') throw new RpcError('permission_denied', 403, 'owners only');
    if (WRITE.has(method) && role === 'interviewer') throw new RpcError('permission_denied', 403, 'recruiters only');
    if (POST_MANAGED.has(method) && w.kind === 'personal') {
      throw new RpcError('failed_precondition', 412, 'ats: a job post is changed on the Post a job page');
    }
    return w;
  }

  /** One call as the browser would see it (for unit/hire-wire.test.ts). */
  function respond(method: string, body: Record<string, unknown>): unknown {
    caller = 'prof_e2e_recruiter';
    ws = workspaces[0];
    const h = handlers[method];
    if (!h) throw new Error(`${method} is not mocked`);
    return toWire(h(body));
  }

  return { install, respond, jobs, apps, calls, workspaces, invites };
}

/** The profile a Bearer token names (the e2e IdP signs nothing: alg none). */
function subject(authorization: string | undefined): string {
  const jwt = authorization?.replace(/^Bearer\s+/i, '') ?? '';
  try {
    return String(JSON.parse(Buffer.from(jwt.split('.')[1] ?? '', 'base64url').toString()).sub ?? '');
  } catch {
    return '';
  }
}

function cors() {
  return {
    'access-control-allow-origin': '*',
    'access-control-allow-headers': '*',
    'access-control-allow-methods': 'POST, OPTIONS',
  };
}
