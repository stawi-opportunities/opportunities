/**
 * Connect-protocol client for ats.v1.AtsService (JSON).
 * Auth via authFetchJson (OIDC runtime or local dev headers).
 */

import { authFetchJson } from "./auth";
import {
  fromTalentHit,
  toInvite,
  toMember,
  toWorkspace,
  type WireInvite,
  type WireMember,
  type WireWorkspace,
  toApplication,
  toAvailability,
  toDashboard,
  toInterview,
  toJob,
  toSlot,
  toTalentHit,
  toPortfolio,
  toCompanyProfile,
  type WireApplication,
  type WirePortfolio,
  type WireAvailability,
  type WireDashboard,
  type WireInterview,
  type WireJob,
  type WireSlot,
  type WireTalentHit,
  type WireCompanyProfile,
} from "./wire";

const SERVICE = "/ats.v1.AtsService";

export type Job = {
  id: string;
  title: string;
  description: string;
  location: string;
  status: string;
  visibility: string;
  opportunity_id?: string;
  employer_name?: string;
};

export type Application = {
  id: string;
  job_id: string;
  profile_id: string;
  candidate_id?: string;
  stage: string;
  source: string;
  status: string;
  summary?: string;
  score?: number;
  job_title?: string;
  employer_name?: string;
  /** Applied through the board: the candidate's message and consent time (RFC3339). */
  cover_note?: string;
  consent_at?: string;
  /** The candidate deleted their account; the application is anonymised. */
  applicant_deleted?: boolean;
};

/** What an applicant shows of their work (photos are signed URLs, 15-minute TTL). */
export type ApplicantPortfolio = {
  photos: { id: string; caption: string; url: string; thumb_url: string; width: number; height: number }[];
  work: { title: string; where: string; when: string; description: string }[];
  links: { url: string; label: string }[];
};

export type TalentHit = {
  profile_id: string;
  candidate_id?: string;
  score?: number;
  summary?: string;
};

export type Interview = {
  id: string;
  application_id: string;
  type: string;
  duration_min: number;
  panel: string[];
  status: string;
  slot_start?: string;
  slot_end?: string;
  job_title?: string;
  candidate_profile_id?: string;
};

export type Slot = { start: string; end: string };

export type Role = "owner" | "recruiter" | "interviewer";

/**
 * company: a Hire workspace. personal: the one made for someone's free job
 * posts (households, small businesses); its jobs are managed on the Post a
 * job page, not here.
 */
export type WorkspaceKind = "company" | "personal";

/** A workspace and the signed-in person's role in it. */
export type Workspace = {
  id: string;
  name: string;
  /** Stable company id for the public job embed (the workspace partition). */
  partition_id: string;
  role: Role;
  kind: WorkspaceKind;
  created_at?: string;
};

/** Where a personal workspace's posts are created, edited and closed. */
export const MANAGE_POSTS_URL = "/post-job/#mine";

export const isPersonal = (w: Pick<Workspace, "kind"> | null | undefined): boolean => w?.kind === "personal";

/** The name shown for a workspace ("My job posts" for a personal one). */
export const workspaceLabel = (w: Pick<Workspace, "kind" | "name">): string => (isPersonal(w) ? "My job posts" : w.name);

/** A company workspace's brand profile (service-profile institution). */
export type CompanyProfile = {
  profile_id: string;
  name: string;
  logo_url: string;
  description: string;
  website: string;
  industry: string;
  country: string;
  city: string;
  /** True while the workspace passes the Stawi CV employer verification checks. */
  verified: boolean;
  /** unverified | verified | revoked */
  verification_status: "unverified" | "verified" | "revoked";
  verified_at?: string;
};

export type CompanyProfileInput = Omit<
  CompanyProfile,
  "profile_id" | "verified" | "verification_status" | "verified_at"
>;

export type Member = { profile_id: string; role: Role; created_at?: string };

export type Invite = {
  id: string;
  email: string;
  role: Role;
  status: "pending" | "accepted" | "revoked" | "expired";
  expires_at?: string;
  accepted_by?: string;
};

/**
 * The workspace employer calls act in, sent as X-Workspace-Id. The server
 * checks the caller is a member; this is only which of their workspaces.
 */
let currentWorkspace = "";
const WS_KEY = "hire_workspace_id";

export function setCurrentWorkspace(id: string): void {
  currentWorkspace = id;
  try {
    if (id) localStorage.setItem(WS_KEY, id);
    else localStorage.removeItem(WS_KEY);
  } catch {
    /* storage blocked: the choice lasts for this page only */
  }
}

export function rememberedWorkspace(): string {
  try {
    return localStorage.getItem(WS_KEY) ?? "";
  } catch {
    return "";
  }
}

export type Dashboard = {
  open_jobs: number;
  active_applications: number;
  interviews_this_week: number;
  upcoming_interviews: Interview[];
  needs_attention: string[];
};

export type Availability = {
  profile_id: string;
  timezone: string;
  rules: { weekday: number; start: string; end: string }[];
  exceptions: { date: string; blocked: boolean }[];
};

function newIdempotencyKey(prefix: string): string {
  return `${prefix}_${Date.now()}_${Math.random().toString(36).slice(2, 10)}`;
}

/** Connect error codes (https://connectrpc.com/docs/protocol#error-codes). */
export type RpcCode =
  | "canceled"
  | "unknown"
  | "invalid_argument"
  | "deadline_exceeded"
  | "not_found"
  | "already_exists"
  | "permission_denied"
  | "resource_exhausted"
  | "failed_precondition"
  | "aborted"
  | "out_of_range"
  | "unimplemented"
  | "internal"
  | "unavailable"
  | "data_loss"
  | "unauthenticated";

/** A failed call, with the Connect code and the server's message. */
export class RpcError extends Error {
  constructor(
    readonly code: RpcCode,
    message: string,
  ) {
    super(message);
    this.name = "RpcError";
  }
}

const STATUS_CODE: Record<number, RpcCode> = {
  400: "invalid_argument",
  401: "unauthenticated",
  403: "permission_denied",
  404: "not_found",
  408: "deadline_exceeded",
  409: "already_exists",
  412: "failed_precondition",
  429: "resource_exhausted",
  501: "unimplemented",
  503: "unavailable",
  504: "deadline_exceeded",
};

/**
 * Normalise whatever a call threw into an RpcError. Both transports report a
 * non-2xx answer as "API <status>: <body>" (the auth runtime's AuthError and
 * authFetchJson in dev mode); the body is Connect's {code, message}.
 */
export function toRpcError(e: unknown): RpcError {
  if (e instanceof RpcError) return e;
  const err = e as { name?: string; code?: string; message?: string } | undefined;
  const msg = String(err?.message ?? e ?? "");
  const m = msg.match(/^API (\d{3}): ?([\s\S]*)$/);
  if (m) {
    const status = Number(m[1]);
    try {
      const body = JSON.parse(m[2] ?? "") as { code?: string; message?: string };
      if (body.code) return new RpcError(body.code as RpcCode, body.message ?? "");
    } catch {
      /* not JSON (truncated or a proxy page): fall back to the status */
    }
    return new RpcError(STATUS_CODE[status] ?? (status >= 500 ? "internal" : "unknown"), "");
  }
  // No answer at all: offline, DNS, CORS, timeouts.
  if (
    err?.name === "TypeError" ||
    ["NETWORK_ERROR", "NETWORK_TIMEOUT", "OFFLINE"].includes(String(err?.code))
  ) {
    return new RpcError("unavailable", msg);
  }
  if (["TOKEN_EXPIRED", "TOKEN_REFRESH_FAILED", "LOGGED_OUT_ELSEWHERE"].includes(String(err?.code))) {
    return new RpcError("unauthenticated", msg);
  }
  return new RpcError("unknown", msg);
}

/** Calls about the person themselves: no workspace. */
const SELF_SERVICE = new Set([
  "CreateWorkspace",
  "ListMyWorkspaces",
  "AcceptInvite",
  "ApplyToJob",
  "ListMyApplications",
  "ListMyInterviews",
  "ListMyInterviewSlots",
  "BookMyInterview",
]);

/** Base64-encode bytes for Connect JSON's `bytes` fields. */
function bytesToBase64(bytes: Uint8Array): string {
  let binary = "";
  const chunk = 0x8000;
  for (let i = 0; i < bytes.length; i += chunk) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunk));
  }
  return btoa(binary);
}

async function rpc<TReq extends object, TRes>(
  method: string,
  body: TReq,
  opts?: { idempotencyKey?: string },
): Promise<TRes> {
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    "Connect-Protocol-Version": "1",
  };
  if (opts?.idempotencyKey) {
    headers["Idempotency-Key"] = opts.idempotencyKey;
  }
  if (currentWorkspace && !SELF_SERVICE.has(method)) {
    headers["X-Workspace-Id"] = currentWorkspace;
  }
  try {
    return await authFetchJson<TRes>(`${SERVICE}/${method}`, {
      method: "POST",
      headers,
      body: JSON.stringify(body ?? {}),
    });
  } catch (e) {
    throw toRpcError(e);
  }
}

/** Upper bound on pages read, so a bad token can never loop. */
const MAX_PAGES = 20;

/**
 * Every row of a paged list (page_size 200, following next_page_token):
 * the screens show whole lists, and the server pages them.
 */
async function allPages<T>(
  method: string,
  body: Record<string, unknown>,
  rows: (r: Record<string, T[] | undefined>) => T[] | undefined,
): Promise<T[]> {
  const out: T[] = [];
  let token = "";
  for (let i = 0; i < MAX_PAGES; i++) {
    const r = await rpc<object, Record<string, T[] | undefined> & { nextPageToken?: string }>(method, {
      ...body,
      page_size: 200,
      ...(token ? { page_token: token } : {}),
    });
    out.push(...(rows(r) ?? []));
    const next = r.nextPageToken ?? "";
    if (!next || next === token) break;
    token = next;
  }
  return out;
}

// Requests are sent with proto field names (protojson accepts them);
// responses arrive in lowerCamelCase and go through the wire.ts mappers.
export const api = {
  listMyWorkspaces: async () => {
    const r = await rpc<Record<string, never>, { workspaces?: WireWorkspace[] }>("ListMyWorkspaces", {});
    return (r.workspaces ?? []).map(toWorkspace);
  },
  createWorkspace: async (name: string) => {
    const r = await rpc<{ name: string }, { workspace?: WireWorkspace; created?: boolean }>(
      "CreateWorkspace",
      { name },
      { idempotencyKey: newIdempotencyKey("create_ws") },
    );
    return { workspace: toWorkspace(r.workspace), created: r.created ?? false };
  },
  acceptInvite: async (token: string) => {
    const r = await rpc<{ token: string }, { workspace?: WireWorkspace }>("AcceptInvite", { token });
    return toWorkspace(r.workspace);
  },
  listMembers: async () => {
    const r = await rpc<Record<string, never>, { members?: WireMember[] }>("ListMembers", {});
    return (r.members ?? []).map(toMember);
  },
  inviteMember: async (email: string, role: Role) => {
    const r = await rpc<{ email: string; role: Role }, { invite?: WireInvite; inviteUrl?: string }>("InviteMember", {
      email,
      role,
    });
    return { invite: toInvite(r.invite), url: r.inviteUrl ?? "" };
  },
  listInvites: async () => {
    const r = await rpc<Record<string, never>, { invites?: WireInvite[] }>("ListInvites", {});
    return (r.invites ?? []).map(toInvite);
  },
  revokeInvite: async (id: string) => {
    await rpc<{ id: string }, Record<string, never>>("RevokeInvite", { id });
  },
  changeMemberRole: async (profileId: string, role: Role) => {
    const r = await rpc<{ profile_id: string; role: Role }, { member?: WireMember }>("ChangeMemberRole", {
      profile_id: profileId,
      role,
    });
    return toMember(r.member);
  },
  removeMember: async (profileId: string) => {
    await rpc<{ profile_id: string }, Record<string, never>>("RemoveMember", { profile_id: profileId });
  },
  getCompanyProfile: async () => {
    const r = await rpc<Record<string, never>, { company?: WireCompanyProfile }>("GetCompanyProfile", {});
    return toCompanyProfile(r.company);
  },
  updateCompanyProfile: async (input: CompanyProfileInput) => {
    const r = await rpc<
      { name: string; logo_url: string; description: string; website: string; industry: string; country: string; city: string },
      { company?: WireCompanyProfile }
    >("UpdateCompanyProfile", {
      name: input.name,
      logo_url: input.logo_url,
      description: input.description,
      website: input.website,
      industry: input.industry,
      country: input.country,
      city: input.city,
    });
    return toCompanyProfile(r.company);
  },
  uploadCompanyLogo: async (filename: string, contentType: string, bytes: Uint8Array) => {
    const r = await rpc<
      { filename: string; content_type: string; data: string },
      { company?: WireCompanyProfile }
    >("UploadCompanyLogo", {
      filename,
      content_type: contentType,
      data: bytesToBase64(bytes),
    });
    return toCompanyProfile(r.company);
  },
  dashboard: async () => {
    const r = await rpc<Record<string, never>, { dashboard?: WireDashboard }>("GetDashboard", {});
    return toDashboard(r.dashboard);
  },
  listJobs: async (status = "") => {
    const jobs = await allPages<WireJob>("ListJobs", { status }, (r) => r.jobs);
    return { jobs: jobs.map(toJob) };
  },
  createJob: async (title: string, description: string, location: string, employerName = "") => {
    const r = await rpc<object, { job?: WireJob }>(
      "CreateJob",
      { title, description, location, status: "open", employer_name: employerName },
      { idempotencyKey: newIdempotencyKey("create_job") },
    );
    return toJob(r.job);
  },
  publishJob: async (id: string) => {
    const r = await rpc<{ id: string }, { job?: WireJob }>(
      "PublishJob",
      { id },
      { idempotencyKey: newIdempotencyKey("publish") },
    );
    return toJob(r.job);
  },
  unpublishJob: async (id: string) => {
    const r = await rpc<{ id: string }, { job?: WireJob }>(
      "UnpublishJob",
      { id },
      { idempotencyKey: newIdempotencyKey("unpublish") },
    );
    return toJob(r.job);
  },
  closeJob: async (id: string) => {
    const r = await rpc<{ id: string }, { job?: WireJob }>("CloseJob", { id });
    return toJob(r.job);
  },
  listApplications: async (jobId: string) => {
    const apps = await allPages<WireApplication>("ListApplications", { job_id: jobId }, (r) => r.applications);
    return { applications: apps.map(toApplication) };
  },
  createApplication: async (jobId: string, profileId: string, summary?: string) => {
    const r = await rpc<object, { application?: WireApplication }>(
      "CreateApplication",
      { job_id: jobId, profile_id: profileId, summary },
      { idempotencyKey: newIdempotencyKey("create_app") },
    );
    return toApplication(r.application);
  },
  listTalent: async (jobId: string) => {
    const r = await rpc<{ job_id: string; limit: number }, { talent?: WireTalentHit[] }>("ListTalent", {
      job_id: jobId,
      limit: 20,
    });
    return { talent: (r.talent ?? []).map(toTalentHit) };
  },
  addTalent: async (jobId: string, hit: TalentHit) => {
    const r = await rpc<object, { application?: WireApplication }>(
      "AddTalent",
      { job_id: jobId, hit: fromTalentHit(hit) },
      { idempotencyKey: newIdempotencyKey("add_talent") },
    );
    return toApplication(r.application);
  },
  advance: async (appId: string, toStage: string) => {
    const r = await rpc<object, { application?: WireApplication }>(
      "AdvanceApplication",
      { id: appId, to_stage: toStage },
      { idempotencyKey: newIdempotencyKey("advance") },
    );
    return toApplication(r.application);
  },
  hire: async (appId: string) => {
    const r = await rpc<{ id: string }, { application?: WireApplication }>(
      "HireApplication",
      { id: appId },
      { idempotencyKey: newIdempotencyKey("hire") },
    );
    return { application: toApplication(r.application) };
  },
  /**
   * The applicant's "My work": only for applications they made or consented
   * to (consent_at); NOT_FOUND / FAILED_PRECONDITION / UNAVAILABLE otherwise.
   */
  getApplicantPortfolio: async (applicationId: string) => {
    const r = await rpc<{ application_id: string }, WirePortfolio>("GetApplicantPortfolio", {
      application_id: applicationId,
    });
    return toPortfolio(r);
  },
  screenSummary: async (appId: string) => {
    const r = await rpc<{ application_id: string }, { summary?: string }>("ScreenSummary", {
      application_id: appId,
    });
    return { summary: r.summary ?? "" };
  },
  proposeInterview: async (appId: string, durationMin = 30) => {
    const r = await rpc<object, { interview?: WireInterview }>(
      "ProposeInterview",
      { application_id: appId, duration_min: durationMin, type: "screen" },
      { idempotencyKey: newIdempotencyKey("propose_iv") },
    );
    return toInterview(r.interview);
  },
  listInterviews: async (applicationId: string) => {
    const r = await rpc<{ application_id: string }, { interviews?: WireInterview[] }>("ListInterviews", {
      application_id: applicationId,
    });
    return { interviews: (r.interviews ?? []).map(toInterview) };
  },
  listSlots: async (interviewId: string) => {
    const r = await rpc<{ interview_id: string }, { slots?: WireSlot[] }>("ListInterviewSlots", {
      interview_id: interviewId,
    });
    return { slots: (r.slots ?? []).map(toSlot) };
  },
  bookInterview: async (interviewId: string, start: string, end: string) => {
    const r = await rpc<object, { interview?: WireInterview }>(
      "BookInterview",
      { interview_id: interviewId, start, end },
      { idempotencyKey: newIdempotencyKey("book") },
    );
    return toInterview(r.interview);
  },
  // Candidate side: interviews of the caller's own application (any employer).
  listMyInterviews: async (applicationId: string) => {
    const r = await rpc<{ application_id: string }, { interviews?: WireInterview[] }>("ListMyInterviews", {
      application_id: applicationId,
    });
    return { interviews: (r.interviews ?? []).map(toInterview) };
  },
  listMyInterviewSlots: async (applicationId: string, interviewId: string) => {
    const r = await rpc<{ application_id: string; interview_id: string }, { slots?: WireSlot[] }>(
      "ListMyInterviewSlots",
      { application_id: applicationId, interview_id: interviewId },
    );
    return { slots: (r.slots ?? []).map(toSlot) };
  },
  bookMyInterview: async (applicationId: string, interviewId: string, start: string, end: string) => {
    const r = await rpc<object, { interview?: WireInterview }>("BookMyInterview", {
      application_id: applicationId,
      interview_id: interviewId,
      start,
      end,
    });
    return toInterview(r.interview);
  },
  listMyApplications: async () => {
    const apps = await allPages<WireApplication>("ListMyApplications", {}, (r) => r.applications);
    return { applications: apps.map(toApplication) };
  },
  /** null until the person has saved their availability. */
  getAvailability: async () => {
    const r = await rpc<Record<string, never>, { availability?: WireAvailability }>("GetMyAvailability", {});
    return toAvailability(r.availability);
  },
  setAvailability: async (body: { timezone: string; rules: Availability["rules"] }) => {
    const r = await rpc<object, { availability?: WireAvailability }>("SetMyAvailability", body, {
      idempotencyKey: newIdempotencyKey("avail"),
    });
    return toAvailability(r.availability);
  },
  getICS: async (interviewId: string) => {
    const r = await rpc<{ interview_id: string }, { ics?: string }>("GetInterviewICS", {
      interview_id: interviewId,
    });
    return r.ics ?? "";
  },
};

export const NEXT_STAGE: Record<string, string> = {
  applied: "screen",
  screen: "interview",
  interview: "offer",
  offer: "hired",
};

export const STAGE_LABEL: Record<string, string> = {
  applied: "Applied",
  screen: "Screen",
  interview: "Interview",
  offer: "Offer",
  hired: "Hired",
  rejected: "Rejected",
  withdrawn: "Withdrawn",
};
