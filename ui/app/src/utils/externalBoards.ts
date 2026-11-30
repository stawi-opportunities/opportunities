// Link-out registry: other job boards that serve a country, so seekers can
// carry their search over when our own list is thin.
//
// These sites' terms do not allow copying their listings, so Stawi CV never
// fetches them. The only thing built here is an outbound URL the seeker's own
// browser opens. Keep this list small and reviewed: add a board only after
// opening its URL pattern once by hand and confirming it lands on that
// board's search (or jobs page). Never add these links to sitemaps or
// JobPosting structured data.

/** One external board, or one country site of a board. */
export interface ExternalBoard {
  /** Stable id, used in analytics. */
  id: string;
  /** Name shown to the seeker. */
  name: string;
  /** ISO-3166 alpha-2 countries the board serves; empty = every country. */
  countries: string[];
  /** Search URL for a keyword, an optional town and the country's name; absent = landing only. */
  search?: (q: string, town: string, country: string) => string;
  /** Jobs landing page, used when there is no keyword or no search URL. */
  landing: string;
}

function withParams(base: string, params: Record<string, string>): string {
  const sp = new URLSearchParams();
  for (const [k, v] of Object.entries(params)) if (v) sp.set(k, v);
  const qs = sp.toString();
  return qs ? `${base}?${qs}` : base;
}

// BrighterMonday and Jobberman share one platform: /jobs?q=<what>&where=<town>
// (where= redirects to the town's page, e.g. /jobs/mombasa?q=driver).
function ringier(origin: string) {
  return (q: string, town: string) => withParams(`${origin}/jobs`, { q, where: town });
}

/**
 * The registry. Local boards come before the global ones so a seeker sees
 * the board most used in their country first. Patterns verified 2026-11-30.
 * BrighterMonday Tanzania is gone (brightermonday.co.tz now redirects to
 * another company), so it is not listed.
 */
export const EXTERNAL_BOARDS: readonly ExternalBoard[] = [
  {
    id: 'brightermonday-ke',
    name: 'BrighterMonday',
    countries: ['KE'],
    search: ringier('https://www.brightermonday.co.ke'),
    landing: 'https://www.brightermonday.co.ke/jobs',
  },
  {
    id: 'brightermonday-ug',
    name: 'BrighterMonday',
    countries: ['UG'],
    search: ringier('https://www.brightermonday.co.ug'),
    landing: 'https://www.brightermonday.co.ug/jobs',
  },
  {
    id: 'jobberman-ng',
    name: 'Jobberman',
    countries: ['NG'],
    search: ringier('https://www.jobberman.com'),
    landing: 'https://www.jobberman.com/jobs',
  },
  {
    id: 'jobberman-gh',
    name: 'Jobberman',
    countries: ['GH'],
    search: ringier('https://www.jobberman.com.gh'),
    landing: 'https://www.jobberman.com.gh/jobs',
  },
  // Fuzu's search runs in the page; link to each country's jobs page.
  { id: 'fuzu-ke', name: 'Fuzu', countries: ['KE'], landing: 'https://www.fuzu.com/kenya/job' },
  { id: 'fuzu-ug', name: 'Fuzu', countries: ['UG'], landing: 'https://www.fuzu.com/uganda/job' },
  { id: 'fuzu-ng', name: 'Fuzu', countries: ['NG'], landing: 'https://www.fuzu.com/nigeria/job' },
  {
    id: 'greatugandajobs',
    name: 'Great Uganda Jobs',
    countries: ['UG'],
    landing: 'https://www.greatugandajobs.com/',
  },
  {
    id: 'zoomtanzania',
    name: 'ZoomTanzania',
    countries: ['TZ'],
    landing: 'https://www.zoomtanzania.net/jobs/',
  },
  {
    id: 'jobinrwanda',
    name: 'Job in Rwanda',
    countries: ['RW'],
    search: (q) =>
      withParams('https://www.jobinrwanda.com/jobs/search-result', { filter_titles_field: q }),
    landing: 'https://www.jobinrwanda.com/jobs/all',
  },
  { id: 'ethiojobs', name: 'Ethiojobs', countries: ['ET'], landing: 'https://ethiojobs.net/jobs' },
  {
    id: 'geezjobs',
    name: 'GeezJobs',
    countries: ['ET'],
    search: (q) => withParams('https://www.geezjobs.com/search-jobs', { q }),
    landing: 'https://www.geezjobs.com/',
  },
  {
    id: 'oneacrefund',
    name: 'One Acre Fund',
    countries: ['KE', 'RW', 'UG', 'TZ', 'BI', 'MW', 'ZM', 'NG', 'ET'],
    landing: 'https://oneacrefund.org/careers',
  },
  // Indeed's country sites use /jobs?q=&l=. They block automated visits, so
  // the pattern is Indeed's long-standing public one rather than re-checked.
  {
    id: 'indeed-za',
    name: 'Indeed',
    countries: ['ZA'],
    search: (q, town) => withParams('https://za.indeed.com/jobs', { q, l: town }),
    landing: 'https://za.indeed.com/',
  },
  {
    id: 'indeed-ng',
    name: 'Indeed',
    countries: ['NG'],
    search: (q, town) => withParams('https://ng.indeed.com/jobs', { q, l: town }),
    landing: 'https://ng.indeed.com/',
  },
  {
    id: 'linkedin',
    name: 'LinkedIn',
    countries: [],
    search: (q, town, country) =>
      withParams('https://www.linkedin.com/jobs/search/', {
        keywords: q,
        location: town || country,
      }),
    landing: 'https://www.linkedin.com/jobs/',
  },
];

/** A ready link: what the seeker sees and where it goes. */
export interface BoardLink {
  id: string;
  name: string;
  href: string;
}

export interface LinkOutQuery {
  /** What the seeker searched for ("driver", "mhudumu"); may be empty. */
  q?: string;
  /** Town or region typed by the seeker; may be empty or a country name. */
  town?: string;
  /** ISO-2 countries to serve (a search filter, the seeker's preferences). */
  countries?: string[];
}

const MAX_Q = 80;

function clean(s: string | undefined): string {
  return (s ?? '').replace(/\s+/g, ' ').trim().slice(0, MAX_Q);
}

/**
 * Outbound links for a search. Only boards serving the given countries are
 * returned (global boards always), at most one link per board name, local
 * boards first. With no country nothing country-specific is guessed.
 */
export function boardLinks(query: LinkOutQuery, max = 6): BoardLink[] {
  const q = clean(query.q);
  const rawTown = clean(query.town);
  const countries = [
    ...new Set(
      (query.countries ?? [])
        .map((c) => c.trim().toUpperCase())
        .concat(countryFromPlace(rawTown) ?? [])
        .filter((c) => /^[A-Z]{2}$/.test(c))
    ),
  ];
  // A country typed as the place ("Kenya") is not a town.
  const town = COUNTRY_WORDS[norm(rawTown)] ? '' : rawTown;
  const countryLabel = countries.length === 1 ? countryLabelFor(countries[0]!) : '';

  const out: BoardLink[] = [];
  const seen = new Set<string>();
  const local = EXTERNAL_BOARDS.filter((b) => b.countries.some((c) => countries.includes(c)));
  const global = EXTERNAL_BOARDS.filter((b) => b.countries.length === 0);
  for (const b of [...local, ...global]) {
    if (seen.has(b.name)) continue;
    seen.add(b.name);
    // Town only makes sense on a board for that one country.
    const t = countries.length === 1 ? town : '';
    const href = q && b.search ? b.search(q, t, countryLabel) : b.landing;
    out.push({ id: b.id, name: b.name, href });
    if (out.length >= max) break;
  }
  return out;
}

/** True when there is at least one local (country) board for these countries. */
export function hasLocalBoards(countries: string[]): boolean {
  const cs = countries.map((c) => c.toUpperCase());
  return EXTERNAL_BOARDS.some((b) => b.countries.some((c) => cs.includes(c)));
}

function norm(s: string): string {
  return s
    .toLowerCase()
    .normalize('NFD')
    .replace(/[̀-ͯ]/g, '')
    .replace(/[^a-z ]/g, ' ')
    .replace(/\s+/g, ' ')
    .trim();
}

const COUNTRY_NAMES: Record<string, string> = {
  KE: 'Kenya',
  UG: 'Uganda',
  TZ: 'Tanzania',
  RW: 'Rwanda',
  ET: 'Ethiopia',
  NG: 'Nigeria',
  GH: 'Ghana',
  ZA: 'South Africa',
  BI: 'Burundi',
  MW: 'Malawi',
  ZM: 'Zambia',
};

function countryLabelFor(cc: string): string {
  return COUNTRY_NAMES[cc] ?? '';
}

// Main towns for the countries above.
// prettier-ignore
const TOWNS: Record<string, string> = {
  nairobi: 'KE', mombasa: 'KE', kisumu: 'KE', nakuru: 'KE', eldoret: 'KE', thika: 'KE',
  malindi: 'KE', machakos: 'KE', nyeri: 'KE', meru: 'KE', kakamega: 'KE', kisii: 'KE',
  kampala: 'UG', entebbe: 'UG', jinja: 'UG', gulu: 'UG', mbarara: 'UG', mbale: 'UG',
  'dar es salaam': 'TZ', dar: 'TZ', arusha: 'TZ', dodoma: 'TZ', mwanza: 'TZ',
  zanzibar: 'TZ', moshi: 'TZ', tanga: 'TZ', mbeya: 'TZ', morogoro: 'TZ',
  kigali: 'RW', musanze: 'RW', huye: 'RW', rubavu: 'RW',
  'addis ababa': 'ET', addis: 'ET', 'dire dawa': 'ET', 'bahir dar': 'ET', hawassa: 'ET', mekelle: 'ET',
  lagos: 'NG', abuja: 'NG', ibadan: 'NG', kano: 'NG', 'port harcourt': 'NG', 'benin city': 'NG',
  accra: 'GH', kumasi: 'GH', tamale: 'GH', takoradi: 'GH',
  johannesburg: 'ZA', 'cape town': 'ZA', durban: 'ZA', pretoria: 'ZA',
};

// prettier-ignore
const COUNTRY_WORDS: Record<string, string> = {
  kenya: 'KE', uganda: 'UG', tanzania: 'TZ', rwanda: 'RW', ethiopia: 'ET', uhabeshi: 'ET',
  nigeria: 'NG', ghana: 'GH', 'south africa': 'ZA', 'afrika kusini': 'ZA',
};

/** The country a typed place names ("Nairobi", "Kampala, Uganda", "Kenya"), if known. */
export function countryFromPlace(place: string): string | undefined {
  const n = norm(place);
  if (!n) return undefined;
  if (TOWNS[n]) return TOWNS[n];
  if (COUNTRY_WORDS[n]) return COUNTRY_WORDS[n];
  // "Westlands, Nairobi" / "Kampala Uganda": check each comma part, then words.
  for (const part of place.split(',').map(norm).reverse()) {
    if (COUNTRY_WORDS[part]) return COUNTRY_WORDS[part];
    if (TOWNS[part]) return TOWNS[part];
  }
  for (const key of [...Object.keys(TOWNS), ...Object.keys(COUNTRY_WORDS)]) {
    if (` ${n} `.includes(` ${key} `)) return TOWNS[key] ?? COUNTRY_WORDS[key];
  }
  return undefined;
}
