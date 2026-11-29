// Human labels for enum-like values the API returns verbatim
// (employment_type, seniority, remote_type, ...). Kept free of '@/'
// imports so the Cloudflare Pages Function that server-renders job pages
// can import it too.

const EMPLOYMENT_TYPE: Record<string, string> = {
  full_time: 'Full-time',
  part_time: 'Part-time',
  contract: 'Contract',
  contractor: 'Contract',
  temporary: 'Temporary',
  temp: 'Temporary',
  internship: 'Internship',
  intern: 'Internship',
  volunteer: 'Volunteer',
  per_diem: 'Per diem',
  freelance: 'Freelance',
  apprenticeship: 'Apprenticeship',
  other: 'Other',
};

const SENIORITY: Record<string, string> = {
  intern: 'Intern',
  entry: 'Entry level',
  entry_level: 'Entry level',
  junior: 'Junior',
  mid: 'Mid level',
  mid_level: 'Mid level',
  senior: 'Senior',
  lead: 'Lead',
  principal: 'Principal',
  manager: 'Manager',
  director: 'Director',
  executive: 'Executive',
};

const REMOTE_TYPE: Record<string, string> = {
  remote: 'Remote',
  hybrid: 'Hybrid',
  onsite: 'On-site',
  on_site: 'On-site',
};

/** Normalises "FULL-TIME", "Full Time", "full_time" to "full_time". */
export function enumKey(value: string): string {
  return value
    .trim()
    .toLowerCase()
    .replace(/[\s-]+/g, '_');
}

/** "some_value" → "Some value". Used when a value has no curated label. */
export function humanizeEnum(value: string | null | undefined): string {
  if (!value) return '';
  const words = value.trim().replace(/[_-]+/g, ' ').replace(/\s+/g, ' ').toLowerCase();
  return words.charAt(0).toUpperCase() + words.slice(1);
}

function lookup(table: Record<string, string>, value: string | null | undefined): string {
  if (!value) return '';
  return table[enumKey(value)] ?? humanizeEnum(value);
}

export function employmentTypeLabel(value: string | null | undefined): string {
  return lookup(EMPLOYMENT_TYPE, value);
}

export function seniorityLabel(value: string | null | undefined): string {
  return lookup(SENIORITY, value);
}

export function remoteTypeLabel(value: string | null | undefined): string {
  return lookup(REMOTE_TYPE, value);
}

/**
 * schema.org JobPosting.employmentType enum for an API value, or undefined
 * when the value has no schema.org equivalent (Google rejects free text).
 */
export function schemaOrgEmploymentType(value: string | null | undefined): string | undefined {
  if (!value) return undefined;
  switch (enumKey(value)) {
    case 'full_time':
      return 'FULL_TIME';
    case 'part_time':
      return 'PART_TIME';
    case 'contract':
    case 'contractor':
    case 'freelance':
      return 'CONTRACTOR';
    case 'temporary':
    case 'temp':
      return 'TEMPORARY';
    case 'internship':
    case 'intern':
    case 'apprenticeship':
      return 'INTERN';
    case 'volunteer':
      return 'VOLUNTEER';
    case 'per_diem':
      return 'PER_DIEM';
    case 'other':
      return 'OTHER';
    default:
      return undefined;
  }
}
