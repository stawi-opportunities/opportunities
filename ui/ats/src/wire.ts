/**
 * Wire shapes of ats.v1 over Connect JSON, and their mapping to the app's
 * types (api.ts).
 *
 * Connect JSON is protojson: field names are lowerCamelCase and fields at
 * their zero value ("", 0, false, []) are left out entirely. Every wire field
 * is therefore optional here, and each mapper fills the defaults so pages
 * never see undefined. ui/e2e/fixtures/hire-recorded.json holds real
 * responses (recorded by apps/ats/tests/wire_record_test.go) and the mappers
 * are tested against it.
 */
import type { ApplicantPortfolio, Application, Availability, CompanyProfile, Dashboard, Interview, Invite, Job, Member, Role, Slot, TalentHit, Workspace } from "./api";

export type WireJob = {
  id?: string;
  tenantId?: string;
  partitionId?: string;
  title?: string;
  description?: string;
  location?: string;
  status?: string;
  visibility?: string;
  opportunityId?: string;
  publishedAt?: string;
  createdAt?: string;
  updatedAt?: string;
  /** The hiring company as shown on the public listing. */
  employerName?: string;
};

export type WireApplication = {
  id?: string;
  jobId?: string;
  profileId?: string;
  candidateId?: string;
  stage?: string;
  source?: string;
  sourceRef?: string;
  status?: string;
  summary?: string;
  score?: number;
  createdAt?: string;
  updatedAt?: string;
  jobTitle?: string;
  /** Candidate views: the hiring company. */
  employerName?: string;
  /** Applied through the board: the candidate's message and when they consented to share. */
  coverNote?: string;
  consentAt?: string;
  /** The candidate deleted their account: nothing about them is left. */
  applicantDeleted?: boolean;
};

export type WireTalentHit = { profileId?: string; candidateId?: string; score?: number; summary?: string };

export type WireInterview = {
  id?: string;
  applicationId?: string;
  type?: string;
  durationMin?: number;
  panel?: string[];
  status?: string;
  slotStart?: string;
  slotEnd?: string;
  jobTitle?: string;
  candidateProfileId?: string;
};

export type WireSlot = { start?: string; end?: string };

export type WireCompanyProfile = {
  profileId?: string;
  name?: string;
  logoUrl?: string;
  description?: string;
  website?: string;
  industry?: string;
  country?: string;
  city?: string;
  verified?: boolean;
  verificationStatus?: string;
  verifiedAt?: string;
};

export type WireDashboard = {
  openJobs?: number;
  activeApplications?: number;
  interviewsThisWeek?: number;
  upcomingInterviews?: WireInterview[];
  needsAttention?: string[];
};

export type WireAvailability = {
  profileId?: string;
  timezone?: string;
  rules?: { weekday?: number; start?: string; end?: string }[];
  exceptions?: { date?: string; blocked?: boolean }[];
};

const s = (v: string | undefined) => v ?? "";
const opt = (v: string | undefined) => (v ? v : undefined);

export function toJob(w: WireJob | undefined): Job {
  const j = w ?? {};
  return {
    id: s(j.id),
    title: s(j.title),
    description: s(j.description),
    location: s(j.location),
    status: s(j.status),
    visibility: s(j.visibility),
    opportunity_id: opt(j.opportunityId),
    employer_name: opt(j.employerName),
  };
}

export function toApplication(w: WireApplication | undefined): Application {
  const a = w ?? {};
  return {
    id: s(a.id),
    job_id: s(a.jobId),
    profile_id: s(a.profileId),
    candidate_id: opt(a.candidateId),
    stage: s(a.stage),
    source: s(a.source),
    status: s(a.status),
    summary: opt(a.summary),
    score: a.score,
    job_title: opt(a.jobTitle),
    employer_name: opt(a.employerName),
    cover_note: opt(a.coverNote),
    consent_at: opt(a.consentAt),
    applicant_deleted: a.applicantDeleted === true,
  };
}

export function toTalentHit(w: WireTalentHit | undefined): TalentHit {
  const h = w ?? {};
  return {
    profile_id: s(h.profileId),
    candidate_id: opt(h.candidateId),
    score: h.score,
    summary: opt(h.summary),
  };
}

/** The app's TalentHit back to the wire (AddTalent sends the hit it was given). */
export function fromTalentHit(h: TalentHit): WireTalentHit {
  return { profileId: h.profile_id, candidateId: h.candidate_id, score: h.score, summary: h.summary };
}

export function toInterview(w: WireInterview | undefined): Interview {
  const i = w ?? {};
  return {
    id: s(i.id),
    application_id: s(i.applicationId),
    type: s(i.type),
    duration_min: i.durationMin ?? 0,
    panel: i.panel ?? [],
    status: s(i.status),
    slot_start: opt(i.slotStart),
    slot_end: opt(i.slotEnd),
    job_title: opt(i.jobTitle),
    candidate_profile_id: opt(i.candidateProfileId),
  };
}

export function toSlot(w: WireSlot | undefined): Slot {
  return { start: s(w?.start), end: s(w?.end) };
}

const VERIFICATION_STATUSES: CompanyProfile["verification_status"][] = ["unverified", "verified", "revoked"];

export function toCompanyProfile(w: WireCompanyProfile | undefined): CompanyProfile {
  const c = w ?? {};
  const status = VERIFICATION_STATUSES.includes(c.verificationStatus as CompanyProfile["verification_status"])
    ? (c.verificationStatus as CompanyProfile["verification_status"])
    : "unverified";
  return {
    profile_id: s(c.profileId),
    name: s(c.name),
    logo_url: s(c.logoUrl),
    description: s(c.description),
    website: s(c.website),
    industry: s(c.industry),
    country: s(c.country),
    city: s(c.city),
    verified: c.verified === true && status === "verified",
    verification_status: status,
    verified_at: opt(c.verifiedAt),
  };
}

export function toDashboard(w: WireDashboard | undefined): Dashboard {
  const d = w ?? {};
  return {
    open_jobs: d.openJobs ?? 0,
    active_applications: d.activeApplications ?? 0,
    interviews_this_week: d.interviewsThisWeek ?? 0,
    upcoming_interviews: (d.upcomingInterviews ?? []).map(toInterview),
    needs_attention: d.needsAttention ?? [],
  };
}

/** null when the person has not set availability yet. */
export function toAvailability(w: WireAvailability | undefined): Availability | null {
  if (!w) return null;
  return {
    profile_id: s(w.profileId),
    timezone: s(w.timezone),
    // weekday 0 (Sunday) is a zero value and arrives without the field.
    rules: (w.rules ?? []).map((r) => ({ weekday: r.weekday ?? 0, start: s(r.start), end: s(r.end) })),
    exceptions: (w.exceptions ?? []).map((e) => ({ date: s(e.date), blocked: e.blocked ?? false })),
  };
}

export type WireWorkspace = { id?: string; name?: string; partitionId?: string; role?: string; createdAt?: string; kind?: string };
export type WireMember = { profileId?: string; role?: string; createdAt?: string };
export type WireInvite = {
  id?: string;
  email?: string;
  role?: string;
  status?: string;
  expiresAt?: string;
  createdAt?: string;
  acceptedBy?: string;
};

const ROLES: Role[] = ["owner", "recruiter", "interviewer"];
const role = (v: string | undefined): Role => (ROLES.includes(v as Role) ? (v as Role) : "interviewer");

export function toWorkspace(w: WireWorkspace | undefined): Workspace {
  const x = w ?? {};
  return {
    id: s(x.id),
    name: s(x.name),
    partition_id: s(x.partitionId),
    role: role(x.role),
    kind: x.kind === "personal" ? "personal" : "company",
    created_at: opt(x.createdAt),
  };
}

export function toMember(w: WireMember | undefined): Member {
  const x = w ?? {};
  return { profile_id: s(x.profileId), role: role(x.role), created_at: opt(x.createdAt) };
}

const STATUSES: Invite["status"][] = ["pending", "accepted", "revoked", "expired"];

export function toInvite(w: WireInvite | undefined): Invite {
  const x = w ?? {};
  const st = STATUSES.includes(x.status as Invite["status"]) ? (x.status as Invite["status"]) : "pending";
  return {
    id: s(x.id),
    email: s(x.email),
    role: role(x.role),
    status: st,
    expires_at: opt(x.expiresAt),
    accepted_by: opt(x.acceptedBy),
  };
}

export type WirePortfolio = {
  photos?: { id?: string; caption?: string; url?: string; thumbUrl?: string; width?: number; height?: number }[];
  work?: { title?: string; where?: string; when?: string; description?: string }[];
  links?: { url?: string; label?: string }[];
};

/** Empty lists arrive without the field; a photo without a URL cannot be shown. */
export function toPortfolio(w: WirePortfolio | undefined): ApplicantPortfolio {
  const p = w ?? {};
  return {
    photos: (p.photos ?? [])
      .map((x) => ({
        id: s(x.id),
        caption: s(x.caption),
        url: s(x.url) || s(x.thumbUrl),
        thumb_url: s(x.thumbUrl) || s(x.url),
        width: x.width ?? 0,
        height: x.height ?? 0,
      }))
      .filter((x) => x.url),
    work: (p.work ?? []).map((x) => ({ title: s(x.title), where: s(x.where), when: s(x.when), description: s(x.description) })),
    links: (p.links ?? []).map((x) => ({ url: s(x.url), label: s(x.label) })).filter((x) => safeLink(x.url)),
  };
}

/** Only http(s) links reach an href (the server checks too; belt and braces). */
export function safeLink(raw: string): boolean {
  try {
    const u = new URL(raw);
    return (u.protocol === "http:" || u.protocol === "https:") && !!u.hostname;
  } catch {
    return false;
  }
}
