// Fixture data for the e2e and contract suites. Shapes mirror the live
// discovery API (apps/api/cmd endpoints.go / search_helpers.go), recorded
// from production on 2026-11-29 and trimmed. One module feeds both the
// browser-level route mocks (Playwright) and the fixture API server the
// Pages Function talks to, so the two can never disagree.

const DAY = 24 * 60 * 60 * 1000;

/** Fixed clock for every date in the fixtures (tests must not depend on now()). */
export const NOW = Date.parse('2026-11-29T09:00:00Z');
const iso = (ms) => new Date(ms).toISOString().replace('.000Z', 'Z');

export const LONG_TITLE =
  'IT OFFICER – SOFTWARE DEVELOPMENT & DIGITAL TRANSFORMATION (ENTERPRISE-RESOURCE-PLANNING-AND-INTEGRATION-SPECIALIST)';

function job(over) {
  return {
    kind: 'job',
    company: 'Canonical',
    issuing_entity: over.company ?? 'Canonical',
    location_text: 'Nairobi, Kenya',
    country: 'KE',
    remote_type: '',
    category: '',
    employment_type: 'full_time',
    salary_min: 0,
    salary_max: 0,
    currency: '',
    posted_at: iso(NOW - 2 * DAY),
    deadline: iso(NOW + 28 * DAY),
    quality_score: 0,
    is_featured: false,
    apply_url: 'https://www.brightermonday.co.ke/listings/x',
    ...over,
    id: over.slug,
  };
}

export const JOBS = [
  job({
    slug: 'enterprise-project-manager-at-canonical-2deb8f55',
    title: 'Enterprise Project Manager',
    category: 'management',
    snippet: 'Deliver programs and projects within schedule, scope and budget.',
  }),
  job({
    slug: 'registered-nurse-at-aga-khan-hospital-1a2b3c4d',
    title: 'Registered Nurse',
    category: 'healthcare',
    company: 'Aga Khan University Hospital',
    location_text: 'Kampala, Uganda',
    country: 'UG',
    employment_type: 'part_time',
  }),
  job({
    slug: 'it-officer-software-development-at-kcb-9f8e7d6c',
    title: LONG_TITLE,
    company: 'KCB Group',
  }),
  job({
    slug: 'data-analyst-at-safaricom-11223344',
    title: 'Data Analyst',
    company: 'Safaricom',
    employment_type: 'contract',
  }),
  job({
    slug: 'remote-support-engineer-at-andela-55667788',
    title: 'Support Engineer',
    company: 'Andela',
    location_text: 'Lagos, Nigeria',
    country: 'NG',
    remote_type: 'remote',
  }),
];

/**
 * A fresh job in each of a few countries. The default listing shows one only
 * to a visitor from its country (near=), first, as the API's local-first
 * order does (apps/api/cmd/local_first.go).
 */
export const HOME_JOBS = [
  ['US', 'Chicago, United States'],
  ['IN', 'Pune, India'],
  ['BR', 'Recife, Brazil'],
  ['DE', 'Leipzig, Germany'],
].map(([country, location_text]) =>
  job({
    slug: `cook-in-${country.toLowerCase()}-0c00c${country.toLowerCase()}0`,
    title: `Cook, ${location_text.split(',')[0]}`,
    company: 'Corner Kitchen',
    category: 'hospitality',
    country,
    location_text,
    posted_at: iso(NOW - 3 * DAY),
    apply_url: `https://jobs.example.com/${country.toLowerCase()}/cook`,
  })
);

/** One listing of each non-job type (list pages and detail pages). */
export const OTHER_KINDS = [
  job({ slug: 'daad-masters-scholarship-2027-abcdef01', title: 'DAAD Masters Scholarship 2027', company: 'DAAD', kind: 'scholarship', category: 'education', country: 'DE', location_text: 'Bonn, Germany' }),
  job({ slug: 'supply-of-laptops-tender-kra-1234abcd', title: 'Supply of Laptops', company: 'Kenya Revenue Authority', kind: 'tender' }),
  job({ slug: 'cloud-credits-deal-5678abcd', title: 'Cloud Credits for Startups', company: 'Acme Cloud', kind: 'deal' }),
  job({ slug: 'seed-grant-for-agritech-9abc1234', title: 'Seed Grant for Agritech', company: 'Mastercard Foundation', kind: 'funding' }),
];

/** Slugs the detail endpoint answers for, beyond JOBS. */
export const EXPIRED_SLUG = 'expired-accountant-at-old-co-00000000';
/** Date-only deadline (midnight UTC, as stored) on the fixtures' own day: its last day, still open. */
export const LAST_DAY_SLUG = 'storekeeper-at-last-day-co-99999991';
/** A Stawi CV post whose run ended an hour before NOW, the same day: closed at that instant. */
export const ENDED_TODAY_SLUG = 'cook-nakuru-99999992';
export const SCHOLARSHIP_SLUG = 'daad-masters-scholarship-2027-abcdef01';
export const MISSING_SLUG = 'no-such-job-at-nowhere-deadbeef';
/** The API answers 410 Gone (backend: expired/removed listing). */
export const GONE_SLUG = 'removed-role-at-old-co-11111111';
/**
 * A listing merged into JOBS[0] (another copy of the same opening): the API
 * answers 301 with a Location relative to the detail path, as
 * apps/api/cmd redirectToSurvivor does.
 */
export const DUPLICATE_SLUG = 'fleet-lead-copy-at-victory-farms-77777777';
/** The API answers 500 (outage). */
export const BOOM_SLUG = 'boom-api-error-22222222';
/** A job whose scraped description carries XSS payloads. */
export const XSS_SLUG = 'xss-description-at-evil-co-33333333';
/** A listing whose API record has a mistyped field (title is an object). */
/** A listing RemoteOK's API supplied: its page owes RemoteOK a followed credit link. */
export const REMOTEOK_SLUG = 'remote-go-engineer-at-acme-55555555';
export const REMOTEOK_LISTING_URL = 'https://remoteok.com/remote-jobs/remote-go-engineer-acme-1093';
export const MALFORMED_SLUG = 'malformed-record-at-acme-44444444';
/** A free post by a household (apply_channel stawi_post): no employer, no apply link. */
export const POST_SLUG = 'house-help-kisumu-66666666';
/** A free post by a small business. */
export const BUSINESS_POST_SLUG = 'hairdresser-at-mama-njeri-salon-77777777';
// A Stawi CV Hire job (attributes.apply_channel = stawi_hire): applied to on
// the page (#apply) with ApplyToJob.
export const HIRE_SLUG = 'nurse-at-afya-clinic-88888888';
const XSS_DESCRIPTION =
  '<p>Real text &amp; more.</p><xmp><script>alert(1)</script></xmp><img src=x onerror=alert(2)><a href="javascript:alert(3)">x</a><noscript><p title="</noscript><img src=x onerror=alert(4)>"></noscript><script>alert(5)</script>';

const DESCRIPTION_HTML =
  '<p>The role entails</p>\n<ul>\n<li>Ensuring programs and projects are delivered within the schedule, scope and budget</li>\n<li>Identifying key technical and project risks</li>\n</ul>\n<p>What we are looking for in you</p>\n<ul>\n<li>Experience in Enterprise IT Programs</li>\n<li>Excellent written and verbal communication skills in English</li>\n</ul>';

/** GET /api/opportunities/{slug} body, or null for a 404. */
export function opportunity(slug) {
  // Like the API, a canonical id resolves too (GetBySlug matches either).
  const byId = JOBS.find((j) => `canon-${j.slug.slice(-8)}` === slug);
  if (byId) return opportunity(byId.slug);
  const j = [...JOBS, ...HOME_JOBS].find((x) => x.slug === slug);
  if (j) {
    return {
      schema_version: 1,
      id: `canon-${slug.slice(-8)}`,
      slug,
      kind: 'job',
      title: j.title,
      description: DESCRIPTION_HTML,
      has_how_to_apply: false,
      issuing_entity: j.company,
      apply_url: j.apply_url,
      posted_at: j.posted_at,
      deadline: j.deadline,
      anchor_location: {
        country: j.country,
        region: j.location_text.split(', ')[1] ?? '',
        city: j.location_text.split(', ')[0] ?? '',
      },
      remote: j.remote_type === 'remote',
      geo_scope: '',
      amount_min: slug.startsWith('data-analyst') ? 120000 : 0,
      amount_max: slug.startsWith('data-analyst') ? 180000 : 0,
      currency: slug.startsWith('data-analyst') ? 'KES' : '',
      attributes: {
        employment_type: j.employment_type,
        location_text: j.location_text,
        ...(slug.startsWith('data-analyst') ? { salary_period: 'month' } : {}),
      },
    };
  }
  if (slug === REMOTEOK_SLUG) {
    return {
      ...opportunity(JOBS[0].slug),
      slug,
      id: 'canon-remoteok',
      title: 'Remote Go Engineer',
      issuing_entity: 'Acme',
      apply_url: 'https://careers.acme.example/jobs/42',
      remote: true,
      source_credit: { name: 'RemoteOK', url: REMOTEOK_LISTING_URL },
    };
  }
  if (slug === HIRE_SLUG) {
    return {
      schema_version: 1,
      id: 'hire-job-1',
      slug,
      kind: 'job',
      title: 'Nurse',
      description: '<p>Care for patients on the day ward. Monday to Friday.</p>',
      has_how_to_apply: false,
      issuing_entity: 'Afya Clinic',
      apply_url: `https://stawicv.com/jobs/${slug}/#apply`,
      posted_at: iso(NOW - 2 * DAY),
      deadline: iso(NOW + 25 * DAY),
      anchor_location: { country: 'KE', region: '', city: 'Nairobi' },
      remote: false,
      attributes: {
        apply_channel: 'stawi_hire',
        employer_verified: true,
        ats_job_id: 'hire-job-1',
        employment_type: 'full_time',
      },
    };
  }
  if (slug === POST_SLUG || slug === BUSINESS_POST_SLUG) {
    const business = slug === BUSINESS_POST_SLUG;
    return {
      schema_version: 1,
      id: business ? 'post-biz-1' : 'post-1',
      slug,
      kind: 'job',
      title: business ? 'Hairdresser' : 'House help',
      description: business
        ? '<p>Braiding and styling at a busy salon. Tuesday to Sunday.</p>'
        : '<p>Cooking, cleaning and caring for two children. Monday to Saturday, live out.</p>',
      has_how_to_apply: false,
      issuing_entity: business ? 'Mama Njeri Salon' : '',
      // As the catalog writes it: the post's own page, apply section.
      apply_url: `https://stawicv.com/jobs/${slug}/#apply`,
      posted_at: iso(NOW - 1 * DAY),
      deadline: iso(NOW + 20 * DAY),
      anchor_location: { country: 'KE', region: '', city: 'Kisumu' },
      remote: false,
      geo_scope: '',
      amount_min: 8000,
      amount_max: 10000,
      currency: 'KES',
      attributes: {
        apply_channel: 'stawi_post',
        employer_verified: false,
        poster: business ? 'business' : 'household',
        occupation: business ? 'Hairdresser' : 'House help',
        salary_period: 'month',
        start_date: '2026-12-05',
        ats_job_id: business ? 'post-biz-1' : 'post-1',
        employment_type: 'full_time',
      },
    };
  }
  // The home page's fresh jobs (freshFeed) open like any other.
  const fresh = freshSlugs().get(slug);
  if (fresh) return { ...opportunity(JOBS[0].slug), slug, id: `canon-${slug}`, title: fresh.title, issuing_entity: fresh.company };
  if (slug === MALFORMED_SLUG) {
    return { ...opportunity(JOBS[0].slug), slug, id: 'canon-bad', title: { en: 'Not a string' }, posted_at: 12345 };
  }
  if (slug === XSS_SLUG) {
    return { ...opportunity(JOBS[0].slug), slug, id: 'canon-xss', title: 'Evil </title><script>alert(6)</script> Role', description: XSS_DESCRIPTION, apply_url: 'javascript:alert(7)' };
  }
  if (slug === LAST_DAY_SLUG) {
    const today = iso(Math.floor(NOW / DAY) * DAY);
    return { ...opportunity(JOBS[0].slug), slug, id: 'canon-last-day', title: 'Storekeeper', deadline: today };
  }
  if (slug === ENDED_TODAY_SLUG) {
    return { ...opportunity(POST_SLUG), slug, id: 'post-ended', title: 'Cook', deadline: iso(NOW - DAY / 24) };
  }
  if (slug === EXPIRED_SLUG) {
    return {
      schema_version: 1,
      id: 'canon-expired',
      slug,
      kind: 'job',
      title: 'Accountant',
      description: '<p>Closed role.</p>',
      issuing_entity: 'Old Co',
      apply_url: 'https://example.org/apply',
      posted_at: iso(NOW - 60 * DAY),
      deadline: iso(NOW - 10 * DAY),
      anchor_location: { country: 'KE', region: 'Kenya', city: 'Nairobi' },
      remote: false,
      attributes: { employment_type: 'full_time' },
    };
  }
  const other = OTHER_KINDS.find((x) => x.slug === slug && x.kind !== 'scholarship');
  if (other) {
    return {
      schema_version: 1,
      id: `canon-${slug.slice(-8)}`,
      slug,
      kind: other.kind,
      title: other.title,
      description: '<p>Details of this listing.</p>',
      issuing_entity: other.company,
      apply_url: other.apply_url,
      posted_at: other.posted_at,
      deadline: other.deadline,
      anchor_location: { country: other.country, region: '', city: 'Nairobi' },
      attributes: {},
    };
  }
  if (slug === SCHOLARSHIP_SLUG) {
    return {
      schema_version: 1,
      id: 'canon-scholar',
      slug,
      kind: 'scholarship',
      title: 'DAAD Masters Scholarship 2027',
      description: '<p>Study in Germany.</p>',
      issuing_entity: 'DAAD',
      apply_url: 'https://example.org/daad',
      posted_at: iso(NOW - 3 * DAY),
      deadline: iso(NOW + 40 * DAY),
      anchor_location: { country: 'DE' },
      attributes: {},
    };
  }
  return null;
}

/**
 * GET /api/opportunities/{slug}/related. The first job gets the split shape
 * (similar + same_company); every other slug the older single `results`
 * list, so both API versions stay covered.
 */
export function related(slug) {
  const results = JOBS.filter((j) => j.slug !== slug).slice(0, 2);
  // A non-job related item must never get a card (its list route redirects).
  results.push({ ...JOBS[0], slug: SCHOLARSHIP_SLUG, id: SCHOLARSHIP_SLUG, kind: 'scholarship', title: 'DAAD Masters Scholarship 2027' });
  if (slug !== JOBS[0].slug) return { source_slug: slug, count: results.length, results };
  // apps/api/cmd/related.go relatedResponse: similar carries a similarity,
  // same_company is { name, results }, results repeats similar.
  const similar = results.map((r, i) => ({ ...r, similarity: Number((0.86 - i * 0.04).toFixed(2)) }));
  const sameCompany = { name: 'Canonical &amp; Co', results: [{ ...JOBS[3], company: JOBS[0].company }] };
  return { source_slug: slug, similar, same_company: sameCompany, count: similar.length, results: similar };
}

function matches(j, q) {
  if (!q) return true;
  const hay = `${j.title} ${j.company}`.toLowerCase();
  return q
    .toLowerCase()
    .split(/\s+/)
    .filter(Boolean)
    .every((w) => hay.includes(w));
}

const FRESH_WORK = [
  ['Site Electrician', 'construction'], ['Registered Nurse', 'healthcare'], ['Accounts Clerk', 'finance'],
  ['Shop Attendant', 'retail'], ['Primary School Teacher', 'education'], ['Delivery Driver', 'logistics'],
  ['Cook', 'hospitality'], ['Software Developer', 'programming'], ['Farm Worker', 'agriculture'],
  ['Security Guard', 'security'], ['Housekeeper', 'hospitality'], ['Sales Representative', 'sales'],
];
const FRESH_PLACES = {
  US: ['Columbus, Ohio', ['Maple Street Bakery', 'Lakeside Clinic', 'Ohio Valley Freight', 'Northgate Schools', 'Pine & Sons']],
  DE: ['Leipzig, Germany', ['Backhaus Lindner', 'Klinik am Park', 'Elbe Logistik', 'Grundschule Nord', 'Werk Drei']],
  IN: ['Pune, India', ['Sahyadri Foods', 'Deccan Hospital', 'Western Freight', 'Green Valley School', 'Nila Textiles']],
  BR: ['Recife, Brazil', ['Padaria Boa Vista', 'Clínica do Porto', 'Nordeste Cargas', 'Escola Sol', 'Casa Verde']],
  KE: ['Nakuru, Kenya', ['Rift Valley Bakers', 'Lakeview Hospital', 'Savanna Freight', 'Hilltop School', 'Baraka Farms']],
  PH: ['Cebu City, Philippines', ['Isla Kitchen', 'Cebu Care', 'Visayas Couriers', 'Mactan Academy', 'Coral Hotels']],
};
/** A remote job that names no country. */
const FRESH_REMOTE = job({
  slug: 'community-moderator-remote0', title: 'Community Moderator', category: 'support', company: 'Open Forum',
  country: '', location_text: '', remote_type: 'remote', posted_at: iso(NOW - DAY), deadline: null,
});

/** A pool of `n` recent jobs in one country, each employer two of them at most. */
function freshJobs(cc, n, work = 0) {
  const [where, employers] = FRESH_PLACES[cc];
  return Array.from({ length: n }, (_, i) => {
    const [title, category] = FRESH_WORK[(i + work) % FRESH_WORK.length];
    const branch = Math.floor(i / (employers.length * 2));
    const company = employers[i % employers.length] + (branch ? ` ${branch + 1}` : '');
    return job({
      slug: `${title.toLowerCase().replace(/ /g, '-')}-${cc.toLowerCase()}f${String(i).padStart(6, '0')}`,
      title, category, company, country: cc, location_text: where,
      posted_at: iso(NOW - (1 + i * 7) * 3600_000),
      deadline: i % 3 ? null : iso(NOW + 20 * DAY),
    });
  });
}

/** Every job a fresh pool can hold, by slug. */
function freshSlugs() {
  const all = Object.keys(FRESH_PLACES).flatMap((c, i, every) => [
    ...freshJobs(c, 40),
    ...every.flatMap((_, k) => freshJobs(c, 3, k * 2)),
  ]);
  return new Map([FRESH_REMOTE, ...all].map((j) => [j.slug, j]));
}

/**
 * GET /api/feed?fresh=1 (apps/api/cmd/fresh.go): pools of recent jobs. The US,
 * India and Kenya have plenty; Germany and Brazil have three and fill up from
 * the world; anywhere else has none of its own. An unknown
 * country gets the world.
 */
export function freshFeed(params) {
  const country = /^[A-Z]{2}$/.test(params.get('country') ?? '') ? params.get('country') : '';
  const enough = ['US', 'IN', 'KE'].includes(country);
  const local = enough ? freshJobs(country, 40) : ['DE', 'BR'].includes(country) ? freshJobs(country, 3) : [];
  const tiers = [];
  if (country) tiers.push({ id: 'local', label: '', cursor: '', has_more: false, country, jobs: local });
  if (!enough) {
    const world = Object.keys(FRESH_PLACES).filter((c) => c !== country);
    tiers.push({
      id: 'global', label: 'Around the world', cursor: '', has_more: false,
      jobs: [
        ...world.flatMap((c, i) => freshJobs(c, 3, i * 2)),
        FRESH_REMOTE,
      ],
    });
  }
  return { context: { country, languages: [], region: '' }, sort: 'recent', facets: {}, tiers };
}

/** GET /api/feed: local tier for the requested country, then the rest of the world. */
export function feed(params) {
  const q = params.get('q') ?? '';
  const country = (params.get('country') ?? 'KE').toUpperCase();
  const hits = JOBS.filter((j) => matches(j, q));
  const local = hits.filter((j) => j.country === country);
  const rest = hits.filter((j) => j.country !== country);
  return {
    context: { country, languages: [], region: '' },
    sort: 'recent',
    facets: {
      category: [],
      country: [
        { key: 'KE', count: 3 },
        { key: 'UG', count: 1 },
        { key: 'NG', count: 1 },
      ],
      employment_type: [
        { key: 'full_time', count: 3 },
        { key: 'part_time', count: 1 },
        { key: 'contract', count: 1 },
      ],
      remote_type: [{ key: 'remote', count: 1 }],
      seniority: [],
    },
    tiers: [
      { id: 'local', label: 'Near you', cursor: '', has_more: false, country, jobs: local },
      { id: 'global', label: 'Global', cursor: '', has_more: false, jobs: rest },
    ],
  };
}

/** GET /api/search (used by /jobs/ and the sitemap generator). */
// Keyset cursors are opaque to clients; the fixture encodes a position so a
// client that computes offsets (or sends `offset`) gets the wrong page.
const encodeCursor = (n) => Buffer.from(`k:${n}`).toString('base64url');
function decodeCursor(c) {
  if (!c) return 0;
  const m = Buffer.from(c, 'base64url').toString().match(/^k:(\d+)$/);
  if (!m) throw new Error('invalid cursor');
  return Number(m[1]);
}

/** Equality filters /api/search honours (as the backend does). */
const FILTERS = ['country', 'employment_type', 'remote_type', 'seniority', 'category'];

/** Listings per page in fixture searches (small, so paging is exercised). */
export const FIXTURE_PAGE = 2;

export function search(params) {
  const limit = Math.min(Number(params.get('limit') ?? 20), FIXTURE_PAGE);
  const start = decodeCursor(params.get('cursor') ?? '');
  const kind = params.get('kind');
  // A visitor whose country has a job of its own here sees it first.
  const home = HOME_JOBS.filter((j) => j.country === params.get('near'));
  const all = [...home, ...JOBS, ...OTHER_KINDS].filter(
    (j) =>
      matches(j, params.get('q') ?? '') &&
      (!kind || (j.kind ?? 'job') === kind) &&
      FILTERS.every((f) => !params.get(f) || String(j[f] ?? '').toLowerCase() === params.get(f).toLowerCase())
  );
  const page = all.slice(start, start + limit);
  const next = start + page.length;
  return {
    query: params.get('q') ?? '',
    results: page,
    facets: feed(params).facets,
    total: all.length,
    limit,
    sort: 'recent',
    has_more: next < all.length,
    cursor_next: next < all.length ? encodeCursor(next) : '',
  };
}

/**
 * A live listing from a source whose terms forbid redistribution (Himalayas).
 * It is served on its own page but never appears in the sitemap feed.
 */
export const NO_REDISTRIBUTION_LISTING = job({
  slug: 'remote-react-developer-himalayas-0badc0de',
  title: 'Remote React Developer',
  company: 'Acme Remote',
  apply_url: 'https://himalayas.app/companies/acme/jobs/react-developer',
  attributes: { source_terms: 'no_redistribution' },
});

/** The feed's page cap (sitemapMaxLimit in apps/api/cmd/sitemap.go). */
export const SITEMAP_FEED_MAX = 10000;

/**
 * GET /api/sitemap/opportunities: every live listing of every kind in keyset
 * pages, without listings whose source forbids redistribution (the API's
 * redistributablePred); `total` only on the first page; the applied page
 * size and the cap on every page; opaque cursors.
 */
export function sitemapFeed(params) {
  const asked = Number(params.get('limit'));
  const limit = Math.min(Number.isInteger(asked) && asked > 0 ? asked : 5000, SITEMAP_FEED_MAX);
  const cursor = params.get('cursor') ?? '';
  const start = decodeCursor(cursor);
  const all = [...JOBS, ...OTHER_KINDS, NO_REDISTRIBUTION_LISTING].filter(
    (j) => j.attributes?.source_terms !== 'no_redistribution' && !/(^|\.)himalayas\.app$/.test(new URL(j.apply_url ?? 'https://x.invalid').hostname)
  );
  const items = all.slice(start, start + limit).map((j) => ({
    slug: j.slug,
    kind: j.kind ?? 'job',
    lastmod: (j.posted_at ?? '').slice(0, 10),
  }));
  const next = start + items.length;
  const body = {
    items,
    has_more: next < all.length,
    cursor_next: next < all.length ? encodeCursor(next) : '',
    limit,
    max_limit: SITEMAP_FEED_MAX,
  };
  return cursor ? body : { ...body, total: all.length };
}

/** GET /api/categories: every kind, ?kind= narrows (backend #232 shape). */
export function categories(params) {
  const kind = params.get('kind');
  const all = [
    { key: 'healthcare', label: 'Healthcare', count: 7, kinds: { job: 6, scholarship: 1 } },
    { key: 'education', label: 'Education', count: 5, kinds: { job: 1, scholarship: 3, funding: 1 } },
    { key: 'devops', label: 'DevOps & Infrastructure', count: 4, kinds: { job: 4 } },
  ];
  const out = kind
    ? all.filter((c) => c.kinds[kind]).map((c) => ({ ...c, count: c.kinds[kind] }))
    : all;
  return { categories: out };
}

export function categoryListings(slug, params) {
  const kind = params.get('kind');
  const results = [...JOBS, ...OTHER_KINDS].filter((j) => !kind || (j.kind ?? 'job') === kind).slice(0, 3);
  return { category: slug, results, has_more: false, cursor_next: '' };
}

export function stats() {
  // kinds: live listings per type; the site promotes only the types listed.
  const kinds = {};
  for (const j of [...JOBS, ...OTHER_KINDS]) kinds[j.kind ?? 'job'] = (kinds[j.kind ?? 'job'] ?? 0) + 1;
  return { total_jobs: JOBS.length, total_companies: 4, total_countries: 3, kinds };
}

export function latest() {
  return { results: JOBS.slice(0, 3) };
}

/**
 * How long (ms) the fixture API server waits before it answers: the fresh
 * jobs of Fiji are slow, and those of Tonga slower than the page waits.
 */
export function delay(pathname, params) {
  if (!params.get('fresh')) return 0;
  return { FJ: 2000, TO: 5000 }[params.get('country')] ?? 0;
}

/**
 * Route a discovery-API path (after the /opportunities prefix) to a fixture.
 * Returns { status, body }.
 */
export function route(pathname, params) {
  const p = pathname.replace(/^\/opportunities/, '');
  let m;
  if (p === '/api/feed') return { status: 200, body: params.get('fresh') ? freshFeed(params) : feed(params) };
  if (p === '/api/feed/tier') return { status: 200, body: { jobs: [], cursor_next: '', has_more: false } };
  if (p === '/api/search') {
    try {
      return { status: 200, body: search(params) };
    } catch {
      return { status: 400, body: { error: 'invalid cursor' } };
    }
  }
  if (p === '/api/stats') return { status: 200, body: stats() };
  if (p === '/api/categories') return { status: 200, body: categories(params) };
  if (p === '/api/sitemap/opportunities') {
    try {
      return { status: 200, body: sitemapFeed(params) };
    } catch {
      return { status: 400, body: { error: 'invalid cursor' } };
    }
  }
  if ((m = p.match(/^\/api\/categories\/([^/]+)\/(?:opportunities|jobs)$/))) {
    return { status: 200, body: categoryListings(decodeURIComponent(m[1]), params) };
  }
  if (p === '/api/opportunities/latest' || p === '/api/jobs/latest') return { status: 200, body: latest() };
  if ((m = p.match(/^\/api\/(?:opportunities|jobs)\/([^/]+)\/related$/))) {
    return { status: 200, body: related(decodeURIComponent(m[1])) };
  }
  if ((m = p.match(/^\/api\/(?:opportunities|jobs)\/([^/]+)$/)) && decodeURIComponent(m[1]) === GONE_SLUG) {
    return { status: 410, body: { error: 'gone' } };
  }
  if ((m = p.match(/^\/api\/(?:opportunities|jobs)\/([^/]+)$/)) && decodeURIComponent(m[1]) === DUPLICATE_SLUG) {
    const survivor = JOBS[0];
    return {
      status: 301,
      headers: { location: `./${encodeURIComponent(survivor.slug)}` },
      body: { slug: survivor.slug, kind: 'job' },
    };
  }
  if ((m = p.match(/^\/api\/(?:opportunities|jobs)\/([^/]+)$/)) && decodeURIComponent(m[1]) === BOOM_SLUG) {
    return { status: 500, body: { error: 'boom' } };
  }
  if ((m = p.match(/^\/api\/(?:opportunities|jobs)\/([^/]+)$/))) {
    const body = opportunity(decodeURIComponent(m[1]));
    return body ? { status: 200, body } : { status: 404, body: { error: 'not found' } };
  }
  if ((m = p.match(/^\/opportunities\/([^/]+)\/stats$/))) {
    return {
      status: 200,
      body: { slug: decodeURIComponent(m[1]), views_total: 0, views_24h: 0, applies_total: 0, applies_24h: 0 },
    };
  }
  if ((m = p.match(/^\/opportunities\/([^/]+)\/(view|apply)$/))) return { status: 200, body: {} };
  return { status: 404, body: { error: `no fixture for ${p}` } };
}
