/**
 * What the onboarding chat still needs from a draft, and the first question it
 * asks. The server reads the answers themselves (apps/matching me_chat.go).
 */

import type { OnboardingChatFields } from '@/api/candidates';

export function missingChatFields(f: OnboardingChatFields): string[] {
  const miss: string[] = [];
  if (!f.target_job_title?.trim()) miss.push('target_job_title');
  // A CV is optional once there is a role title: the title alone is enough
  // to match on (seekers without a CV: cooks, watchmen, farm workers).
  if (!f.target_job_title?.trim() && !hasCapabilities(f)) miss.push('capabilities');
  if (!f.job_types?.length) miss.push('job_types');
  if (!hasSalary(f)) miss.push('salary_expectation');
  if (!f.preferred_countries?.length) miss.push('preferred_countries');
  if (!normalizeExperience(f.experience_level)) miss.push('experience_level');
  return miss;
}

export function isChatReady(f: OnboardingChatFields): boolean {
  return missingChatFields(f).length === 0;
}

function hasCapabilities(f: OnboardingChatFields): boolean {
  // CV only — LinkedIn is optional and does not unlock readiness.
  const t = (f.extra_info ?? '').trim();
  if (looksLikeCV(t)) return true;
  // File-backed resume already stored (server hydrate marker).
  const low = t.toLowerCase();
  if (
    t.length >= 40 &&
    (low.includes('cv on file') ||
      low.includes('uploaded cv') ||
      low.includes('resume document stored'))
  ) {
    return true;
  }
  // Substantial free-form work history without standard section headers.
  if (t.length >= 400) return true;
  return false;
}

function looksLikeCV(s?: string): boolean {
  const t = (s ?? '').trim();
  if (t.length < 80) return false;
  const low = t.toLowerCase();
  const markers = [
    'experience',
    'education',
    'skills',
    'curriculum',
    'resume',
    'cv',
    'worked at',
    'mba',
    'bsc',
    'msc',
    'university',
    'years of experience',
  ];
  const hits = markers.filter((m) => low.includes(m)).length;
  // Require CV markers so short preference chat cannot stack into a fake resume.
  if (hits >= 2) return true;
  if (hits >= 1 && t.length >= 200) return true;
  if (hits >= 1 && t.length >= 600) return true;
  return false;
}

function hasSalary(f: OnboardingChatFields): boolean {
  // AI free-text salary signal or numeric range (server/agent is authoritative in prod).
  if (typeof (f as { salary_expectation?: string }).salary_expectation === 'string') {
    const se = (f as { salary_expectation?: string }).salary_expectation?.trim();
    if (se) return true;
  }
  if ((f.currency ?? '').trim().toUpperCase() === 'MKT') return true;
  return (f.salary_min != null && f.salary_min > 0) || (f.salary_max != null && f.salary_max > 0);
}

function questionForMissing(key: string): string {
  switch (key) {
    case 'target_job_title':
      return 'What role should we match you to? (e.g. Senior Software Engineer, Product Manager)';
    case 'capabilities':
      return 'Please attach or paste your CV so we can understand your capabilities.';
    case 'job_types':
      return 'What kinds of jobs should we notify you about? (Full-time, Part-time, Contract, Freelance, Internship)';
    case 'salary_expectation':
      return 'What are your salary expectations? (e.g. USD 80k–120k a year, or EUR 2500+ a month)';
    case 'preferred_countries':
      return 'Which countries should we source opportunities from? (e.g. Germany, India, or remote anywhere)';
    case 'experience_level':
      return "What's your experience level — entry, junior, mid, senior, lead, or executive?";
    default:
      return 'Could you share a bit more so we can match the right opportunities?';
  }
}

function formatSalaryAck(f: OnboardingChatFields): string {
  const se = (f as { salary_expectation?: string }).salary_expectation?.trim();
  if (se) return se;
  if ((f.currency ?? '').trim().toUpperCase() === 'MKT') return 'market rates (open)';
  const cur = f.currency || 'USD';
  if (f.salary_min != null && f.salary_max != null && f.salary_min !== f.salary_max) {
    return `${cur} ${f.salary_min}–${f.salary_max}`;
  }
  if (f.salary_min != null) return `${cur} ${f.salary_min}+`;
  if (f.salary_max != null) return `${cur} up to ${f.salary_max}`;
  return '';
}

/** Summarize filled required fields so the next ask feels grounded. */
function acknowledgeKnown(f: OnboardingChatFields): string {
  const parts: string[] = [];
  if (f.target_job_title?.trim()) parts.push(f.target_job_title.trim());
  const exp = normalizeExperience(f.experience_level);
  if (exp) parts.push(`${exp} level`);
  if (f.job_types?.length) parts.push(f.job_types.join('/'));
  if (hasSalary(f)) {
    const s = formatSalaryAck(f);
    if (s) parts.push(s);
  }
  if (f.preferred_countries?.length) {
    parts.push(`opportunities from ${f.preferred_countries.join(', ')}`);
  } else if (f.country?.trim()) {
    parts.push(`based in ${f.country.trim()}`);
  }
  if (hasCapabilities(f)) parts.push('CV on file');
  if (!parts.length) return '';
  return `Got it — ${parts.join(' · ')}.`;
}

const FIELD_WHY: Record<string, string> = {
  target_job_title: 'Matching scores opportunities against a concrete role title.',
  capabilities: 'Your resume is how we understand skills and experience depth.',
  job_types: 'We only notify you about employment kinds you care about.',
  salary_expectation: 'Salary filters avoid poor-fit listings and improve ranking.',
  preferred_countries: 'We source and rank opportunities from the markets you choose.',
  experience_level: 'Level steers seniority-appropriate matches.',
};

export function followUpReply(f: OnboardingChatFields): string {
  const miss = missingChatFields(f);
  if (miss.length === 0) {
    const ack = acknowledgeKnown(f);
    return ack
      ? `${ack} Your placement profile looks complete. Choose a plan to subscribe and start matching.`
      : 'Thanks — I have everything I need to match opportunities. Choose a plan to subscribe.';
  }
  const next = questionForMissing(miss[0]!);
  const why = FIELD_WHY[miss[0]!] ? ` ${FIELD_WHY[miss[0]!]}` : '';
  const ack = acknowledgeKnown(f);
  if (!ack) {
    if (miss.length > 1) {
      return `${next}${why} After that I still need ${miss.length - 1} more detail(s).`;
    }
    return `${next}${why}`;
  }
  if (miss.length > 1) {
    return `${ack} ${next}${why} (${miss.length - 1} more after that.)`;
  }
  return `${ack} ${next}${why}`;
}

/**
 * First assistant turn when the seeker lands on onboarding with an empty thread.
 * Agent leads — never wait for the user to invent the agenda (unlike job listing chat).
 */
export function intakeOpeningReply(f: OnboardingChatFields): string {
  const miss = missingChatFields(f);
  if (miss.length === 0) {
    return followUpReply(f);
  }
  const intro =
    "I'll guide you through setup so we can match real opportunities — one step at a time.";
  return `${intro}\n\n${followUpReply(f)}`;
}

function normalizeExperience(v?: string): string | undefined {
  if (!v) return undefined;
  const s = v.toLowerCase().trim();
  const map: Record<string, string> = {
    entry: 'entry',
    junior: 'junior',
    mid: 'mid',
    'mid-level': 'mid',
    senior: 'senior',
    lead: 'lead',
    executive: 'executive',
  };
  return map[s];
}
