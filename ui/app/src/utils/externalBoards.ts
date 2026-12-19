// Link-out registry: other job boards that serve a country, so seekers can
// carry their search over when our own list is thin.
//
// A link-out is the fallback for a board whose listings we do not crawl:
// one that answers the crawler with a challenge, captcha, login or ban
// (never bypassed), one that asked us to stop (the crawl opt-out list), or
// one not yet reviewed for crawling (robots.txt and site terms no longer
// decide, owner's rule of 2026-12-09). The only thing built here is an
// outbound URL the seeker's own browser opens. Keep this list small and reviewed: add a board only after
// opening its URL pattern once by hand and confirming it lands on that
// board's search (or jobs page). Never add these links to sitemaps or
// JobPosting structured data.

import { countryName } from './countryName';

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
  /**
   * A sector board (airlines, the sea, oil and gas, health, teaching,
   * government and security): offered only when the seeker's keyword
   * matches, whatever their country.
   */
  sector?: RegExp;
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

/** A keyword as boards write it in a path: "Truck Driver" -> "truck-driver". */
function slug(s: string): string {
  return encodeURIComponent(s.toLowerCase().replace(/[\s/]+/g, '-'));
}

// Indeed's country sites use /jobs?q=&l=. They block automated visits, so
// the pattern is Indeed's long-standing public one rather than re-checked.
function indeed(cc: string, host = `${cc.toLowerCase()}.indeed.com`): ExternalBoard {
  return {
    id: `indeed-${cc.toLowerCase()}`,
    name: 'Indeed',
    countries: [cc],
    search: (q, town) => withParams(`https://${host}/jobs`, { q, l: town }),
    landing: `https://${host}/`,
  };
}

// Computrabajo: one site per country, /trabajo-de-<what>.
function computrabajo(cc: string): ExternalBoard {
  const origin = `https://${cc.toLowerCase()}.computrabajo.com`;
  return {
    id: `computrabajo-${cc.toLowerCase()}`,
    name: 'Computrabajo',
    countries: [cc],
    search: (q) => `${origin}/trabajo-de-${slug(q)}`,
    landing: `${origin}/`,
  };
}

/**
 * Main boards of the larger countries, the public employment service where
 * it serves everyone. Links only: several refuse automated visits (Naukri,
 * Catho, InfoJobs Spain, Computrabajo), so they are opened by the seeker,
 * never read by us. Checked on 2026-12-19; a board whose search could not be
 * confirmed (SEEK, Jobstreet, Jobsdb, StepStone, HelloWork, Pracuj, Bayt,
 * Rozee, Find a job, Job Bank) is linked by its front page.
 */
const WORLD_BOARDS: readonly ExternalBoard[] = [
  {
    id: 'usajobs',
    name: 'USAJOBS',
    countries: ['US'],
    search: (q, town) => withParams('https://www.usajobs.gov/Search/Results', { k: q, l: town }),
    landing: 'https://www.usajobs.gov/',
  },
  indeed('US', 'www.indeed.com'),
  {
    id: 'reed',
    name: 'Reed',
    countries: ['GB'],
    search: (q, town) =>
      `https://www.reed.co.uk/jobs/${slug(q)}-jobs${town ? `-in-${slug(town)}` : ''}`,
    landing: 'https://www.reed.co.uk/',
  },
  {
    id: 'findajob',
    name: 'Find a job (GOV.UK)',
    countries: ['GB'],
    landing: 'https://findajob.dwp.gov.uk/',
  },
  indeed('GB', 'uk.indeed.com'),
  {
    id: 'jobbank-ca',
    name: 'Job Bank',
    countries: ['CA'],
    landing: 'https://www.jobbank.gc.ca/',
  },
  indeed('CA'),
  { id: 'seek-au', name: 'SEEK', countries: ['AU'], landing: 'https://www.seek.com.au/' },
  indeed('AU'),
  { id: 'seek-nz', name: 'SEEK', countries: ['NZ'], landing: 'https://www.seek.co.nz/' },
  {
    id: 'naukri',
    name: 'Naukri',
    countries: ['IN'],
    search: (q, town) => `https://www.naukri.com/${slug(q)}-jobs${town ? `-in-${slug(town)}` : ''}`,
    landing: 'https://www.naukri.com/',
  },
  {
    id: 'ncs-in',
    name: 'National Career Service',
    countries: ['IN'],
    landing: 'https://www.ncs.gov.in/',
  },
  { id: 'apna', name: 'apna', countries: ['IN'], landing: 'https://www.apna.co/jobs' },
  indeed('IN'),
  {
    id: 'jobstreet-ph',
    name: 'Jobstreet',
    countries: ['PH'],
    landing: 'https://ph.jobstreet.com/',
  },
  {
    id: 'kalibrr',
    name: 'Kalibrr',
    countries: ['PH', 'ID'],
    search: (q) => `https://www.kalibrr.com/home/te/${slug(q)}`,
    landing: 'https://www.kalibrr.com/',
  },
  indeed('PH'),
  {
    id: 'jobstreet-id',
    name: 'Jobstreet',
    countries: ['ID'],
    landing: 'https://id.jobstreet.com/',
  },
  {
    id: 'jobstreet-my',
    name: 'Jobstreet',
    countries: ['MY'],
    landing: 'https://my.jobstreet.com/',
  },
  {
    id: 'jobstreet-sg',
    name: 'Jobstreet',
    countries: ['SG'],
    landing: 'https://sg.jobstreet.com/',
  },
  { id: 'jobsdb-th', name: 'Jobsdb', countries: ['TH'], landing: 'https://th.jobsdb.com/' },
  { id: 'jobsdb-hk', name: 'Jobsdb', countries: ['HK'], landing: 'https://hk.jobsdb.com/' },
  {
    id: 'vietnamworks',
    name: 'VietnamWorks',
    countries: ['VN'],
    search: (q) => withParams('https://www.vietnamworks.com/jobs', { q }),
    landing: 'https://www.vietnamworks.com/',
  },
  { id: 'bdjobs', name: 'Bdjobs', countries: ['BD'], landing: 'https://bdjobs.com/h/' },
  {
    id: 'merojob',
    name: 'Merojob',
    countries: ['NP'],
    search: (q) => withParams('https://merojob.com/search', { q }),
    landing: 'https://merojob.com/',
  },
  { id: 'topjobs-lk', name: 'topjobs', countries: ['LK'], landing: 'https://www.topjobs.lk/' },
  { id: 'rozee', name: 'ROZEE.PK', countries: ['PK'], landing: 'https://www.rozee.pk/' },
  indeed('JP'),
  {
    id: 'saramin',
    name: 'Saramin',
    countries: ['KR'],
    search: (q) => withParams('https://www.saramin.co.kr/zf_user/search', { searchword: q }),
    landing: 'https://www.saramin.co.kr/',
  },
  {
    id: 'bayt',
    name: 'Bayt',
    countries: ['AE', 'SA', 'QA', 'KW', 'BH', 'OM', 'JO', 'LB', 'EG'],
    landing: 'https://www.bayt.com/',
  },
  {
    id: 'arbeitsagentur',
    name: 'Bundesagentur für Arbeit',
    countries: ['DE'],
    search: (q, town) =>
      withParams('https://www.arbeitsagentur.de/jobsuche/suche', { was: q, wo: town }),
    landing: 'https://www.arbeitsagentur.de/jobsuche/',
  },
  {
    id: 'stepstone-de',
    name: 'StepStone',
    countries: ['DE'],
    landing: 'https://www.stepstone.de/',
  },
  indeed('DE'),
  {
    id: 'france-travail',
    name: 'France Travail',
    countries: ['FR'],
    search: (q) =>
      withParams('https://candidat.francetravail.fr/offres/recherche', { motsCles: q }),
    landing: 'https://candidat.francetravail.fr/offres/recherche',
  },
  { id: 'hellowork', name: 'HelloWork', countries: ['FR'], landing: 'https://www.hellowork.com/' },
  indeed('FR'),
  {
    id: 'infojobs-es',
    name: 'InfoJobs',
    countries: ['ES'],
    search: (q) =>
      withParams('https://www.infojobs.net/jobsearch/search-results/list.xhtml', { keyword: q }),
    landing: 'https://www.infojobs.net/',
  },
  indeed('ES'),
  {
    id: 'infojobs-it',
    name: 'InfoJobs',
    countries: ['IT'],
    search: (q) => `https://www.infojobs.it/offerte-lavoro/${slug(q)}`,
    landing: 'https://www.infojobs.it/',
  },
  indeed('IT'),
  indeed('NL'),
  { id: 'pracuj', name: 'Pracuj.pl', countries: ['PL'], landing: 'https://www.pracuj.pl/' },
  {
    id: 'platsbanken',
    name: 'Platsbanken',
    countries: ['SE'],
    search: (q) => withParams('https://arbetsformedlingen.se/platsbanken/annonser', { q }),
    landing: 'https://arbetsformedlingen.se/platsbanken/',
  },
  {
    id: 'arbeidsplassen',
    name: 'Arbeidsplassen',
    countries: ['NO'],
    search: (q) => withParams('https://arbeidsplassen.nav.no/stillinger', { q }),
    landing: 'https://arbeidsplassen.nav.no/stillinger',
  },
  {
    id: 'catho',
    name: 'Catho',
    countries: ['BR'],
    search: (q) => `https://www.catho.com.br/vagas/${slug(q)}/`,
    landing: 'https://www.catho.com.br/vagas/',
  },
  {
    id: 'vagas',
    name: 'Vagas.com',
    countries: ['BR'],
    search: (q) => `https://www.vagas.com.br/vagas-de-${slug(q)}`,
    landing: 'https://www.vagas.com.br/',
  },
  indeed('BR'),
  computrabajo('MX'),
  indeed('MX'),
  computrabajo('CO'),
  computrabajo('AR'),
  computrabajo('PE'),
  computrabajo('CL'),
];

// Sector keywords: what a seeker types when looking for that sector's work,
// in English and Swahili. Narrow on purpose: an everyday search (a school
// driver, a county government job, cooking oil sales, a security guard)
// must not pull in a board for another trade.
const AVIATION =
  /\b(pilots?|cabin crew|flight attendants?|air hostess(es)?|airlines?|aviation|aircraft|rubani|marubani|(m|wa)hudumu wa ndege)\b/i;
const CRUISE = /\b(cruise|seafarers?|seam[ae]n|deckhands?|maritime|baharia|mabaharia)\b/i;
const OIL_GAS =
  /\b(oil (and|&) gas|oil ?field|oil rigs?|offshore rigs?|petroleum|drilling|drillers?|roustabouts?|refinery)\b/i;
const HEALTH_ABROAD =
  /\b(nurses?|nursing|doctors?|physicians?|midwi(fe|ves)|caregivers?|healthcare|muuguzi|wauguzi|daktari|madaktari)\b/i;
const TEACHING = /\b(teachers?|teaching|tutors?|lecturers?|educators?|mwalimu|walimu)\b/i;
const UN = /\b(united nations|un careers|peacekeep\w*|police officers?|military officers?)\b/i;
const FBI = /\b(fbi|special agents?)\b/i;
const CIA = /\b(cia|intelligence (officer|agency|service)s?)\b/i;
const UK_CIVIL_SERVICE = /\b(civil service|civil servants?)\b/i;
const UK_INTELLIGENCE = /\b(mi5|mi6|sis|gchq)\b/i;
const MOSSAD = /\b(mossad)\b/i;
const HOTELS = /\b(hotels?|hoteli|hospitality|housekeep\w*|concierge|resorts?)\b/i;
const FREIGHT =
  /\b(logistics|freight|warehouse|forwarding|supply chain|clearing (and|&) forwarding|clearing agents?)\b/i;

/**
 * Sector boards left out of the crawl while site terms gated it (read
 * 2026-12-04 while onboarding sector sources): employers' own career sites
 * and specialist boards, linked so a seeker can carry the search over until
 * their paused seeds are reviewed, and kept after for those that refuse
 * the crawler.
 * Patterns opened once by hand 2026-12-04.
 */
const SECTOR_BOARDS: readonly ExternalBoard[] = [
  {
    id: 'emirates-group',
    name: 'Emirates Group Careers',
    countries: [],
    sector: AVIATION,
    search: (q) =>
      withParams('https://www.emiratesgroupcareers.com/search-and-apply/', { keyword: q }),
    landing: 'https://www.emiratesgroupcareers.com/search-and-apply/',
  },
  {
    id: 'qatar-airways',
    name: 'Qatar Airways Careers',
    countries: [],
    sector: AVIATION,
    landing: 'https://careers.qatarairways.com/global/SearchJobs',
  },
  {
    id: 'allcruisejobs',
    name: 'All Cruise Jobs',
    countries: [],
    sector: CRUISE,
    // The term is a path segment: a slash in it would be another segment.
    search: (q) =>
      `https://www.allcruisejobs.com/search/${encodeURIComponent(q.replace(/\//g, ' '))}/`,
    landing: 'https://www.allcruisejobs.com/',
  },
  {
    id: 'rigzone',
    name: 'Rigzone',
    countries: [],
    sector: OIL_GAS,
    landing: 'https://www.rigzone.com/oil/jobs/search/',
  },
  {
    id: 'nhs-jobs',
    name: 'NHS Jobs (UK)',
    countries: [],
    sector: HEALTH_ABROAD,
    search: (q) => withParams('https://www.jobs.nhs.uk/candidate/search/results', { keyword: q }),
    landing: 'https://www.jobs.nhs.uk/candidate/search',
  },
  {
    id: 'mediclinic',
    name: 'Mediclinic Careers',
    countries: ['ZA', 'NA', 'BW'],
    sector: HEALTH_ABROAD,
    landing: 'https://careers.mediclinic.com/SouthernAfrica/',
  },
  {
    id: 'tes',
    name: 'Tes',
    countries: [],
    sector: TEACHING,
    search: (q) => withParams('https://www.tes.com/jobs/search', { keywords: q }),
    landing: 'https://www.tes.com/jobs',
  },
  {
    id: 'teachaway',
    name: 'Teach Away',
    countries: [],
    sector: TEACHING,
    landing: 'https://www.teachaway.com/teaching-jobs-abroad',
  },
  {
    id: 'un-careers',
    name: 'UN Careers',
    countries: [],
    sector: UN,
    landing: 'https://careers.un.org/',
  },
  {
    id: 'fbi',
    name: 'FBI Jobs (US)',
    countries: [],
    sector: FBI,
    landing: 'https://www.fbijobs.gov/openings',
  },
  {
    id: 'cia',
    name: 'CIA Careers (US)',
    countries: [],
    sector: CIA,
    landing: 'https://www.cia.gov/careers/',
  },
  {
    id: 'uk-civil-service',
    name: 'Civil Service Jobs (UK)',
    countries: [],
    sector: UK_CIVIL_SERVICE,
    landing: 'https://www.civilservicejobs.service.gov.uk/csr/index.cgi',
  },
  {
    id: 'mi5',
    name: 'MI5 Careers (UK)',
    countries: [],
    sector: UK_INTELLIGENCE,
    landing: 'https://www.mi5.gov.uk/careers',
  },
  {
    id: 'sis',
    name: 'SIS Careers (UK)',
    countries: [],
    sector: UK_INTELLIGENCE,
    landing: 'https://www.sis.gov.uk/careers',
  },
  {
    id: 'mossad',
    name: 'Mossad Careers (Israel)',
    countries: [],
    sector: MOSSAD,
    landing: 'https://www.mossad.gov.il/jobs-lobby',
  },
  {
    id: 'four-seasons',
    name: 'Four Seasons Careers',
    countries: [],
    sector: HOTELS,
    search: (q) =>
      withParams('https://careers.fourseasons.com/us/en/search-results', { keywords: q }),
    landing: 'https://careers.fourseasons.com/us/en/search-results',
  },
  {
    id: 'dsv',
    name: 'DSV Careers',
    countries: [],
    sector: FREIGHT,
    search: (q) => withParams('https://jobs.dsv.com/search/', { q }),
    landing: 'https://jobs.dsv.com/search/',
  },
];

/** Most sector boards offered for one search. */
const MAX_SECTOR_LINKS = 2;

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
  indeed('ZA'),
  indeed('NG'),
  ...WORLD_BOARDS,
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
  ...SECTOR_BOARDS,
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

/** Longest keyword or town carried into a link or the heading. */
const MAX_Q = 80;

export function clean(s: string | undefined): string {
  return (s ?? '').replace(/\s+/g, ' ').trim().slice(0, MAX_Q);
}

/**
 * Outbound links for a search. Only boards serving the given countries are
 * returned (global boards always), at most one link per board name, local
 * boards first, then up to two sector boards the keyword names (a pilot
 * search gets airline careers sites), then the global ones. With no country
 * nothing country-specific is guessed.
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
  const general = EXTERNAL_BOARDS.filter((b) => !b.sector);
  const global = general.filter((b) => b.countries.length === 0);
  // Sector boards follow the keyword, not the country (a nurse in Kenya
  // may look at NHS Jobs); one with countries still needs one of them. One
  // board per sector first, so "teacher hotel" gets Tes and Four Seasons.
  const matching = q
    ? EXTERNAL_BOARDS.filter(
        (b) =>
          b.sector?.test(q) &&
          (b.countries.length === 0 || b.countries.some((c) => countries.includes(c)))
      )
    : [];
  const firstPerSector = matching.filter(
    (b, i) => matching.findIndex((o) => o.sector === b.sector) === i
  );
  const sector = [...new Set([...firstPerSector, ...matching])].slice(0, MAX_SECTOR_LINKS);
  // Local boards fill what is left, keeping room for the sector and global
  // ones.
  const local = general.filter((b) => b.countries.some((c) => countries.includes(c)));
  const localRoom = Math.max(0, max - sector.length - global.length);
  for (const b of [...local, ...sector, ...global]) {
    if (seen.has(b.name)) continue;
    if (local.includes(b) && out.length >= localRoom) continue;
    seen.add(b.name);
    // Town only makes sense on a board for that one country.
    const t = countries.length === 1 ? town : '';
    const href = q && b.search ? b.search(q, t, countryLabel) : b.landing;
    out.push({ id: b.id, name: b.name, href });
    if (out.length >= max) break;
  }
  return out;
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

function countryLabelFor(cc: string): string {
  const name = countryName(cc);
  return name === cc ? '' : name;
}

// Main towns of the countries with boards of their own.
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
  'new york': 'US', 'los angeles': 'US', chicago: 'US', houston: 'US', 'new mexico': 'US',
  london: 'GB', manchester: 'GB', birmingham: 'GB', leeds: 'GB', glasgow: 'GB',
  toronto: 'CA', vancouver: 'CA', montreal: 'CA', calgary: 'CA', ontario: 'CA', 'british columbia': 'CA',
  sydney: 'AU', melbourne: 'AU', brisbane: 'AU', perth: 'AU', auckland: 'NZ',
  mumbai: 'IN', delhi: 'IN', bengaluru: 'IN', bangalore: 'IN', hyderabad: 'IN', chennai: 'IN', kolkata: 'IN', pune: 'IN',
  manila: 'PH', cebu: 'PH', davao: 'PH', 'quezon city': 'PH', jakarta: 'ID', surabaya: 'ID',
  'kuala lumpur': 'MY', bangkok: 'TH', hanoi: 'VN', 'ho chi minh city': 'VN', dhaka: 'BD',
  kathmandu: 'NP', colombo: 'LK', karachi: 'PK', lahore: 'PK', islamabad: 'PK', tokyo: 'JP', osaka: 'JP', seoul: 'KR',
  dubai: 'AE', 'abu dhabi': 'AE', riyadh: 'SA', jeddah: 'SA', doha: 'QA', cairo: 'EG',
  berlin: 'DE', hamburg: 'DE', munich: 'DE', munchen: 'DE', frankfurt: 'DE', paris: 'FR', lyon: 'FR', marseille: 'FR',
  madrid: 'ES', barcelona: 'ES', rome: 'IT', milan: 'IT', amsterdam: 'NL', rotterdam: 'NL', warsaw: 'PL',
  stockholm: 'SE', oslo: 'NO', 'sao paulo': 'BR', 'rio de janeiro': 'BR',
  'mexico city': 'MX', guadalajara: 'MX', bogota: 'CO', medellin: 'CO', 'buenos aires': 'AR', lima: 'PE', santiago: 'CL',
};

// The names of the countries with boards of their own, and other ways
// seekers write them.
// prettier-ignore
const COUNTRY_WORDS: Record<string, string> = {
  ...Object.fromEntries(
    EXTERNAL_BOARDS.filter((b) => !b.sector)
      .flatMap((b) => b.countries)
      .map((cc) => [norm(countryName(cc)), cc])
  ),
  uhabeshi: 'ET', 'afrika kusini': 'ZA',
  usa: 'US', america: 'US', uk: 'GB', england: 'GB', scotland: 'GB', wales: 'GB', uingereza: 'GB',
  uae: 'AE', deutschland: 'DE', espana: 'ES', italia: 'IT', brasil: 'BR', vietnam: 'VN',
};

const PLACE_KEYS = [...Object.keys(TOWNS), ...Object.keys(COUNTRY_WORDS)].sort(
  (a, b) => b.length - a.length
);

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
  // Longest names first, so "bahir dar" wins over "dar".
  for (const key of PLACE_KEYS) {
    if (` ${n} `.includes(` ${key} `)) return TOWNS[key] ?? COUNTRY_WORDS[key];
  }
  return undefined;
}
