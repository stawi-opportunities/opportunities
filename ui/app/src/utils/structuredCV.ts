/**
 * Structured CV document — LinkedIn-style sections for edit, export, ATS.
 * Hydrated from GET /api/me/profile-fields + /me/cv; saved via PUT profile-fields.
 */

export type CVSource = 'upload' | 'manual' | 'linkedin_import' | 'merged' | 'profile';

export interface CVExperience {
  id: string;
  title: string;
  company: string;
  location?: string;
  start: string;
  end?: string;
  current?: boolean;
  description: string;
}

export interface CVEducation {
  id: string;
  school: string;
  degree?: string;
  field?: string;
  start?: string;
  end?: string;
  notes?: string;
}

export interface StructuredCV {
  basics: {
    name: string;
    headline: string;
    /** Primary email (first of emails[]). */
    email?: string;
    /** All emails found on the CV. */
    emails: string[];
    /** Primary phone (first of phones[]). */
    phone?: string;
    /** All phone numbers (may be multi). */
    phones: string[];
    location?: string;
  };
  summary: string;
  experience: CVExperience[];
  education: CVEducation[];
  skills: {
    strong: string[];
    working: string[];
    tools: string[];
  };
  certifications: string[];
  languages: string[];
  source: CVSource;
  updated_at?: string;
}

/** Shape returned by GET /api/me/profile-fields (and PUT body). */
export interface ProfileFieldsPayload {
  candidate_id?: string;
  name?: string;
  /**
   * Write-only: opaque contact strings → ProfileService CreateContact.
   * Never stored as plaintext on the candidate row.
   */
  contact_details?: string[];
  /** Read-only: standalone CV contact ids from ProfileService. */
  cv_contact_ids?: string[];
  current_title?: string;
  target_job_title?: string;
  seniority?: string;
  experience_level?: string;
  years_experience?: number;
  skills?: string[];
  strong_skills?: string[];
  working_skills?: string[];
  tools_frameworks?: string[];
  certifications?: string[];
  preferred_roles?: string[];
  industries?: string[];
  education?: string;
  /** Structured school/degree rows (preferred over free-text education). */
  education_history?: Array<Record<string, unknown>>;
  languages?: string[];
  bio?: string;
  preferred_locations?: string[];
  preferred_countries?: string[];
  preferred_regions?: string[];
  preferred_timezones?: string[];
  remote_preference?: string;
  job_search_status?: string;
  salary_min?: number;
  salary_max?: number;
  currency?: string;
  us_work_auth?: boolean | null;
  needs_sponsorship?: boolean | null;
  work_history?: Array<Record<string, unknown>>;
  /** Occupation answers: years, live_in, driving_licence, own_motorbike. */
  work_details?: Record<string, string>;
}

function newId(): string {
  if (typeof crypto !== 'undefined' && 'randomUUID' in crypto) {
    return crypto.randomUUID();
  }
  return `id_${Date.now()}_${Math.random().toString(36).slice(2, 9)}`;
}

function asString(v: unknown): string {
  if (v == null) return '';
  return String(v).trim();
}

function historyFromMaps(rows: Array<Record<string, unknown>> | undefined): CVExperience[] {
  if (!rows?.length) return [];
  return rows.map((r) => ({
    id: asString(r.id) || newId(),
    title: asString(r.title ?? r.role ?? r.job_title),
    company: asString(r.company ?? r.employer ?? r.organization),
    location: asString(r.location) || undefined,
    start: asString(r.start_date ?? r.start ?? r.from),
    end: asString(r.end_date ?? r.end ?? r.to) || undefined,
    current: Boolean(r.current ?? r.is_current),
    description: asString(r.summary ?? r.description ?? r.highlights),
  }));
}

/** Map AI-structured education_history rows into editable cards (no local parsing). */
function educationFromMaps(rows: Array<Record<string, unknown>> | undefined): CVEducation[] {
  if (!rows?.length) return [];
  return rows
    .map((r) => ({
      id: asString(r.id) || newId(),
      school: asString(r.school ?? r.institution ?? r.university ?? r.college),
      degree: asString(r.degree ?? r.qualification) || undefined,
      field: asString(r.field ?? r.major ?? r.concentration) || undefined,
      start: asString(r.start_date ?? r.start ?? r.from) || undefined,
      end: asString(r.end_date ?? r.end ?? r.to) || undefined,
      notes: asString(r.notes ?? r.honors ?? r.description ?? r.summary) || undefined,
    }))
    .filter((e) => e.school || e.degree || e.field);
}

function dedupeContacts(items: string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const item of items) {
    const t = item.trim();
    if (!t) continue;
    const key = t.toLowerCase();
    if (seen.has(key)) continue;
    seen.add(key);
    out.push(t);
  }
  return out;
}

/**
 * Build StructuredCV from profile-fields.
 * Contact display is UI-only (from platform_contacts / extras) — never from
 * stored phone/email columns (removed).
 */
export function hydrateStructuredCV(
  pf: ProfileFieldsPayload | null | undefined,
  extras?: {
    name?: string;
    /** UI-only contact details from platform_contacts after upload. */
    contact_details?: string[];
  }
): StructuredCV {
  const strong = pf?.strong_skills?.length ? pf.strong_skills : (pf?.skills ?? []);
  const location = pf?.preferred_locations?.[0] || pf?.preferred_countries?.[0] || undefined;

  // Transient display only — not loaded from matching DB.
  const details = dedupeContacts(extras?.contact_details ?? []);
  const emails = details.filter((d) => d.includes('@'));
  const phones = details.filter((d) => !d.includes('@'));

  return {
    basics: {
      name: extras?.name?.trim() || pf?.name?.trim() || '',
      headline: pf?.current_title?.trim() || pf?.target_job_title?.trim() || '',
      email: emails[0],
      emails,
      phone: phones[0] || '',
      phones,
      location,
    },
    summary: pf?.bio?.trim() || '',
    experience: historyFromMaps(pf?.work_history),
    // Structured cards come only from AI education_history (not free-text parsing).
    education: educationFromMaps(pf?.education_history),
    skills: {
      strong: [...strong],
      working: [...(pf?.working_skills ?? [])],
      tools: [...(pf?.tools_frameworks ?? [])],
    },
    certifications: [...(pf?.certifications ?? [])],
    languages: [...(pf?.languages ?? [])],
    source: 'profile',
    updated_at: new Date().toISOString(),
  };
}

/** Flatten structured CV to plain text for ATS scoring. */
export function structuredCVToPlainText(doc: StructuredCV): string {
  const lines: string[] = [];
  const { basics, summary, experience, education, skills, certifications, languages } = doc;

  if (basics.name) lines.push(basics.name);
  if (basics.headline) lines.push(basics.headline);
  const phones = basics.phones?.length ? basics.phones : basics.phone ? [basics.phone] : [];
  const emails = basics.emails?.length ? basics.emails : basics.email ? [basics.email] : [];
  const contact = [basics.location, ...phones, ...emails].filter(Boolean).join(' · ');
  if (contact) lines.push(contact);
  lines.push('');

  if (summary.trim()) {
    lines.push('SUMMARY');
    lines.push(summary.trim());
    lines.push('');
  }

  if (experience.length) {
    lines.push('EXPERIENCE');
    for (const e of experience) {
      const dates = [e.start, e.current ? 'Present' : e.end].filter(Boolean).join(' – ');
      lines.push(`${e.title}${e.company ? ` at ${e.company}` : ''}${dates ? ` (${dates})` : ''}`);
      if (e.location) lines.push(e.location);
      if (e.description.trim()) lines.push(e.description.trim());
      lines.push('');
    }
  }

  if (education.length) {
    lines.push('EDUCATION');
    for (const ed of education) {
      const deg = [ed.degree, ed.field].filter(Boolean).join(', ');
      lines.push(`${ed.school}${deg ? ` — ${deg}` : ''}`);
      const dates = [ed.start, ed.end].filter(Boolean).join(' – ');
      if (dates) lines.push(dates);
      if (ed.notes?.trim()) lines.push(ed.notes.trim());
      lines.push('');
    }
  }

  const allSkills = [...skills.strong, ...skills.working, ...skills.tools].filter(Boolean);
  if (allSkills.length) {
    lines.push('SKILLS');
    lines.push(allSkills.join(', '));
    lines.push('');
  }

  if (certifications.length) {
    lines.push('CERTIFICATIONS');
    lines.push(certifications.join(', '));
    lines.push('');
  }

  if (languages.length) {
    lines.push('LANGUAGES');
    lines.push(languages.join(', '));
  }

  return lines.join('\n').trim();
}

/** Map StructuredCV back to profile-fields PUT body (CV sections only). */
export function structuredCVToProfileFields(doc: StructuredCV): Partial<ProfileFieldsPayload> {
  const work_history = doc.experience.map((e) => ({
    id: e.id,
    title: e.title,
    company: e.company,
    location: e.location ?? '',
    start_date: e.start,
    end_date: e.current ? '' : (e.end ?? ''),
    current: Boolean(e.current),
    summary: e.description,
  }));

  const education_history = doc.education
    .filter((ed) => ed.school || ed.degree || ed.field)
    .map((ed) => ({
      id: ed.id,
      school: ed.school,
      degree: ed.degree ?? '',
      field: ed.field ?? '',
      start: ed.start ?? '',
      end: ed.end ?? '',
      start_date: ed.start ?? '',
      end_date: ed.end ?? '',
      notes: ed.notes ?? '',
    }));

  const educationText = doc.education
    .map((ed) => formatEducationLine(ed))
    .filter(Boolean)
    .join('\n');

  const phones = doc.basics.phones?.length
    ? doc.basics.phones
    : doc.basics.phone
      ? [doc.basics.phone]
      : [];
  const emails = doc.basics.emails?.length
    ? doc.basics.emails
    : doc.basics.email
      ? [doc.basics.email]
      : [];
  const contact_details = dedupeContacts([...emails, ...phones]);

  return {
    name: doc.basics.name || undefined,
    // Transient — handler CreateContacts + stores ids only.
    contact_details: contact_details.length ? contact_details : undefined,
    // Sent even when empty: the server changes only the fields a save sends,
    // so clearing the headline or summary must send "".
    current_title: doc.basics.headline || '',
    bio: doc.summary || '',
    strong_skills: doc.skills.strong,
    working_skills: doc.skills.working,
    tools_frameworks: doc.skills.tools,
    skills: doc.skills.strong.length ? doc.skills.strong : doc.skills.working,
    certifications: doc.certifications,
    languages: doc.languages,
    education: educationText,
    education_history,
    work_history,
  };
}

/** Compact one-line summary: "Degree in Field — School (start–end) · notes". */
function formatEducationLine(ed: CVEducation): string {
  let deg = '';
  if (ed.degree && ed.field) {
    deg = / in /i.test(ed.degree) ? ed.degree : `${ed.degree} in ${ed.field}`;
  } else {
    deg = ed.degree || ed.field || '';
  }
  let main = '';
  if (deg && ed.school) main = `${deg} — ${ed.school}`;
  else if (ed.school) main = ed.school;
  else if (deg) main = deg;
  else return (ed.notes ?? '').trim();

  const dates = [ed.start, ed.end].filter(Boolean).join('–');
  if (dates) main = `${main} (${dates})`;
  if (ed.notes?.trim()) main = `${main} · ${ed.notes.trim()}`;
  return main;
}

export function emptyExperience(): CVExperience {
  return {
    id: newId(),
    title: '',
    company: '',
    start: '',
    end: '',
    current: false,
    description: '',
  };
}

export function emptyEducation(): CVEducation {
  return {
    id: newId(),
    school: '',
    degree: '',
    field: '',
    start: '',
    end: '',
    notes: '',
  };
}

/** Apply a rewrite string replace into summary or experience descriptions. */
export function applyRewriteToDocument(
  doc: StructuredCV,
  before: string,
  after: string
): StructuredCV {
  if (!before) {
    return {
      ...doc,
      summary: doc.summary ? `${doc.summary.trim()}\n\n${after}` : after,
      source: 'manual',
      updated_at: new Date().toISOString(),
    };
  }
  let applied = false;
  const next = { ...doc, experience: doc.experience.map((e) => ({ ...e })) };

  if (next.summary.includes(before)) {
    next.summary = next.summary.split(before).join(after);
    applied = true;
  }
  for (const e of next.experience) {
    if (e.description.includes(before)) {
      e.description = e.description.split(before).join(after);
      applied = true;
    }
  }
  if (!applied) {
    next.summary = next.summary ? `${next.summary.trim()}\n\n${after}` : after;
  }
  next.source = 'manual';
  next.updated_at = new Date().toISOString();
  return next;
}

export function applyAllRewritesToDocument(
  doc: StructuredCV,
  rewrites: { before: string; after: string }[]
): StructuredCV {
  return rewrites.reduce((d, r) => applyRewriteToDocument(d, r.before, r.after), doc);
}
