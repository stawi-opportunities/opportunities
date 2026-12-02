import { describe, expect, it } from 'vitest';
import {
  buildJobPosting,
  buildMeta,
  escapeHtml,
  headTags,
  isExpired,
  jsonForScript,
  locationParts,
  plainText,
  redistributionForbidden,
  renderArticle,
  truncate,
  type JobSnapshot,
} from '../../../functions/_lib/job-page';

import brand from '../../data/brand.json';

const NOW = Date.parse('2026-11-29T09:00:00Z');
const URL_ = 'https://stawicv.com/jobs/data-analyst-1/';

function snap(over: Partial<JobSnapshot> = {}): JobSnapshot {
  return {
    kind: 'job',
    id: 'canon-1',
    slug: 'data-analyst-1',
    title: 'Data Analyst',
    description: '<p>Analyse data.</p>',
    issuing_entity: 'Safaricom',
    apply_url: 'https://www.brightermonday.co.ke/listings/x',
    posted_at: '2026-11-27T00:00:00Z',
    deadline: '2026-12-27T00:00:00Z',
    anchor_location: { country: 'KE', region: 'Kenya', city: 'Nairobi' },
    remote: false,
    attributes: { employment_type: 'full_time' },
    ...over,
  };
}

const ld = (s: JobSnapshot) =>
  buildJobPosting(s, { url: URL_, descriptionHtml: '<p>Analyse data.</p>', now: NOW, siteUrl: 'x' });

describe('jsonForScript', () => {
  it('cannot close the script element or open a comment', () => {
    const out = jsonForScript({ d: '</script><script>alert(1)</script><!-- -->', l: ' ' });
    expect(out).not.toMatch(/<\/script|<!--|<|>/i);
    expect(JSON.parse(out)).toEqual({ d: '</script><script>alert(1)</script><!-- -->', l: ' ' });
  });
});

describe('buildJobPosting', () => {
  it('has Google’s required and recommended fields with schema.org enums', () => {
    expect(ld(snap())).toEqual({
      '@context': 'https://schema.org',
      '@type': 'JobPosting',
      title: 'Data Analyst',
      description: '<p>Analyse data.</p>',
      datePosted: '2026-11-27T00:00:00Z',
      validThrough: '2026-12-27T23:59:59Z',
      url: URL_,
      identifier: { '@type': 'PropertyValue', name: brand.name, value: 'canon-1' },
      hiringOrganization: { '@type': 'Organization', name: 'Safaricom' },
      directApply: false,
      employmentType: 'FULL_TIME',
      jobLocation: {
        '@type': 'Place',
        address: { '@type': 'PostalAddress', addressLocality: 'Nairobi', addressCountry: 'KE' },
      },
      potentialAction: {
        '@type': 'ApplyAction',
        target: { '@type': 'EntryPoint', url: 'https://www.brightermonday.co.ke/listings/x' },
      },
    });
  });

  it('omits validThrough without a future source deadline', () => {
    expect(ld(snap({ deadline: undefined }))).not.toHaveProperty('validThrough');
    expect(ld(snap({ deadline: 'not a date' }))).not.toHaveProperty('validThrough');
    expect(ld(snap({ deadline: '2026-11-01T00:00:00Z' }))).not.toHaveProperty('validThrough');
  });

  it('normalises dates to ISO 8601; date-only deadlines run to the end of that day', () => {
    const out = ld(snap({ posted_at: 'Nov 27, 2026 10:00 GMT', deadline: '2026-12-27' }))!;
    expect(out.datePosted).toBe('2026-11-27T10:00:00Z');
    expect(out.validThrough).toBe('2026-12-27T23:59:59Z');
    const timed = ld(snap({ deadline: '2026-12-27T15:30:00Z' }))!;
    expect(timed.validThrough).toBe('2026-12-27T15:30:00Z');
  });

  it('has no JobPosting without a location unless the job is remote', () => {
    expect(ld(snap({ anchor_location: {} }))).toBeNull();
    expect(ld(snap({ anchor_location: {}, remote: true }))!.jobLocationType).toBe('TELECOMMUTE');
  });

  it('omits employmentType values schema.org does not define', () => {
    expect(ld(snap({ attributes: { employment_type: 'seasonal' } }))).not.toHaveProperty('employmentType');
  });

  it('remote jobs are TELECOMMUTE with an applicant country', () => {
    const out = ld(snap({ remote: true }))!;
    expect(out.jobLocationType).toBe('TELECOMMUTE');
    expect(out.applicantLocationRequirements).toEqual({ '@type': 'Country', name: 'Kenya' });
  });

  it('baseSalary only with an amount and an ISO currency, unit from salary_period', () => {
    expect(
      ld(snap({ amount_min: 120000, amount_max: 180000, currency: 'KES', attributes: { salary_period: 'month' } }))!
        .baseSalary
    ).toEqual({
      '@type': 'MonetaryAmount',
      currency: 'KES',
      value: { '@type': 'QuantitativeValue', unitText: 'MONTH', minValue: 120000, maxValue: 180000 },
    });
    expect(ld(snap({ amount_min: 5, currency: '' }))).not.toHaveProperty('baseSalary');
  });

  it('is null when a required field is missing', () => {
    expect(ld(snap({ posted_at: undefined }))).toBeNull();
    expect(ld(snap({ issuing_entity: '' }))).toBeNull();
    expect(
      buildJobPosting(snap(), { url: URL_, descriptionHtml: '  ', now: NOW, siteUrl: 'x' })
    ).toBeNull();
  });

  it('ignores non-http apply URLs', () => {
    expect(ld(snap({ apply_url: 'javascript:alert(1)' }))).not.toHaveProperty('potentialAction');
  });
});

describe('meta and head', () => {
  it('title, description and canonical describe the job', () => {
    const m = buildMeta(snap(), URL_);
    expect(m.title).toBe(`Data Analyst at Safaricom · ${brand.name}`);
    expect(m.description).toBe('Safaricom is hiring a Data Analyst in Nairobi, Kenya. Analyse data.');
    expect(m.canonical).toBe(URL_);
  });

  it('decodes entities in scraped titles and escapes everything it emits', () => {
    const m = buildMeta(snap({ title: 'IT &amp; Ops "<b>"' }), URL_);
    expect(m.title).toBe(`IT & Ops "<b>" at Safaricom · ${brand.name}`);
    const head = headTags(m, { noindex: true });
    expect(head).toContain(`<title>IT &amp; Ops &quot;&lt;b&gt;&quot; at Safaricom · ${brand.name}</title>`);
    expect(head).toContain('<meta name="robots" content="noindex">');
    expect(headTags(m, { noindex: false })).not.toContain('robots');
  });

  it('keeps descriptions under 160 characters on a word boundary', () => {
    const d = buildMeta(snap({ description: `<p>${'word '.repeat(80)}</p>` }), URL_).description;
    expect(d.length).toBeLessThanOrEqual(160);
    expect(d.endsWith('…')).toBe(true);
    expect(truncate('short', 160)).toBe('short');
  });

  it('plainText strips markup and scripts', () => {
    expect(plainText('<p>a&amp;b</p><script>x()</script><li>c</li>')).toBe('a&b c');
  });
});

describe('article and status inputs', () => {
  it('humanises raw region codes in the place line and JSON-LD', () => {
    const s = snap({ anchor_location: { country: 'ZA', region: 'southern_africa', city: '' } });
    expect(locationParts(s).region).toBe('Southern Africa');
    expect(ld(s)!.jobLocation).toEqual({
      '@type': 'Place',
      address: { '@type': 'PostalAddress', addressRegion: 'Southern Africa', addressCountry: 'ZA' },
    });
    expect(locationParts(snap({ anchor_location: { region: 'east-africa' } })).region).toBe('East Africa');
    // Real names are left alone.
    expect(locationParts(snap({ anchor_location: { region: 'Rift Valley' } })).region).toBe('Rift Valley');
  });

  it('dedupes a region that repeats the country', () => {
    expect(locationParts(snap())).toEqual({ city: 'Nairobi', region: undefined, country: 'KE', countryName: 'Kenya' });
  });

  it('isExpired only for a past source deadline day (open all of its last day)', () => {
    expect(isExpired(snap(), NOW)).toBe(false);
    // NOW is 2026-11-29T09:00Z: a deadline of that day (date-only or midnight) is still open.
    expect(isExpired(snap({ deadline: '2026-11-29' }), NOW)).toBe(false);
    expect(isExpired(snap({ deadline: '2026-11-29T00:00:00Z' }), NOW)).toBe(false);
    expect(isExpired(snap({ deadline: '2026-11-28T23:00:00Z' }), NOW)).toBe(true);
    expect(isExpired(snap({ deadline: '2026-11-01T00:00:00Z' }), NOW)).toBe(true);
    expect(isExpired(snap({ deadline: undefined }), NOW)).toBe(false);
  });

  it('renders an escaped h1 without the kind badge inside it', () => {
    const html = renderArticle(snap({ title: '<img src=x onerror=alert(1)>' }), '<p>d</p>', NOW);
    expect(html).toContain(`<h1 class="mt-4 break-words text-4xl [overflow-wrap:anywhere] sm:text-5xl">${escapeHtml('<img src=x onerror=alert(1)>')}</h1>`);
    expect(html).not.toContain('<img src=x');
    expect(html).toContain('Full-time');
    expect(html).not.toContain('full_time');
  });

  it('mirrors the island: facts, the destination on the apply button, a phone apply bar', () => {
    const html = renderArticle(snap(), '<p>d</p>', NOW);
    expect(html).toContain('data-testid="job-facts"');
    expect(html.match(/data-testid="apply-button"/g)).toHaveLength(2);
    expect(html).toMatch(/Apply on [a-z0-9.-]+\./);
    expect(html).toContain('lg:hidden');
  });
});

describe('sources that forbid redistribution', () => {
  it('carry no JobPosting JSON-LD (Himalayas terms), while other boards do', () => {
    const himalayas = snap({ apply_url: 'https://himalayas.app/companies/acme/jobs/dev?utm_source=api' });
    expect(redistributionForbidden(himalayas)).toBe(true);
    expect(redistributionForbidden(snap({ apply_url: 'https://www.himalayas.app/x' }))).toBe(true);
    expect(buildJobPosting(himalayas, { url: URL_, descriptionHtml: '<p>Analyse data.</p>', now: NOW, siteUrl: 'x' })).toBeNull();
    expect(redistributionForbidden(snap({ apply_url: 'https://nothimalayas.app/x' }))).toBe(false);
    expect(redistributionForbidden(snap())).toBe(false);
    expect(ld(snap())).not.toBeNull();
  });

  it('are recognised by the source stamp, not by where the apply URL points', () => {
    const enriched = snap({
      apply_url: 'https://careers.acme.example/jobs/dev',
      attributes: { source_terms: 'no_redistribution' },
    });
    expect(redistributionForbidden(enriched)).toBe(true);
    expect(buildJobPosting(enriched, { url: URL_, descriptionHtml: '<p>Analyse data.</p>', now: NOW, siteUrl: 'x' })).toBeNull();
    const linkBack = snap({ apply_url: 'https://remoteok.com/remote-jobs/1', attributes: { source_terms: 'link_back' } });
    expect(redistributionForbidden(linkBack)).toBe(false);
  });
});
