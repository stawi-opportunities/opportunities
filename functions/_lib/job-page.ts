// Pure builders for the server-rendered listing pages (jobs and the other
// listing types): head tags, JobPosting
// JSON-LD and the article markup. No Workers APIs here, so the unit tests
// (ui/e2e/unit) run them under Node. The article markup mirrors what
// ui/app/src/components/OpportunityDetail.tsx renders for a job, so the React
// island takes over without moving anything (no layout shift).

import { primaryDate, resolveDeadlineIso, urgencyForDeadline } from '../../ui/app/src/utils/deadline';
import {
  employmentTypeLabel,
  schemaOrgEmploymentType,
  seniorityLabel,
} from '../../ui/app/src/utils/labels';
import { kindRoute } from '../../ui/app/src/utils/opportunityHref';

export const SITE_NAME = 'Stawi Jobs';

export interface JobSnapshot {
  schema_version?: number;
  kind: string;
  id: string;
  slug: string;
  title: string;
  description?: string;
  description_html?: string;
  issuing_entity: string;
  apply_url?: string;
  posted_at?: string;
  deadline?: string;
  expires_at?: string;
  anchor_location?: { country?: string; region?: string; city?: string };
  remote?: boolean;
  amount_min?: number;
  amount_max?: number;
  currency?: string;
  categories?: string[];
  attributes?: Record<string, unknown>;
}

// ---------------------------------------------------------------------------
// Escaping
// ---------------------------------------------------------------------------

export function escapeHtml(s: string): string {
  return s
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&#39;');
}

/** JSON safe to embed in a <script> element: no "</script>", no "<!--". */
export function jsonForScript(value: unknown): string {
  return JSON.stringify(value)
    .replace(/</g, '\\u003c')
    .replace(/>/g, '\\u003e')
    .replace(/&/g, '\\u0026')
    .replace(/\u2028/g, '\\u2028')
    .replace(/\u2029/g, '\\u2029');
}

const ENTITIES: Record<string, string> = {
  amp: '&',
  lt: '<',
  gt: '>',
  quot: '"',
  apos: "'",
  nbsp: ' ',
  ndash: '–',
  mdash: '—',
  hellip: '…',
  rsquo: '’',
  lsquo: '‘',
  rdquo: '”',
  ldquo: '“',
};

/** Decode the HTML entities scraped text commonly carries (titles included). */
export function decodeEntities(s: string): string {
  return s.replace(/&(#x[0-9a-f]+|#\d+|[a-z]+);/gi, (m, e: string) => {
    if (e[0] === '#') {
      const code = e[1] === 'x' || e[1] === 'X' ? parseInt(e.slice(2), 16) : parseInt(e.slice(1), 10);
      return Number.isFinite(code) && code > 0 && code < 0x110000 ? String.fromCodePoint(code) : m;
    }
    return ENTITIES[e.toLowerCase()] ?? m;
  });
}

/** Visible text of an HTML fragment, whitespace collapsed. */
export function plainText(html: string): string {
  const text = html
    .replace(/<(script|style)[^>]*>[\s\S]*?<\/\1>/gi, ' ')
    .replace(/<br\s*\/?>/gi, ' ')
    .replace(/<\/(p|li|h[1-6]|div|tr)>/gi, ' ')
    .replace(/<[^>]*>/g, ' ');
  return decodeEntities(text).replace(/\s+/g, ' ').trim();
}

/** Cut at a word boundary to at most `max` characters, adding an ellipsis. */
export function truncate(s: string, max: number): string {
  if (s.length <= max) return s;
  const cut = s.slice(0, max - 1);
  const at = cut.lastIndexOf(' ');
  return (at > max * 0.6 ? cut.slice(0, at) : cut).replace(/[\s,.;:–—-]+$/, '') + '…';
}

// ---------------------------------------------------------------------------
// Facts derived from the snapshot
// ---------------------------------------------------------------------------

export function cleanTitle(snap: JobSnapshot): string {
  return decodeEntities(snap.title || '').trim();
}

export function cleanCompany(snap: JobSnapshot): string {
  return decodeEntities(snap.issuing_entity || '').trim();
}

/** The deadline when the source gave one we can parse, else null. */
export function sourceDeadline(snap: JobSnapshot): string | null {
  return resolveDeadlineIso({
    deadline: snap.deadline,
    expires_at: snap.expires_at,
    attributes: snap.attributes ?? null,
  });
}

/**
 * Closed: the source deadline's day has passed. Day-granular, like the
 * client's urgencyForDeadline (a listing is open all of its deadline day),
 * so server status and the page's own "expired" banner agree.
 */
export function isExpired(snap: JobSnapshot, now: number): boolean {
  return urgencyForDeadline(sourceDeadline(snap), now) === 'expired';
}

/**
 * ISO 8601 for JSON-LD. Date-only values and midnight-UTC timestamps (how the
 * API stores date-only source deadlines) mean "through that day", so they end
 * at 23:59:59Z.
 */
export function isoInstant(value: string, endOfDay = false): string | null {
  const ms = Date.parse(value);
  if (Number.isNaN(ms)) return null;
  const d = new Date(ms);
  const dateOnly = /^\d{4}-\d{2}-\d{2}$/.test(value.trim()) || d.toISOString().endsWith('T00:00:00.000Z');
  if (endOfDay && dateOnly) {
    d.setUTCHours(23, 59, 59, 0);
  }
  return d.toISOString().replace('.000Z', 'Z');
}

function countryName(code: string): string {
  try {
    return new Intl.DisplayNames(['en'], { type: 'region' }).of(code.toUpperCase()) ?? code;
  } catch {
    return code;
  }
}

/** "southern_africa" / "east-africa" → "Southern Africa"; real names unchanged. */
export function humanizePlace(value: string | undefined): string | undefined {
  const v = value?.trim();
  if (!v) return undefined;
  if (!/^[a-z0-9]+(?:[_-][a-z0-9]+)+$/.test(v)) return v;
  return v
    .split(/[_-]+/)
    .map((w) => w.charAt(0).toUpperCase() + w.slice(1))
    .join(' ');
}

/** City, region, country with duplicates ("Kenya" region in KE) removed. */
export function locationParts(snap: JobSnapshot): {
  city?: string;
  region?: string;
  country?: string;
  countryName?: string;
} {
  const loc = snap.anchor_location ?? {};
  const country = loc.country?.trim().toUpperCase() || undefined;
  const cName = country && /^[A-Z]{2}$/.test(country) ? countryName(country) : country;
  const city = humanizePlace(loc.city);
  let region = humanizePlace(loc.region);
  if (region && (region.toUpperCase() === country || region.toLowerCase() === cName?.toLowerCase() || region === city)) {
    region = undefined;
  }
  return { city, region, country, countryName: cName };
}

export function placeLine(snap: JobSnapshot): string {
  const { city, region, countryName: c } = locationParts(snap);
  return [city, region, c].filter(Boolean).join(', ');
}

function attr(snap: JobSnapshot, key: string): string | undefined {
  const v = snap.attributes?.[key];
  return typeof v === 'string' && v.trim() ? v.trim() : undefined;
}

// ---------------------------------------------------------------------------
// Head
// ---------------------------------------------------------------------------

export interface PageMeta {
  title: string;
  description: string;
  canonical: string;
  ogTitle: string;
}

export function buildMeta(snap: JobSnapshot, canonical: string): PageMeta {
  const title = cleanTitle(snap);
  const company = cleanCompany(snap);
  const place = placeLine(snap);
  const heading = company ? `${title} at ${company}` : title;
  const lead =
    (snap.kind || 'job') === 'job'
      ? [
          company ? `${company} is hiring` : 'Hiring',
          `${/^[aeiou]/i.test(title) ? 'an' : 'a'} ${title}`,
          place ? `in ${place}` : '',
        ]
          .filter(Boolean)
          .join(' ')
      : [`${kindRoute(snap.kind).singular}: ${title}`, company ? `from ${company}` : '', place ? `in ${place}` : '']
          .filter(Boolean)
          .join(' ');
  const body = plainText(snap.description_html ?? snap.description ?? '');
  return {
    title: `${heading} — ${SITE_NAME}`,
    ogTitle: `${heading} · Stawi`,
    description: truncate(body ? `${lead}. ${body}` : `${lead}.`, 160),
    canonical,
  };
}

/** Tags inserted at the end of <head> (the shell's own copies are removed). */
export function headTags(meta: PageMeta, opts: { noindex: boolean }): string {
  const e = escapeHtml;
  return [
    `<title>${e(meta.title)}</title>`,
    `<meta name="description" content="${e(meta.description)}">`,
    `<link rel="canonical" href="${e(meta.canonical)}">`,
    opts.noindex ? '<meta name="robots" content="noindex">' : '',
    `<meta property="og:type" content="website">`,
    `<meta property="og:site_name" content="${SITE_NAME}">`,
    `<meta property="og:title" content="${e(meta.ogTitle)}">`,
    `<meta property="og:description" content="${e(meta.description)}">`,
    `<meta property="og:url" content="${e(meta.canonical)}">`,
    `<meta name="twitter:card" content="summary">`,
    `<meta name="twitter:title" content="${e(meta.ogTitle)}">`,
    `<meta name="twitter:description" content="${e(meta.description)}">`,
  ]
    .filter(Boolean)
    .join('');
}

// ---------------------------------------------------------------------------
// JSON-LD
// ---------------------------------------------------------------------------

const SALARY_UNIT: Record<string, string> = {
  hour: 'HOUR',
  hourly: 'HOUR',
  day: 'DAY',
  daily: 'DAY',
  week: 'WEEK',
  weekly: 'WEEK',
  month: 'MONTH',
  monthly: 'MONTH',
  year: 'YEAR',
  yearly: 'YEAR',
  annual: 'YEAR',
  annually: 'YEAR',
};

/**
 * schema.org JobPosting per Google's job-posting guidelines, or null when a
 * required property (title, description, datePosted, hiringOrganization) is
 * missing. validThrough only when the source gave a future deadline.
 */
export function buildJobPosting(
  snap: JobSnapshot,
  opts: { url: string; descriptionHtml: string; now: number; siteUrl: string }
): Record<string, unknown> | null {
  const title = cleanTitle(snap);
  const company = cleanCompany(snap);
  const posted = snap.posted_at ? isoInstant(snap.posted_at) : null;
  if (!title || !company || !posted || !opts.descriptionHtml.trim()) return null;
  const { city, region, country, countryName: cName } = locationParts(snap);
  // Google requires jobLocation unless the job is fully remote.
  if (!city && !region && !country && !snap.remote) return null;

  const ld: Record<string, unknown> = {
    '@context': 'https://schema.org',
    '@type': 'JobPosting',
    title,
    description: opts.descriptionHtml,
    datePosted: posted,
    url: opts.url,
    identifier: { '@type': 'PropertyValue', name: SITE_NAME, value: snap.id || snap.slug },
    hiringOrganization: { '@type': 'Organization', name: company },
    directApply: false,
  };

  const dl = sourceDeadline(snap);
  const through = dl ? isoInstant(dl, true) : null;
  if (through && !isExpired(snap, opts.now) && Date.parse(through) > Date.parse(posted)) {
    ld.validThrough = through;
  }

  const emp = schemaOrgEmploymentType(attr(snap, 'employment_type'));
  if (emp) ld.employmentType = emp;

  const logo = attr(snap, 'logo_url');
  if (logo && /^https:\/\//.test(logo)) {
    (ld.hiringOrganization as Record<string, unknown>).logo = logo;
  }

  if (city || region || country) {
    const address: Record<string, unknown> = { '@type': 'PostalAddress' };
    if (city) address.addressLocality = city;
    if (region) address.addressRegion = region;
    if (country) address.addressCountry = country;
    ld.jobLocation = { '@type': 'Place', address };
  }
  if (snap.remote) {
    ld.jobLocationType = 'TELECOMMUTE';
    if (country) ld.applicantLocationRequirements = { '@type': 'Country', name: cName ?? country };
  }

  const min = Number(snap.amount_min) || 0;
  const max = Number(snap.amount_max) || 0;
  const currency = (snap.currency || '').trim().toUpperCase();
  if ((min > 0 || max > 0) && /^[A-Z]{3}$/.test(currency)) {
    const unit = SALARY_UNIT[(attr(snap, 'salary_period') ?? 'year').toLowerCase()] ?? 'YEAR';
    const value: Record<string, unknown> = { '@type': 'QuantitativeValue', unitText: unit };
    if (min > 0 && max > 0 && max !== min) {
      value.minValue = Math.min(min, max);
      value.maxValue = Math.max(min, max);
    } else {
      value.value = max || min;
    }
    ld.baseSalary = { '@type': 'MonetaryAmount', currency, value };
  }

  if (snap.apply_url && /^https?:\/\//i.test(snap.apply_url)) {
    // Applications happen on the employer's (or board's) site.
    ld.potentialAction = {
      '@type': 'ApplyAction',
      target: { '@type': 'EntryPoint', url: snap.apply_url },
    };
  }
  return ld;
}

export function buildBreadcrumbs(
  siteUrl: string,
  title: string,
  url: string,
  kind = 'job'
): Record<string, unknown> {
  const route = kindRoute(kind);
  return {
    '@context': 'https://schema.org',
    '@type': 'BreadcrumbList',
    itemListElement: [
      { '@type': 'ListItem', position: 1, name: 'Home', item: `${siteUrl}/` },
      { '@type': 'ListItem', position: 2, name: route.plural, item: `${siteUrl}/${route.prefix}/` },
      { '@type': 'ListItem', position: 3, name: title, item: url },
    ],
  };
}

// ---------------------------------------------------------------------------
// Article markup (mirrors OpportunityDetail for kind=job, signed out)
// ---------------------------------------------------------------------------

const BRIEFCASE =
  '<span class="inline-flex items-center justify-center" aria-hidden="true"><svg fill="none" viewBox="0 0 24 24" stroke-width="1.5" stroke="currentColor" width="12" height="12"><path stroke-linecap="round" stroke-linejoin="round" d="M20.25 14.15v4.25c0 1.094-.787 2.036-1.872 2.18-2.087.277-4.216.42-6.378.42s-4.291-.143-6.378-.42c-1.085-.144-1.872-1.086-1.872-2.18v-4.25m16.5 0a2.18 2.18 0 0 0 .75-1.661V8.706c0-1.081-.768-2.015-1.837-2.175a48.114 48.114 0 0 0-3.413-.387m4.5 8.006c-.194.165-.42.295-.673.38A23.978 23.978 0 0 1 12 15.75c-2.648 0-5.195-.429-7.577-1.22a2.016 2.016 0 0 1-.673-.38m0 0A2.18 2.18 0 0 1 3 12.489V8.706c0-1.081.768-2.015 1.837-2.175a48.111 48.111 0 0 1 3.413-.387m0 0V5.25A2.25 2.25 0 0 1 10.5 3h3a2.25 2.25 0 0 1 2.25 2.25v.894m0 0a47.65 47.65 0 0 0-4.5 0"/></svg></span>';

const KIND_ICON_PATHS: Record<string, string[]> = {
  scholarship: [
    'M4.26 10.147a60.438 60.438 0 0 0-.491 6.347A48.62 48.62 0 0 1 12 20.904a48.62 48.62 0 0 1 8.232-4.41 60.46 60.46 0 0 0-.491-6.347m-15.482 0a50.636 50.636 0 0 0-2.658-.813A59.906 59.906 0 0 1 12 3.493a59.903 59.903 0 0 1 10.399 5.84c-.896.248-1.783.52-2.658.814m-15.482 0A50.717 50.717 0 0 1 12 13.489a50.702 50.702 0 0 1 7.74-3.342',
  ],
  tender: [
    'M9 12h6m-6 4h6m2 5H7a2 2 0 0 1-2-2V5a2 2 0 0 1 2-2h5.586a1 1 0 0 1 .707.293l5.414 5.414a1 1 0 0 1 .293.707V19a2 2 0 0 1-2 2Z',
  ],
  deal: [
    'M9.568 3H5.25A2.25 2.25 0 0 0 3 5.25v4.318c0 .597.237 1.17.659 1.591l9.581 9.581c.699.699 1.78.872 2.607.33a18.095 18.095 0 0 0 5.223-5.223c.542-.827.369-1.908-.33-2.607L11.16 3.66A2.25 2.25 0 0 0 9.568 3Z',
    'M6 6h.008v.008H6V6Z',
  ],
  funding: [
    'M12 6v12m-3-2.818.879.659c1.171.879 3.07.879 4.242 0 1.172-.879 1.172-2.303 0-3.182C13.536 12.219 12.768 12 12 12c-.725 0-1.45-.22-2.003-.659-1.106-.879-1.106-2.303 0-3.182s2.9-.879 4.006 0l.415.33M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z',
  ],
};

function kindIcon(kind: string): string {
  const paths = KIND_ICON_PATHS[kind];
  if (!paths) return BRIEFCASE;
  return `<span class="inline-flex items-center justify-center" aria-hidden="true"><svg fill="none" viewBox="0 0 24 24" stroke-width="1.5" stroke="currentColor" width="12" height="12">${paths
    .map((d) => `<path stroke-linecap="round" stroke-linejoin="round" d="${d}"/>`)
    .join('')}</svg></span>`;
}

const APPLY_LABEL: Record<string, string> = { deal: 'Redeem now', tender: 'Submit bid' };
const EXPIRED_TEXT: Record<string, string> = {
  job: 'This job is no longer accepting applications.',
  scholarship: 'This scholarship is closed.',
  tender: 'This tender is closed.',
  deal: 'This deal has expired.',
  funding: 'This funding call is closed.',
};

const SHARE_ICON =
  '<svg class="mr-1.5 h-4 w-4" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true"><path stroke-linecap="round" stroke-linejoin="round" stroke-width="2" d="M8.684 13.342C8.886 12.938 9 12.482 9 12c0-.482-.114-.938-.316-1.342m0 2.684a3 3 0 110-2.684m0 2.684l6.632 3.316m-6.632-6l6.632-3.316m0 0a3 3 0 105.367-2.684 3 3 0 00-5.367 2.684zm0 9.316a3 3 0 105.368 2.684 3 3 0 00-5.368-2.684z"/></svg>';

const EXTERNAL_ICON =
  '<svg class="ml-1.5 h-4 w-4" viewBox="0 0 20 20" fill="currentColor" aria-hidden="true"><path d="M11 3a1 1 0 100 2h2.586l-6.293 6.293a1 1 0 101.414 1.414L15 6.414V9a1 1 0 102 0V4a1 1 0 00-1-1h-5z"/><path d="M5 5a2 2 0 00-2 2v8a2 2 0 002 2h8a2 2 0 002-2v-3a1 1 0 10-2 0v3H5V7h3a1 1 0 100-2H5z"/></svg>';

function money(snap: JobSnapshot): string {
  const min = Number(snap.amount_min) || 0;
  const max = Number(snap.amount_max) || 0;
  const cur = (snap.currency || '').trim();
  if (!cur || (!min && !max)) return '';
  const f = (n: number) => n.toLocaleString('en-US');
  const period = attr(snap, 'salary_period') ?? 'year';
  const range = min && max && min !== max ? `${f(min)}–${f(max)}` : f(max || min);
  return `${cur} ${range}/${period}`;
}

/**
 * The job article, wrapped like OpportunityDetail's root. `descriptionHtml`
 * must already be sanitised (sanitizeDescription).
 */
export function renderArticle(snap: JobSnapshot, descriptionHtml: string, now: number): string {
  const e = escapeHtml;
  const title = cleanTitle(snap);
  const company = cleanCompany(snap);
  const { city, region, countryName: cName } = locationParts(snap);
  const expired = isExpired(snap, now);
  const date = primaryDate({
    deadline: snap.deadline,
    expires_at: snap.expires_at,
    posted_at: snap.posted_at,
    kind: snap.kind,
    attributes: snap.attributes ?? null,
    now,
  });
  const route = kindRoute(snap.kind);
  const loginHref = `/login/?next=${encodeURIComponent(`/${route.prefix}/${snap.slug}/?apply=1`)}`;
  const emp = employmentTypeLabel(attr(snap, 'employment_type'));
  const sen = seniorityLabel(attr(snap, 'seniority'));
  const pay = money(snap);
  const logo = attr(snap, 'logo_url');
  const initial = (company || '?').slice(0, 1).toUpperCase();

  const postedOk = !!snap.posted_at && !Number.isNaN(Date.parse(snap.posted_at));
  // Mirrors DeadlineDate with showNoDeadline: no deadline → say so.
  const dateHtml = date.source !== 'deadline'
    ? `<span class="inline-flex flex-col items-start gap-0.5 text-sm"><span class="whitespace-nowrap text-sm text-secondary" data-date-source="none">No deadline listed</span>${
        postedOk ? `<span class="text-xs text-secondary">Posted ${e(ago(snap.posted_at!, now))}</span>` : ''
      }</span>`
    : date.iso
    ? (() => {
        const primary = `<time datetime="${e(date.iso.slice(0, 10))}" title="${e(date.title)}" class="whitespace-nowrap tabular-nums text-sm ${e(date.toneClass)}" data-date-source="${date.source}">${e(date.label)}</time>`;
        if (date.source === 'deadline' && snap.posted_at && !Number.isNaN(Date.parse(snap.posted_at))) {
          return `<span class="inline-flex flex-col items-start gap-0.5 text-sm">${primary}<span class="text-xs text-secondary">Posted ${e(ago(snap.posted_at, now))}</span></span>`;
        }
        return primary;
      })()
    : '';

  return [
    '<div class="mx-auto min-h-[100svh] max-w-7xl px-4 py-8 sm:px-6 lg:px-8" data-ssr="job">',
    '<div class="flex flex-col gap-8 xl:flex-row xl:items-start xl:gap-8 xl:gap-x-12">',
    '<article class="min-w-0 flex-1 xl:max-w-3xl xl:pr-2">',
    `<nav aria-label="Breadcrumb" class="text-sm text-secondary"><a href="/" class="hover:text-main">Home</a><span class="mx-1.5">/</span><a href="/${route.prefix}/" class="hover:text-main">${route.plural}</a></nav>`,
    expired
      ? `<div class="mt-4 rounded-md border border-amber-300 bg-amber-50 px-4 py-2 text-sm text-amber-900" role="status">${e(EXPIRED_TEXT[route.kind] ?? EXPIRED_TEXT.job!)}</div>`
      : '',
    '<header class="mt-4 flex items-start gap-4">',
    logo && /^https:\/\//.test(logo)
      ? `<img src="${e(logo)}" alt="${e(company)} logo" class="h-14 w-14 shrink-0 rounded-lg border border-muted object-contain bg-surface" width="56" height="56">`
      : `<div class="flex h-14 w-14 shrink-0 items-center justify-center rounded bg-surface-muted text-xl font-semibold text-main" aria-hidden="true">${e(initial)}</div>`,
    '<div class="min-w-0 flex-1">',
    '<div class="flex flex-wrap items-center gap-x-3 gap-y-1">',
    `<h1 class="break-words text-2xl font-bold text-main [overflow-wrap:anywhere] sm:text-3xl">${e(title)}</h1>`,
    `<span class="inline-flex items-center gap-1.5 rounded-full bg-surface-muted px-3 py-1 text-xs font-medium text-secondary">${kindIcon(route.kind)}${route.plural}</span>`,
    '</div>',
    `<p class="mt-1 text-sm text-main"><span class="font-medium">${e(company)}</span></p>`,
    '<div class="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-secondary">',
    city ? `<span>${e(city)}</span>` : '',
    region ? `<span>${e(region)}</span>` : '',
    cName ? `<span>${e(cName)}</span>` : '',
    snap.remote ? '<span class="rounded-full bg-surface-muted px-2 py-0.5 text-xs">Remote</span>' : '',
    dateHtml,
    '</div>',
    '<div class="mt-4 flex flex-wrap items-center gap-3">',
    !expired && snap.apply_url
      ? `<a href="${e(loginHref)}" class="btn-primary" rel="nofollow">${APPLY_LABEL[route.kind] ?? 'Apply now'}${EXTERNAL_ICON}</a>`
      : '',
    `<button type="button" class="inline-flex items-center rounded-md border border-muted bg-surface px-4 py-2 text-sm font-medium text-secondary hover:bg-surface-muted">${SHARE_ICON}Copy link</button>`,
    '</div>',
    '</div>',
    '</header>',
    // JobBody always renders this row (even empty), so the SSR does too.
    '<div class="mt-3 flex flex-wrap items-center gap-x-3 gap-y-1 text-sm text-secondary">',
    emp ? `<span class="rounded-full bg-surface-muted px-2 py-0.5 text-xs">${e(emp)}</span>` : '',
    sen ? `<span class="rounded-full bg-surface-muted px-2 py-0.5 text-xs">${e(sen)}</span>` : '',
    pay ? `<span class="font-medium text-accent-700 dark:text-accent-400">${e(pay)}</span>` : '',
    '</div>',
    `<section class="prose prose-slate mt-8 max-w-none dark:prose-invert" aria-label="${route.kind === 'job' ? 'Job description' : 'Description'}">${descriptionHtml}</section>`,
    '</article>',
    '</div>',
    '</div>',
  ].join('');
}

function ago(iso: string, now: number): string {
  const diff = Math.max(0, now - Date.parse(iso));
  const mins = Math.floor(diff / 60_000);
  if (mins < 1) return 'just now';
  if (mins < 60) return `${mins} min ago`;
  const hrs = Math.floor(mins / 60);
  if (hrs < 24) return `${hrs}h ago`;
  const days = Math.floor(hrs / 24);
  if (days < 30) return `${days}d ago`;
  return new Date(iso).toLocaleDateString('en-US');
}
