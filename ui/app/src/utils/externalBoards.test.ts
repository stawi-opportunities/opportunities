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
    expect(boardLinks({ q: 'driver', countries: ['US'] }).map((l) => l.id)).toEqual(['linkedin']);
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
    { q: 'cruise ship waiter', want: 'allcruisejobs' },
    { q: 'offshore driller', want: 'rigzone' },
    { q: 'nurse', want: 'nhs-jobs' },
    { q: 'teacher', want: 'tes' },
    { q: 'police officer', want: 'un-careers' },
    { q: 'intelligence officer', want: 'fbi' },
    { q: 'hotel housekeeping', want: 'four-seasons' },
    { q: 'freight forwarding', want: 'dsv' },
  ])('$q offers $want', ({ q, want }) => {
    expect(ids(q)).toContain(want);
  });

  it('follows the keyword, never a plain search', () => {
    expect(ids('')).not.toContain('emirates-group');
    expect(ids('driver')).toEqual(
      expect.not.arrayContaining(['emirates-group', 'nhs-jobs', 'rigzone', 'fbi'])
    );
    expect(ids('security guard')).not.toContain('fbi');
    expect(ids('business intelligence analyst')).not.toContain('cia');
    expect(ids('cook')).not.toContain('four-seasons');
  });

  it('keeps local boards first and offers at most two sector boards', () => {
    const got = ids('nurse', ['KE']);
    expect(got[0]).toBe('brightermonday-ke');
    const sector = got.filter((id) => EXTERNAL_BOARDS.find((b) => b.id === id)?.sector);
    expect(sector.length).toBeLessThanOrEqual(2);
    expect(ids('fbi special agent')).toContain('linkedin');
  });

  it('a sector board with countries needs one of them', () => {
    expect(ids('nurse', ['ZA'])).toContain('mediclinic');
    expect(ids('nurse', ['KE'])).not.toContain('mediclinic');
  });

  it('carries the keyword into a sector search', () => {
    const href = boardLinks({ q: 'cabin crew', countries: ['KE'] }).find(
      (l) => l.id === 'emirates-group'
    )?.href;
    expect(href).toBe('https://www.emiratesgroupcareers.com/search-and-apply/?keyword=cabin+crew');
  });
});
