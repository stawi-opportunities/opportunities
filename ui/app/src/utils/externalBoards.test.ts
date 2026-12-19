import { describe, expect, it } from 'vitest';
import { EXTERNAL_BOARDS, boardLinks, countryFromPlace } from './externalBoards';

const byId = (links: { id: string; href: string }[], id: string) =>
  links.find((l) => l.id === id)?.href;

describe('EXTERNAL_BOARDS registry', () => {
  it('has unique ids and only https URLs on the boards themselves', () => {
    const ids = EXTERNAL_BOARDS.map((b) => b.id);
    expect(new Set(ids).size).toBe(ids.length);
    for (const b of EXTERNAL_BOARDS) {
      expect(new URL(b.landing).protocol).toBe('https:');
      if (b.search) {
        const u = new URL(b.search('driver', 'Nairobi', 'Kenya'));
        expect(u.protocol).toBe('https:');
        expect(u.hostname).toBe(new URL(b.landing).hostname);
      }
      for (const c of b.countries) expect(c).toMatch(/^[A-Z]{2}$/);
    }
  });

  it('lists no BrighterMonday Tanzania (the domain now redirects elsewhere)', () => {
    expect(EXTERNAL_BOARDS.some((b) => b.landing.includes('brightermonday.co.tz'))).toBe(false);
  });
});

describe('boardLinks', () => {
  it.each([
    {
      name: 'Kenya keyword + town: BrighterMonday search with where=',
      query: { q: 'driver', town: 'Mombasa', countries: ['KE'] },
      id: 'brightermonday-ke',
      href: 'https://www.brightermonday.co.ke/jobs?q=driver&where=Mombasa',
    },
    {
      name: 'Uganda keyword only',
      query: { q: 'nurse', countries: ['UG'] },
      id: 'brightermonday-ug',
      href: 'https://www.brightermonday.co.ug/jobs?q=nurse',
    },
    {
      name: 'Nigeria: Jobberman',
      query: { q: 'accountant', town: 'Lagos', countries: ['NG'] },
      id: 'jobberman-ng',
      href: 'https://www.jobberman.com/jobs?q=accountant&where=Lagos',
    },
    {
      name: 'Rwanda: Job in Rwanda title search',
      query: { q: 'driver', countries: ['RW'] },
      id: 'jobinrwanda',
      href: 'https://www.jobinrwanda.com/jobs/search-result?filter_titles_field=driver',
    },
    {
      name: 'Ethiopia: GeezJobs search',
      query: { q: 'driver', countries: ['ET'] },
      id: 'geezjobs',
      href: 'https://www.geezjobs.com/search-jobs?q=driver',
    },
    {
      name: 'Landing-only boards ignore the keyword',
      query: { q: 'driver', countries: ['TZ'] },
      id: 'zoomtanzania',
      href: 'https://www.zoomtanzania.net/jobs/',
    },
    {
      name: 'No keyword: landing page even where search exists',
      query: { countries: ['KE'] },
      id: 'brightermonday-ke',
      href: 'https://www.brightermonday.co.ke/jobs',
    },
    {
      name: 'LinkedIn falls back to the country name for location',
      query: { q: 'driver', countries: ['KE'] },
      id: 'linkedin',
      href: 'https://www.linkedin.com/jobs/search/?keywords=driver&location=Kenya',
    },
    {
      name: 'Swahili keyword is encoded, not altered',
      query: { q: 'mhudumu wa hoteli', town: 'Dar es Salaam', countries: ['TZ'] },
      id: 'linkedin',
      href: 'https://www.linkedin.com/jobs/search/?keywords=mhudumu+wa+hoteli&location=Dar+es+Salaam',
    },
  ])('$name', ({ query, id, href }) => {
    expect(byId(boardLinks(query), id)).toBe(href);
  });

  it('only offers boards serving the country, local before global', () => {
    const ids = boardLinks({ q: 'driver', countries: ['KE'] }).map((l) => l.id);
    expect(ids).toEqual(['brightermonday-ke', 'fuzu-ke', 'oneacrefund', 'linkedin']);
    expect(ids).not.toContain('brightermonday-ug');
  });

  it('shows one link per board name across several countries, and drops the town', () => {
    const links = boardLinks({ q: 'driver', town: 'Nairobi', countries: ['KE', 'UG'] });
    const names = links.map((l) => l.name);
    expect(new Set(names).size).toBe(names.length);
    expect(byId(links, 'brightermonday-ke')).toBe('https://www.brightermonday.co.ke/jobs?q=driver');
  });

  it('infers the country from a typed town when none is given', () => {
    const ids = boardLinks({ q: 'driver', town: 'Kampala' }).map((l) => l.id);
    expect(ids[0]).toBe('brightermonday-ug');
  });

  it('treats a typed country name as the country, not a town', () => {
    const links = boardLinks({ q: 'driver', town: 'Kenya' });
    expect(byId(links, 'brightermonday-ke')).toBe('https://www.brightermonday.co.ke/jobs?q=driver');
  });

  it('with no country known offers only the global boards', () => {
    expect(boardLinks({ q: 'driver' }).map((l) => l.id)).toEqual(['linkedin']);
    expect(boardLinks({ q: 'driver', countries: ['IS'] }).map((l) => l.id)).toEqual(['linkedin']);
  });

  it('ignores junk country values and trims long or spaced input', () => {
    const links = boardLinks({
      q: `  driver   ${'x'.repeat(200)}`,
      countries: ['ke ', 'REMOTE', ''],
    });
    const href = byId(links, 'brightermonday-ke')!;
    expect(new URL(href).searchParams.get('q')!.length).toBeLessThanOrEqual(80);
    expect(new URL(href).searchParams.get('q')!.startsWith('driver x')).toBe(true);
  });

  it('cannot be used to build a link to another host', () => {
    const links = boardLinks({
      q: '//evil.example/?a=1#',
      town: 'https://evil.example',
      countries: ['KE'],
    });
    for (const l of links) expect(new URL(l.href).hostname).not.toContain('evil');
  });

  it('respects the max', () => {
    expect(boardLinks({ q: 'x', countries: ['KE', 'UG', 'NG'] }, 3)).toHaveLength(3);
  });
});

describe('boards of the larger countries', () => {
  it('writes a path keyword in lower case with hyphens', () => {
    expect(byId(boardLinks({ q: 'Truck Driver', countries: ['IN'] }), 'naukri')).toBe(
      'https://www.naukri.com/truck-driver-jobs'
    );
  });

  it.each([
    'US',
    'GB',
    'CA',
    'AU',
    'IN',
    'PH',
    'ID',
    'DE',
    'FR',
    'ES',
    'IT',
    'BR',
    'MX',
    'JP',
    'AE',
    'SA',
    'PK',
    'BD',
  ])('%s has a board of its own before the global ones', (cc) => {
    const links = boardLinks({ q: 'driver', countries: [cc] });
    expect(links.length).toBeGreaterThan(1);
    expect(links[0]!.id).not.toBe('linkedin');
    expect(links.at(-1)!.id).toBe('linkedin');
  });

  it.each([
    ['usajobs', 'US', 'Chicago', 'https://www.usajobs.gov/Search/Results?k=truck+driver&l=Chicago'],
    ['reed', 'GB', 'Leeds', 'https://www.reed.co.uk/jobs/truck-driver-jobs-in-leeds'],
    ['naukri', 'IN', '', 'https://www.naukri.com/truck-driver-jobs'],
    ['indeed-gb', 'GB', '', 'https://uk.indeed.com/jobs?q=truck+driver'],
    ['computrabajo-mx', 'MX', '', 'https://mx.computrabajo.com/trabajo-de-truck-driver'],
    ['seek-au', 'AU', 'Sydney', 'https://www.seek.com.au/'],
  ])('%s search link', (id, cc, town, href) => {
    expect(byId(boardLinks({ q: 'truck driver', town, countries: [cc] }), id)).toBe(href);
  });

  it('a keyword cannot add path segments', () => {
    const href = byId(boardLinks({ q: '../../x?y=1#z', countries: ['IN'] }), 'naukri')!;
    expect(new URL(href).pathname.split('/')).toHaveLength(2);
    expect(new URL(href).search).toBe('');
  });
});

describe('countryFromPlace', () => {
  it.each([
    ['Nairobi', 'KE'],
    ['westlands, nairobi', 'KE'],
    ['Kampala Uganda', 'UG'],
    ['Dar es Salaam', 'TZ'],
    ['Addis Ababa', 'ET'],
    ['Kigali', 'RW'],
    ['Accra', 'GH'],
    // Longer names win over the shorter ones inside them ("dar").
    ['Bahir Dar city', 'ET'],
    ['near Dar es Salaam port', 'TZ'],
    ['Dar', 'TZ'],
    ['Tanzania', 'TZ'],
    ['Berlin', 'DE'],
    ['São Paulo', 'BR'],
    ['London, UK', 'GB'],
    ['London, Ontario', 'CA'],
    ['New Mexico', 'US'],
    ['Mexico City', 'MX'],
    ['Philippines', 'PH'],
    ['USA', 'US'],
    ['Indiana', undefined],
    ['', undefined],
    ['Atlantis', undefined],
  ])('%s -> %s', (place, cc) => {
    expect(countryFromPlace(place)).toBe(cc);
  });
});

describe('sector boards', () => {
  const ids = (q: string, countries: string[] = ['KE']) =>
    boardLinks({ q, countries }).map((l) => l.id);

  it.each([
    { q: 'cabin crew', want: 'emirates-group' },
    { q: 'pilot', want: 'qatar-airways' },
    { q: 'mhudumu wa ndege', want: 'emirates-group' },
    { q: 'cruise ship waiter', want: 'allcruisejobs' },
    { q: 'mabaharia', want: 'allcruisejobs' },
    { q: 'offshore driller', want: 'rigzone' },
    { q: 'oil and gas technician', want: 'rigzone' },
    { q: 'nurse', want: 'nhs-jobs' },
    { q: 'wauguzi', want: 'nhs-jobs' },
    { q: 'teacher', want: 'tes' },
    { q: 'police officer', want: 'un-careers' },
    { q: 'fbi special agent', want: 'fbi' },
    { q: 'cia', want: 'cia' },
    { q: 'intelligence officer', want: 'cia' },
    { q: 'civil service', want: 'uk-civil-service' },
    { q: 'mi6', want: 'sis' },
    { q: 'mi5', want: 'mi5' },
    { q: 'mossad', want: 'mossad' },
    { q: 'hotel housekeeping', want: 'four-seasons' },
    { q: 'mpishi wa hoteli', want: 'four-seasons' },
    { q: 'freight forwarding', want: 'dsv' },
    { q: 'clearing and forwarding', want: 'dsv' },
  ])('$q offers $want', ({ q, want }) => {
    expect(ids(q)).toContain(want);
  });

  it.each([
    'driver',
    'security guard',
    'business intelligence analyst',
    'cook',
    'school driver',
    'school cook',
    'county government driver',
    'defence lawyer',
    'army worm',
    'palm oil factory worker',
    'cooking oil sales',
    'land clearing casual',
    'airport taxi driver',
    'shipping clerk',
  ])('%s gets no sector board', (q) => {
    const got = ids(q);
    const sector = got.filter((id) => EXTERNAL_BOARDS.find((b) => b.id === id)?.sector);
    expect(sector).toEqual([]);
  });

  it('offers nothing sector-wise for an empty keyword', () => {
    expect(ids('')).not.toContain('emirates-group');
  });

  it('keeps local boards first, at most two sector boards, and always room for LinkedIn', () => {
    const got = ids('nurse', ['KE']);
    expect(got[0]).toBe('brightermonday-ke');
    for (const [q, countries] of [
      ['police officer', ['NG']],
      ['police officer', ['KE', 'UG']],
      ['fbi special agent', ['KE']],
      ['nurse', ['KE', 'UG', 'TZ']],
    ] as const) {
      const links = ids(q, [...countries]);
      const sector = links.filter((id) => EXTERNAL_BOARDS.find((b) => b.id === id)?.sector);
      expect(sector.length).toBeGreaterThan(0);
      expect(sector.length).toBeLessThanOrEqual(2);
      expect(links).toContain('linkedin');
      expect(links.length).toBeLessThanOrEqual(6);
    }
  });

  it('takes one board per sector first', () => {
    expect(ids('teacher hotel')).toEqual(expect.arrayContaining(['tes', 'four-seasons']));
  });

  it('a sector board with countries needs one of them', () => {
    expect(ids('nurse', ['ZA'])).toContain('mediclinic');
    expect(ids('nurse', ['KE'])).not.toContain('mediclinic');
  });

  it('carries the keyword into a sector search', () => {
    const href = (q: string, id: string) =>
      boardLinks({ q, countries: ['KE'] }).find((l) => l.id === id)?.href;
    expect(href('cabin crew', 'emirates-group')).toBe(
      'https://www.emiratesgroupcareers.com/search-and-apply/?keyword=cabin+crew'
    );
    expect(href('waiter/waitress cruise', 'allcruisejobs')).toBe(
      'https://www.allcruisejobs.com/search/waiter%20waitress%20cruise/'
    );
  });
});
