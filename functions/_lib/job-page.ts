// Pure builders for the server-rendered listing pages (jobs and the other
// listing types): head tags, JobPosting
// JSON-LD and the article markup. No Workers APIs here, so the unit tests
// (ui/e2e/unit) run them under Node. The article markup mirrors what
// ui/app/src/components/OpportunityDetail.tsx renders for a job. For a job
// the island keeps it and only fills its data-slot elements (enhance mode,
// ui/app/src/ssr/mount.tsx), so keep the two in step; other listing types'
// islands replace it without moving anything (no layout shift).

import { daysUntil, isClosed, isDateOnly, resolveDeadlineIso, timeLeftText } from '../../ui/app/src/utils/deadline';
import {
  employmentTypeLabel,
  schemaOrgEmploymentType,
  seniorityLabel,
} from '../../ui/app/src/utils/labels';
import { kindRoute } from '../../ui/app/src/utils/opportunityHref';
import { countryJobsHref } from '../../ui/app/src/utils/countryPage';
import {
  applyHost,
  countryName as listingCountryName,
  displayTitle,
  monogram,
  rowDate,
  safeExternalUrl,
  shortDate,
  sourceCredit,
} from '../../ui/app/src/utils/listing';
import { categoryLabel } from '../../ui/app/src/utils/format';
import { appliesInSite, isPostListing, posterLine, startLine } from '../../ui/app/src/utils/postListing';
import { applyCopy } from '../../ui/app/src/apply/copy';

import brand from '../../ui/data/brand.json';

/** Product name, from the one brand config (ui/data/brand.json). */
export const SITE_NAME: string = brand.name;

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
  /** Credit the listing's source requires on its page (RemoteOK, Jobicy). */
  source_credit?: { name: string; url: string };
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
 * Closed, by the rule the island and the list rows use too (isClosed): a
 * date-only deadline is open through that UTC day, one with a time of day
 * closes at that instant.
 */
export function isExpired(snap: JobSnapshot, now: number): boolean {
  return isClosed(sourceDeadline(snap), now);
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
  if (endOfDay && isDateOnly(value)) {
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

/** Labour-market bucket ids older ingest stored as a region (pkg/locale). */
const GEO_BUCKETS = new Set(['east_africa', 'west_africa', 'southern_africa', 'north_africa', 'central_africa', 'north_america', 'latin_america', 'western_europe', 'northern_europe', 'southern_europe', 'eastern_europe', 'middle_east', 'south_asia', 'southeast_asia', 'east_asia', 'central_asia', 'oceania', 'europe', 'americas', 'asia', 'africa', 'unknown']);

/** A labour-market bucket ("southern_africa", "east-africa"): not a place. */
function isGeoBucket(value: string): boolean {
  return GEO_BUCKETS.has(value.trim().replace(/-/g, '_'));
}

/**
 * A stored region that is no place to show: a labour-market bucket or a
 * bare subdivision code ("09", "GP", "C", "ESYE21"; upper-case: "Oyo" is a
 * name). The API names known
 * codes; the rest mean nothing to a reader.
 */
function notARegion(value: string): boolean {
  const v = value.trim();
  return isGeoBucket(v) || /^[A-Z0-9]{1,3}$/.test(v) || (/^[A-Z0-9]{1,8}$/.test(v) && /\d/.test(v));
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
  const city = loc.city && !isGeoBucket(loc.city) ? humanizePlace(loc.city) : undefined;
  let region = loc.region && !notARegion(loc.region) ? humanizePlace(loc.region) : undefined;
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
  /** Absolute URL of the share image (brand.ogImage on the canonical origin). */
  image: string;
}

/** Search results cut titles at about 60 characters; keep ours inside that. */
export const TITLE_MAX = 60;
/** And descriptions at about 155. */
export const DESCRIPTION_MAX = 155;

/**
 * "<title> at <company> · <brand>" when it fits, else without the company,
 * else the title shortened on a word boundary. Never cut the brand.
 */
export function seoTitle(title: string, company: string, kind: string): string {
  const suffix = ` · ${SITE_NAME}`;
  const full = (kind || 'job') === 'job' && company ? `${title} at ${company}` : title;
  for (const head of [full, title]) {
    if (head && head.length + suffix.length <= TITLE_MAX) return head + suffix;
  }
  return truncate(title, TITLE_MAX - suffix.length) + suffix;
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
  const body = plainText(snap.description_html || snap.description || '');
  let origin = '';
  try {
    origin = new URL(canonical).origin;
  } catch {
    /* relative canonical in tests: image stays root-relative */
  }
  return {
    title: seoTitle(title, company, snap.kind),
    ogTitle: `${heading} · ${SITE_NAME}`,
    description: truncate(body ? `${lead}. ${body}` : `${lead}.`, DESCRIPTION_MAX),
    canonical,
    image: `${origin}${brand.ogImage}`,
  };
}

/** Tags inserted at the end of <head> (the shell's own copies are removed). */
export function headTags(meta: PageMeta, opts: { noindex: boolean }): string {
  const e = escapeHtml;
  return [
    `<title>${e(meta.title)}</title>`,
    `<meta name="description" content="${e(meta.description)}">`,
    // A closed listing (410) is not canonical anywhere: noindex alone.
    opts.noindex ? '<meta name="robots" content="noindex">' : `<link rel="canonical" href="${e(meta.canonical)}">`,
    `<meta property="og:type" content="website">`,
    `<meta property="og:site_name" content="${e(SITE_NAME)}">`,
    `<meta property="og:title" content="${e(meta.ogTitle)}">`,
    `<meta property="og:description" content="${e(meta.description)}">`,
    `<meta property="og:url" content="${e(meta.canonical)}">`,
    `<meta property="og:image" content="${e(meta.image)}">`,
    '<meta property="og:image:width" content="1200">',
    '<meta property="og:image:height" content="630">',
    `<meta property="og:image:alt" content="${e(`${SITE_NAME}: ${brand.tagline}`)}">`,
    `<meta name="twitter:card" content="summary_large_image">`,
    `<meta name="twitter:title" content="${e(meta.ogTitle)}">`,
    `<meta name="twitter:description" content="${e(meta.description)}">`,
    `<meta name="twitter:image" content="${e(meta.image)}">`,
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
 * Sources whose terms forbid passing their listings on to other boards and
 * search engines "including through feeds or JobPosting structured data"
 * (Himalayas' API terms). Their listings are shown and link back, but carry
 * no JobPosting JSON-LD and stay out of the sitemap feed (the API's
 * redistributablePred in apps/api/cmd/sitemap.go).
 *
 * The source stamps its terms on the listing at ingest, from its own base
 * URL (attributes.source_terms = "no_redistribution",
 * pkg/crawlpolicy/source_terms.go), so the guard does not depend on where the
 * apply URL points. Rows ingested before the stamp are recognised by an
 * apply URL on the source until a re-crawl stamps them.
 */
export const NO_REDISTRIBUTION_HOSTS: readonly string[] = ['himalayas.app'];

/** The source-terms value that forbids redistribution. */
export const SOURCE_TERMS_NO_REDISTRIBUTION = 'no_redistribution';

/** Whether the listing's source forbids redistributing it as structured data. */
export function redistributionForbidden(snap: {
  apply_url?: string;
  attributes?: Record<string, unknown>;
  redistribution_forbidden?: boolean;
}): boolean {
  if (snap.redistribution_forbidden === true) return true;
  if (snap.attributes?.source_terms === SOURCE_TERMS_NO_REDISTRIBUTION) return true;
  if (typeof snap.apply_url !== 'string' || !snap.apply_url) return false;
  let host: string;
  try {
    host = new URL(snap.apply_url).hostname.toLowerCase().replace(/\.$/, '');
  } catch {
    return false;
  }
  return NO_REDISTRIBUTION_HOSTS.some((d) => host === d || host.endsWith('.' + d));
}

/**
 * schema.org JobPosting per Google's job-posting guidelines, or null when a
 * required property (title, description, datePosted, hiringOrganization) is
 * missing. validThrough only when the source gave a future deadline.
 */
export function buildJobPosting(
  snap: JobSnapshot,
  opts: { url: string; descriptionHtml: string; now: number; siteUrl: string }
): Record<string, unknown> | null {
  if (redistributionForbidden(snap)) return null;
  // A household's post names no hiring organisation, which Google requires:
  // no JobPosting (and so nothing to leak about the poster).
  if (isPostListing(snap) && attr(snap, 'poster') === 'household') return null;
  const title = cleanTitle(snap);
  const company = cleanCompany(snap);
  const posted = snap.posted_at ? isoInstant(snap.posted_at) : null;
  if (!title || !company || !posted || !opts.descriptionHtml.trim()) return null;
  const { city, region, country, countryName: cName } = locationParts(snap);
  // Google requires jobLocation, or for a fully remote job
  // applicantLocationRequirements (a country). With neither, no JobPosting.
  if (!city && !region && !country) return null;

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

  const org = ld.hiringOrganization as Record<string, unknown>;
  const logo = attr(snap, 'logo_url');
  if (logo && /^https:\/\//.test(logo)) {
    org.logo = logo;
  }
  const companyWebsite = safeExternalUrl(attr(snap, 'company_website'));
  if (companyWebsite) {
    org.sameAs = companyWebsite;
  }
  const companyDescription = attr(snap, 'company_profile');
  if (companyDescription) {
    org.description = companyDescription;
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
  // unitText is required inside the value: no salary when the period is unknown.
  const unit = SALARY_UNIT[(attr(snap, 'salary_period') ?? '').toLowerCase()];
  if ((min > 0 || max > 0) && /^[A-Z]{3}$/.test(currency) && unit) {
    const value: Record<string, unknown> = { '@type': 'QuantitativeValue', unitText: unit };
    if (min > 0 && max > 0 && max !== min) {
      value.minValue = Math.min(min, max);
      value.maxValue = Math.max(min, max);
    } else {
      value.value = max || min;
    }
    ld.baseSalary = { '@type': 'MonetaryAmount', currency, value };
  }

  if (!isPostListing(snap) && snap.apply_url && /^https?:\/\//i.test(snap.apply_url)) {
    // Applications happen on the employer's (or board's) site.
    ld.potentialAction = {
      '@type': 'ApplyAction',
      target: { '@type': 'EntryPoint', url: snap.apply_url },
    };
  }
  return ld;
}

/**
 * The trail between Home and the listing, as [path, label]: the kind, then
 * (jobs) the country and the first category. The visible breadcrumbs and the
 * BreadcrumbList JSON-LD both use it, so they always agree. A country links to
 * its /l/<cc>/ page only when that page exists (countryJobsHref).
 */
export function breadcrumbTrail(
  snap: Pick<JobSnapshot, 'anchor_location' | 'categories'> | undefined,
  kind = 'job'
): [string, string][] {
  const route = kindRoute(kind);
  const crumbs: [string, string][] = [[`/${route.prefix}/`, route.plural]];
  const country = snap?.anchor_location?.country;
  const category = snap?.categories?.[0];
  if (route.kind === 'job' && country && /^[A-Za-z]{2}$/.test(country)) {
    crumbs.push([countryJobsHref(country), listingCountryName(country)]);
  }
  if (route.kind === 'job' && category) {
    crumbs.push([`/categories/${encodeURIComponent(category)}/`, categoryLabel(category)]);
  }
  return crumbs;
}

export function buildBreadcrumbs(
  siteUrl: string,
  title: string,
  url: string,
  kind = 'job',
  snap?: Pick<JobSnapshot, 'anchor_location' | 'categories'>
): Record<string, unknown> {
  const items = [
    ['/', 'Home'],
    ...breadcrumbTrail(snap, kind),
  ].map(([path, name], i) => ({ '@type': 'ListItem', position: i + 1, name, item: `${siteUrl}${path}` }));
  items.push({ '@type': 'ListItem', position: items.length + 1, name: title, item: url });
  return {
    '@context': 'https://schema.org',
    '@type': 'BreadcrumbList',
    itemListElement: items,
  };
}

// ---------------------------------------------------------------------------
// Article markup (mirrors OpportunityDetail for kind=job, signed out)
// ---------------------------------------------------------------------------

const APPLY_VERB: Record<string, string> = { deal: 'Get the deal', tender: 'Bid' };
const EXPIRED_TEXT: Record<string, string> = {
  job: 'This job is no longer accepting applications.',
  scholarship: 'This scholarship is closed.',
  tender: 'This tender is closed.',
  deal: 'This deal has expired.',
  funding: 'This funding call is closed.',
};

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

/** True when the employer passed the ATS verification checks (public flag). */
export function verifiedEmployer(snap: JobSnapshot): boolean {
  return snap.attributes?.employer_verified === true;
}

/**
 * The verified-employer badge shown next to the employer on a job page.
 * The React island mirrors the same element and attrs.
 */
function verifiedEmployerBadgeHtml(esc: (s: string) => string): string {
  return (
    '<span class="tag-brand" data-testid="verified-employer-badge" title="Stawi CV verified this employer\'s contact, company website and listing history.">' +
    `<span aria-hidden="true">✓</span>${esc('Verified employer')}</span>`
  );
}

/**
 * The company brand block rendered under the job header (logo/website/
 * description/industry/location from the employer's company profile). The
 * React island mirrors the same markup from OpportunityDetail.
 */
function companyAboutHtml(snap: JobSnapshot, company: string, esc: (s: string) => string): string {
  const description = attr(snap, 'company_profile');
  const website = safeExternalUrl(attr(snap, 'company_website'));
  const industry = attr(snap, 'company_industry');
  const country = attr(snap, 'company_country');
  const city = attr(snap, 'company_city');
  const place = [city, country ? countryName(country) : ''].filter(Boolean).join(', ');
  const meta = [industry, place].filter(Boolean).join(' · ');
  if (!company || (!description && !website && !meta)) return '';
  let host = '';
  if (website) {
    try {
      host = new URL(website).hostname.replace(/^www\./, '');
    } catch {
      host = '';
    }
  }
  return [
    '<section class="mt-6 rounded-leaf border border-muted bg-surface-muted p-4 sm:p-5" aria-label="About the company" data-testid="about-company">',
    `<h2 class="text-base font-semibold text-main">About ${esc(company)}</h2>`,
    meta ? `<p class="mt-1 text-sm text-secondary">${esc(meta)}</p>` : '',
    description ? `<p class="mt-3 whitespace-pre-line text-main">${esc(description)}</p>` : '',
    website && host
      ? `<a href="${esc(website)}" target="_blank" rel="nofollow noopener noreferrer" class="link mt-3 inline-block text-sm font-semibold">Visit ${esc(host)}</a>`
      : '',
    '</section>',
  ].join('');
}

/**
 * The job article, wrapped like OpportunityDetail's root. `descriptionHtml`
 * must already be sanitised (sanitizeDescription).
 */
/**
 * The article the job page island renders first (OpportunityDetail.tsx),
 * as static HTML: same boxes and classes, so React replacing it moves
 * nothing (CLS) and crawlers read the whole listing without JS.
 */
export function renderArticle(snap: JobSnapshot, descriptionHtml: string, now: number): string {
  const e = escapeHtml;
  const title = displayTitle(cleanTitle(snap));
  const company = cleanCompany(snap);
  const { city, region, countryName: cName } = locationParts(snap);
  const expired = isExpired(snap, now);
  const route = kindRoute(snap.kind);
  const emp = employmentTypeLabel(attr(snap, 'employment_type'));
  const sen = seniorityLabel(attr(snap, 'seniority'));
  const pay = money(snap);
  const logo = attr(snap, 'logo_url');
  const host = applyHost(snap.apply_url);
  const verb = APPLY_VERB[route.kind] ?? 'Apply';
  const applyLabel = host ? `${verb} on ${host}` : 'Apply now';
  const place = [city, region, cName].filter(Boolean).join(', ');
  const deadline = sourceDeadline(snap);

  const facts: [string, string][] = [];
  const where = [place, snap.remote ? 'Remote' : ''].filter(Boolean).join(' · ');
  if (where) facts.push(['Location', where]);
  if (route.kind === 'job') {
    if (emp) facts.push(['Job type', emp]);
    if (sen) facts.push(['Level', sen]);
    facts.push(['Pay', pay || 'Not stated']);
    if (isPostListing(snap)) facts.push(['Start', startLine(snap)]);
  } else if (pay) {
    facts.push(['Value', pay]);
  }

  const posted = rowDate(null, snap.posted_at ?? null, now)?.label ?? '';
  let timeline = posted ? `<p class="meta mt-6">${e(posted)}</p>` : '';
  if (deadline) {
    const left = daysUntil(deadline, now);
    if (left !== null) {
      const leftText = timeLeftText(deadline, now);
      // How much of the posted → closes window is gone (OpportunityDetail's Timeline).
      const start = snap.posted_at ? Date.parse(snap.posted_at) : NaN;
      const end = Date.parse(deadline);
      const pct =
        Number.isFinite(start) && end > start ? Math.min(100, Math.max(2, ((now - start) / (end - start)) * 100)) : null;
      timeline =
        `<div class="mt-7 max-w-xl" role="group" aria-label="${e([posted, leftText, `closes ${shortDate(deadline, now)}`].filter(Boolean).join(', '))}">` +
        (pct === null
          ? ''
          : '<div class="relative h-2.5 rounded-full bg-surface-muted ring-1 ring-inset ring-muted" aria-hidden="true">' +
            `<div class="absolute inset-y-0 left-0 rounded-full bg-brand" style="width:${pct}%"></div>` +
            `<div class="absolute -top-[7px] h-6 w-6 -translate-x-1/2 rounded-leaf-sm bg-millet ring-[3px] ring-page" style="left:${pct}%"></div>` +
            '</div>') +
        `<div class="mt-3 flex justify-between gap-3 text-sm text-secondary" aria-hidden="true"><span>${e(posted)}</span>` +
        `<span class="${left <= 3 ? 'font-semibold text-warning-ink' : 'font-semibold text-main'}">${e(leftText)}</span>` +
        `<span>Closes <b class="text-main">${e(shortDate(deadline, now))}</b></span></div></div>`;
    }
  }

  // Hire jobs and free posts are applied to here (#apply), never outside.
  const inSite = appliesInSite(snap);
  // Everyone else goes straight to the employer's or board's listing; no
  // sign-in first. The server cannot know the session, so it draws the
  // signed-out line under the link; the island drops it for a signed-in
  // visitor (OpportunityDetail ApplySavePrompt).
  const applyUrl = !inSite && !expired ? safeExternalUrl(snap.apply_url) : null;
  const applyBtn = (cls: string, promptCls: string) =>
    inSite && !expired
      ? `<a href="#apply" class="${cls}" data-testid="apply-in-site">${e(applyCopy('cta.apply'))}</a>`
      : applyUrl
      ? `<a href="${e(applyUrl)}" target="_blank" rel="nofollow noopener noreferrer" class="${cls}" data-testid="apply-button"><span class="min-w-0 break-words">${e(applyLabel)}</span><span class="sr-only"> (opens in a new tab)</span></a>` +
        applySavePromptHtml(`/${route.prefix}/${snap.slug}/`, promptCls)
      : `<a href="/${route.prefix}/" class="${cls}">Browse open ${e(route.plural.toLowerCase())}</a>`;

  return [
    // data-enhance: the job island keeps this article (the LCP heading is
    // never repainted) and only adds the interactive parts into the slots.
    // Other listing types' islands render richer bodies and replace it.
    `<div class="container-page min-h-screen pb-32 pt-6 sm:pt-10 lg:pb-10" data-ssr="job"${route.kind === 'job' ? ' data-enhance' : ''}>`,
    '<div class="grid gap-10 lg:grid-cols-[minmax(0,1fr)_22rem] lg:gap-16">',
    '<article class="min-w-0">',
    breadcrumbsHtml(snap, route),
    expired ? `<p class="callout-warn mt-5" role="status">${e(EXPIRED_TEXT[route.kind] ?? EXPIRED_TEXT.job!)}</p>` : '',
    '<header class="mt-6">',
    // An informal ad may name no employer: no "?" tile, no empty name.
    company
      ? [
          '<div class="flex flex-wrap items-center gap-x-3 gap-y-2 text-lg font-semibold text-main">',
          '<div class="flex items-center gap-3">',
          logo && /^https:\/\//.test(logo)
            ? `<img src="${e(logo)}" alt="" width="48" height="48" class="h-12 w-12 shrink-0 rounded-leaf-sm border border-muted bg-surface object-contain">`
            : `<span class="grid h-12 w-12 shrink-0 place-items-center rounded-leaf-sm bg-surface-muted text-lg font-bold text-brand-ink" aria-hidden="true">${e(monogram(company))}</span>`,
          `<span class="min-w-0 break-words">${e(company)}</span>`,
          '</div>',
          verifiedEmployer(snap) ? verifiedEmployerBadgeHtml(e) : '',
          '</div>',
        ].join('')
      : '',
    `<h1 class="mt-4 break-words text-4xl [overflow-wrap:anywhere] sm:text-5xl">${e(title)}</h1>`,
    facts.length
      ? `<dl class="mt-6 grid grid-cols-2 gap-x-6 gap-y-4 sm:flex sm:flex-wrap sm:gap-x-10" data-testid="job-facts">${facts
          .map(([k, v]) => `<div class="min-w-0"><dt class="text-sm font-semibold text-secondary">${e(k)}</dt><dd class="mt-0.5 break-words font-semibold text-main">${e(v)}</dd></div>`)
          .join('')}</dl>`
      : '',
    `<div data-slot="timeline">${timeline}</div>`,
    '</header>',
    companyAboutHtml(snap, company, e),
    route.kind === 'job' ? skillsHtml(snap) : '',
    `<section class="prose-job mt-8" aria-label="${route.kind === 'job' ? 'Job description' : 'Description'}">${promoteSectionHeadingsHtml(descriptionHtml)}</section>`,
    // A Hire job's or free post's apply panel; the island portals the live
    // panel here.
    inSite ? `<div data-slot="apply">${applyPanelHtml(snap, expired)}</div>` : '',
    // Slots the job island fills (OpportunityDetail, enhance mode): the
    // article above is kept, the interactive parts are added around it.
    '<div data-slot="after-description"></div>',
    sourceCreditHtml(snap),
    '<div data-slot="after-article"></div>',
    '</article>',
    '<aside class="hidden lg:block" aria-label="Apply"><div class="sticky top-24 flex flex-col gap-6"><div data-slot="apply-card"><div class="flex flex-col gap-3 rounded-leaf bg-surface-muted p-6">',
    applyBtn('btn-primary btn-block btn-lg h-auto whitespace-normal py-3 text-center leading-snug', 'text-sm text-secondary'),
    '</div></div><div data-slot="aside-extra"></div></div></aside>',
    '</div>',
    '<div class="fixed inset-x-0 bottom-0 z-30 border-t border-muted bg-surface/95 px-4 pb-[calc(0.75rem+env(safe-area-inset-bottom))] pt-3 shadow-sticky backdrop-blur lg:hidden"><div class="mx-auto flex max-w-container flex-wrap items-center gap-2" data-slot="apply-bar">',
    applyBtn('btn-primary min-w-0 flex-1 whitespace-normal text-center leading-tight', 'basis-full text-center text-sm text-secondary'),
    '</div></div>',
    '</div>',
  ].join('');
}

/**
 * The line under a link-out for a signed-out visitor: applying is free and
 * needs no account; an account keeps track of the applications.
 */
export function applySavePromptHtml(back: string, cls: string): string {
  const e = escapeHtml;
  return (
    `<p class="${e(cls)}" data-testid="apply-save-prompt" data-auth="out">Save your applications: ` +
    `<a href="/login/?next=${e(encodeURIComponent(back))}" class="link" rel="nofollow">create a free account</a></p>`
  );
}

/**
 * DescriptionBody's outline pass (ui/app/src/utils/html.ts
 * promoteSectionHeadings) on the sanitised description: a short top-level
 * paragraph with no sentence punctuation, directly followed by a list,
 * becomes an h2 ("Key responsibilities:" → "Key responsibilities"). Done
 * here so the island's pass over the kept article finds nothing to change
 * and the description does not shift after the bundle runs. The input is
 * sanitizeDescription output: well-formed, br/hr the only void elements.
 */
export function promoteSectionHeadingsHtml(html: string): string {
  const tags = [...html.matchAll(/<(\/?)([a-zA-Z0-9]+)\b[^>]*?(\/?)>/g)];
  let depth = 0;
  let out = '';
  let last = 0;
  for (let i = 0; i < tags.length; i++) {
    const t = tags[i]!;
    const [, close, rawName, selfClose] = t;
    const name = rawName!.toLowerCase();
    const isVoid = name === 'br' || name === 'hr' || selfClose === '/';
    if (!close && name === 'p' && depth === 0) {
      // Find this paragraph's end and the tag after it.
      let d = 0;
      let j = i;
      for (; j < tags.length; j++) {
        const [, c, n, sc] = tags[j]!;
        const nm = n!.toLowerCase();
        if (nm === 'br' || nm === 'hr' || sc === '/') continue;
        d += c ? -1 : 1;
        if (d === 0) break;
      }
      const end = tags[j];
      const next = tags[j + 1];
      if (end && next && !next[1] && /^(ul|ol)$/i.test(next[2]!)) {
        const pEnd = end.index! + end[0].length;
        const between = html.slice(pEnd, next.index!);
        const text = plainText(html.slice(t.index!, pEnd));
        if (!between.trim() && text && text.length <= 70 && !/[.!?]\s/.test(text) && !/[.!?]$/.test(text)) {
          out += html.slice(last, t.index!) + `<h2>${escapeHtml(text.replace(/\s*:\s*$/, ''))}</h2>`;
          last = pEnd;
          i = j;
          continue;
        }
      }
    }
    if (isVoid) continue;
    depth += close ? -1 : 1;
  }
  return out + html.slice(last);
}

/** Kind, then (jobs) country and category: OpportunityDetail's Breadcrumbs. */
function breadcrumbsHtml(snap: JobSnapshot, route: ReturnType<typeof kindRoute>): string {
  const e = escapeHtml;
  const items = breadcrumbTrail(snap, route.kind)
    .map(
      ([href, label], i) =>
        `<li class="flex items-center gap-1.5">${i > 0 ? '<span aria-hidden="true">/</span>' : ''}<a href="${e(href)}" class="rounded underline-offset-[3px] hover:text-main hover:underline">${e(label)}</a></li>`
    )
    .join('');
  return `<nav aria-label="Breadcrumb" class="text-sm text-secondary"><ol class="flex flex-wrap items-center gap-1.5">${items}</ol></nav>`;
}

function stringList(snap: JobSnapshot, key: string): string[] {
  const v = snap.attributes?.[key];
  return Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string' && x.trim() !== '') : [];
}

/** Required and nice-to-have skills: JobBody's skills section. */
function skillsHtml(snap: JobSnapshot): string {
  const e = escapeHtml;
  const req = stringList(snap, 'skills');
  const nice = stringList(snap, 'skills_nice_to_have');
  if (!req.length && !nice.length) return '';
  return [
    '<section class="mt-8" aria-labelledby="skills-heading"><h2 id="skills-heading" class="sr-only">Skills</h2>',
    req.length
      ? `<h3 class="text-sm font-semibold text-main">Required skills</h3><ul class="mt-2 flex flex-wrap gap-2">${req
          .map((x) => `<li class="rounded border border-muted bg-surface-muted px-3 py-1 text-sm text-main">${e(x)}</li>`)
          .join('')}</ul>`
      : '',
    nice.length
      ? `<h3 class="mt-4 text-sm font-semibold text-main">Nice to have</h3><ul class="mt-2 flex flex-wrap gap-2">${nice
          .map((x) => `<li class="rounded-full bg-surface-muted px-3 py-1 text-sm text-secondary">${e(x)}</li>`)
          .join('')}</ul>`
      : '',
    '</section>',
  ].join('');
}

/**
 * The apply panel of a Hire job or free post (#apply), as a signed-out
 * visitor sees it (ApplyPanel.tsx draws the same box). A post carries no
 * contact details: seekers apply and the employer contacts them through
 * Stawi CV.
 */
export function applyPanelHtml(snap: JobSnapshot, expired: boolean): string {
  const e = escapeHtml;
  const back = `/jobs/${encodeURIComponent(snap.slug)}/#apply`;
  const post = isPostListing(snap);
  const body = expired
    ? `<p class="mt-3 text-main" data-testid="apply-closed">${e(applyCopy('err.closed'))}</p>`
    : `<p class="mt-3 text-main">${e(applyCopy('signin.lead'))}</p>` +
      `<a href="/login/?next=${e(encodeURIComponent(back))}" class="btn-primary btn-block btn-lg mt-4 h-auto whitespace-normal py-3 text-center leading-snug" rel="nofollow" data-testid="apply-signin">${e(applyCopy('signin.button'))}</a>`;
  return (
    '<section id="apply" aria-labelledby="apply-heading" class="mt-8 scroll-mt-28 rounded-leaf bg-surface-muted p-5 sm:p-6" data-testid="apply-panel">' +
    `<h2 id="apply-heading" class="text-xl font-bold text-main">${e(applyCopy('panel.title'))}</h2>` +
    (post ? `<p class="mt-1 text-sm text-secondary">${e(posterLine(snap))}</p>` : '') +
    `<div aria-live="polite">${body}</div>` +
    (post
      ? `<p class="mt-4 text-sm text-secondary">${e(applyCopy('safety.lead'))}<a href="#report" class="link">${e(applyCopy('safety.report'))}</a>.</p>`
      : '') +
    '</section>'
  );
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

/**
 * The credit a source's terms require (API source_credit): "Source: RemoteOK"
 * with a plain, followed link to the listing on the source's site, shown to
 * every visitor. Mirrors SourceCredit in OpportunityDetail.tsx.
 */
export function sourceCreditHtml(snap: { source_credit?: unknown }): string {
  const c = sourceCredit(snap);
  if (!c) return '';
  const e = escapeHtml;
  return `<p class="mt-8 text-sm text-secondary" data-testid="source-credit">Source: <a href="${e(c.url)}" class="font-semibold text-main underline underline-offset-[3px] hover:text-brand-ink">${e(c.name)}</a></p>`;
}
