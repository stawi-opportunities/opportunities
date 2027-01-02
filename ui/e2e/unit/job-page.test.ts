import { describe, expect, it } from 'vitest';
import {
  SITE_NAME,
  buildBreadcrumbs,
  buildJobPosting,
  buildMeta,
  applyPanelHtml,
  escapeHtml,
  headTags,
  isExpired,
  jsonForScript,
  locationParts,
  plainText,
  promoteSectionHeadingsHtml,
  redistributionForbidden,
  renderArticle,
  seoTitle,
  sourceCreditHtml,
  truncate,
  type JobSnapshot,
} from '../../../functions/_lib/job-page';
import { isClosed } from '../../app/src/utils/deadline';
import { rowDate } from '../../app/src/utils/listing';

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
      identifier: { '@type': 'PropertyValue', name: SITE_NAME, value: 'canon-1' },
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

  it('has no JobPosting without a location, remote or not (Google needs a place or an applicant country)', () => {
    expect(ld(snap({ anchor_location: {} }))).toBeNull();
    expect(ld(snap({ anchor_location: {}, remote: true }))).toBeNull();
    expect(ld(snap({ anchor_location: { country: 'NG' }, remote: true }))).toMatchObject({
      jobLocationType: 'TELECOMMUTE',
      applicantLocationRequirements: { '@type': 'Country', name: 'Nigeria' },
    });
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
    // unitText is required: an unknown pay period means no baseSalary rather than a guess.
    expect(ld(snap({ amount_min: 90000, currency: 'KES' }))).not.toHaveProperty('baseSalary');
    expect(
      ld(snap({ amount_min: 90000, currency: 'KES', attributes: { salary_period: 'fortnight' } }))
    ).not.toHaveProperty('baseSalary');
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
    expect(m.title).toBe(`Data Analyst at Safaricom · ${SITE_NAME}`);
    expect(m.image).toBe('https://stawicv.com/images/og-default.png');
    expect(m.description).toBe('Safaricom is hiring a Data Analyst in Nairobi, Kenya. Analyse data.');
    expect(m.canonical).toBe(URL_);
  });

  it('decodes entities in scraped titles and escapes everything it emits', () => {
    const m = buildMeta(snap({ title: 'IT &amp; Ops "<b>"' }), URL_);
    expect(m.title).toBe(`IT & Ops "<b>" at Safaricom · ${SITE_NAME}`);
    const head = headTags(m, { noindex: true });
    expect(head).toContain(`<title>IT &amp; Ops &quot;&lt;b&gt;&quot; at Safaricom · ${SITE_NAME}</title>`);
    expect(head).toContain('<meta name="robots" content="noindex">');
    expect(head).not.toContain('rel="canonical"');
    const open = headTags(m, { noindex: false });
    expect(open).not.toContain('robots');
    expect(open).toContain(`<link rel="canonical" href="${URL_}">`);
    expect(open).toContain('<meta name="twitter:card" content="summary_large_image">');
    expect(open).toContain('<meta property="og:image" content="https://stawicv.com/images/og-default.png">');
  });

  it('titles stay within 60 characters and always end with the brand', () => {
    const long = 'Senior Monitoring, Evaluation, Accountability and Learning Officer';
    const t = buildMeta(snap({ title: long, issuing_entity: 'International Rescue Committee' }), URL_).title;
    expect(t.length).toBeLessThanOrEqual(60);
    expect(t.endsWith(` · ${SITE_NAME}`)).toBe(true);
    expect(t).toContain('…');
    // The company is dropped before the title is cut.
    expect(seoTitle('Accountant', 'A Very Long Company Name Limited Of East Africa', 'job')).toBe(
      `Accountant · ${SITE_NAME}`
    );
    // Other kinds never say "at".
    expect(seoTitle('Mastercard Scholars Program', 'Uni', 'scholarship')).toBe(
      `Mastercard Scholars Program · ${SITE_NAME}`
    );
  });

  it('keeps descriptions within 155 characters on a word boundary', () => {
    const d = buildMeta(snap({ description: `<p>${'word '.repeat(80)}</p>` }), URL_).description;
    expect(d.length).toBeLessThanOrEqual(155);
    expect(d.endsWith('…')).toBe(true);
    expect(truncate('short', 160)).toBe('short');
  });

  it('plainText strips markup and scripts', () => {
    expect(plainText('<p>a&amp;b</p><script>x()</script><li>c</li>')).toBe('a&b c');
  });
});

describe('article and status inputs', () => {
  it('never shows a labour-market bucket as a place, in the place line or JSON-LD', () => {
    const s = snap({ anchor_location: { country: 'ZA', region: 'southern_africa', city: '' } });
    expect(locationParts(s).region).toBeUndefined();
    expect(ld(s)!.jobLocation).toEqual({
      '@type': 'Place',
      address: { '@type': 'PostalAddress', addressCountry: 'ZA' },
    });
    for (const region of ['east-africa', 'west_africa', 'americas', 'europe', 'asia', 'oceania']) {
      expect(locationParts(snap({ anchor_location: { country: 'NG', region } })).region, region).toBeUndefined();
    }
    // Real names are left alone.
    expect(locationParts(snap({ anchor_location: { region: 'Rift Valley' } })).region).toBe('Rift Valley');
    for (const region of ['Oyo', 'Edo', 'Imo']) {
      expect(locationParts(snap({ anchor_location: { country: 'NG', region } })).region, region).toBe(region);
    }
    expect(locationParts(snap({ anchor_location: { region: 'Central Region', city: 'Lilongwe' } })).region).toBe(
      'Central Region'
    );
  });

  it('drops bare subdivision codes', () => {
    for (const [city, region, country] of [
      ['Lilongwe', '09', 'MW'],
      ['Johannesburg', 'GP', 'ZA'],
      ['Lagos', 'LA', 'NG'],
      ['Kampala', 'C', 'UG'],
      ['Doha', 'DA', 'QA'],
      ['Nairobi', '30', 'KE'],
      ['Athens', 'ESYE21', 'GR'],
    ]) {
      const p = locationParts(snap({ anchor_location: { city, region, country } }));
      expect(p.region, `${city}, ${region}`).toBeUndefined();
      expect(p.city).toBe(city);
    }
  });

  it('dedupes a region that repeats the country', () => {
    expect(locationParts(snap())).toEqual({ city: 'Nairobi', region: undefined, country: 'KE', countryName: 'Kenya' });
  });

  // One rule on both sides: what the server page, the JSON-LD, the browser's
  // panel (isClosed) and a list row (rowDate) say must never differ.
  it.each([
    ['date-only, first instant of its day', '2026-11-29T00:00:00Z', '2026-11-29T00:00:00Z', false],
    ['date-only, last instant of its day', '2026-11-29', '2026-11-29T23:59:59.999Z', false],
    ['date-only, the next midnight', '2026-11-29T00:00:00Z', '2026-11-30T00:00:00Z', true],
    ['timed, one second before', '2026-11-29T15:30:00Z', '2026-11-29T15:29:59Z', false],
    ['timed, at the instant', '2026-11-29T15:30:00Z', '2026-11-29T15:30:00Z', true],
    ['timed, later the same day', '2026-11-29T15:30:00Z', '2026-11-29T15:30:01Z', true],
    ['midnight somewhere else is a time of day', '2026-11-30T00:00:00+03:00', '2026-11-29T21:00:00Z', true],
  ])('closes at the same moment everywhere: %s', (_name, deadline, at, closed) => {
    const now = Date.parse(at);
    const s = snap({ deadline, posted_at: '2026-11-20T00:00:00Z' });
    expect(isExpired(s, now)).toBe(closed);
    expect(isClosed(deadline, now)).toBe(closed);
    expect(rowDate(deadline, null, now)?.label === 'Closed').toBe(closed);
    const article = renderArticle(s, '<p>x</p>', now);
    expect(article.includes('data-testid="apply-button"')).toBe(!closed);
    expect(article.includes('>Closed<')).toBe(closed);
    const posting = buildJobPosting(s, { url: URL_, descriptionHtml: '<p>x</p>', now, siteUrl: 'x' })!;
    expect('validThrough' in posting).toBe(!closed);
  });

  it('isExpired only for a past source deadline', () => {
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

  it('shows no employer tile or name for an informal ad without an employer', () => {
    const html = renderArticle(snap({ title: 'Watchman', issuing_entity: '' }), '<p>Watchman needed, night shift, Kisumu</p>', NOW);
    expect(html).toContain('>Watchman</h1>');
    expect(html).not.toContain('>?</span>');
    expect(html).not.toContain('<span class="min-w-0 break-words"></span>');
    expect(renderArticle(snap(), '<p>d</p>', NOW)).toContain('>Safaricom</span>');
  });
});

describe('renderArticle: the link-out apply button (owner decision 2026-12-10)', () => {
  const buttons = (html: string) => html.match(/<a [^>]*data-testid="apply-button"[^>]*>/g) ?? [];

  it('goes straight to the apply URL in a new tab, never through sign-in', () => {
    const html = renderArticle(snap(), '<p>d</p>', NOW);
    const btns = buttons(html);
    expect(btns).toHaveLength(2);
    for (const a of btns) {
      expect(a).toContain('href="https://www.brightermonday.co.ke/listings/x"');
      expect(a).toContain('target="_blank"');
      expect(a).toContain('rel="nofollow noopener noreferrer"');
    }
    expect(html).not.toContain('apply=1');
  });

  it('escapes the apply URL in the href', () => {
    const html = renderArticle(snap({ apply_url: 'https://x.example/a?b=1&c="2"' }), '<p>d</p>', NOW);
    for (const a of buttons(html)) expect(a).toContain('href="https://x.example/a?b=1&amp;c=%222%22"');
  });

  it('puts the signed-out save prompt under each apply button, linking to sign-in back to the job', () => {
    const html = renderArticle(snap(), '<p>d</p>', NOW);
    const prompts = html.match(/<p [^>]*data-testid="apply-save-prompt"[^>]*>.*?<\/p>/g) ?? [];
    expect(prompts).toHaveLength(2);
    for (const p of prompts) {
      expect(p).toContain('Save your applications: <a href="/login/?next=%2Fjobs%2Fdata-analyst-1%2F" class="link" rel="nofollow">create a free account</a>');
    }
    // Directly after the button, in the card and in the phone bar.
    expect(html).toMatch(/data-testid="apply-button"[^>]*>.*?<\/a><p [^>]*data-testid="apply-save-prompt"/);
    expect(html).toMatch(/data-slot="apply-bar"><a [^>]*data-testid="apply-button".*?<\/a><p class="basis-full/);
  });

  it('keeps the link-out for a source that forbids redistribution (no JSON-LD, but the link back stays)', () => {
    const html = renderArticle(snap({ apply_url: 'https://himalayas.app/companies/acme/jobs/dev' }), '<p>d</p>', NOW);
    expect(buttons(html)).toHaveLength(2);
    expect(buttons(html)[0]).toContain('href="https://himalayas.app/companies/acme/jobs/dev"');
  });

  it.each([
    ['expired', { deadline: '2026-11-01T00:00:00Z' }],
    ['no apply URL', { apply_url: undefined }],
    ['a non-http apply URL', { apply_url: 'javascript:alert(1)' }],
  ] as const)('%s: no apply link and no save prompt, a way to open listings instead', (_, over) => {
    const html = renderArticle(snap(over as Partial<JobSnapshot>), '<p>d</p>', NOW);
    expect(buttons(html)).toHaveLength(0);
    expect(html).not.toContain('apply-save-prompt');
    expect(html).toContain('>Browse open jobs</a>');
  });
});

describe('renderArticle: the article the job island keeps (enhance mode)', () => {
  it('marks job articles for enhancing and carries every slot the island fills', () => {
    const html = renderArticle(snap(), '<p>d</p>', NOW);
    expect(html).toMatch(/data-ssr="job" data-enhance>/);
    for (const slot of ['after-description', 'after-article', 'apply-card', 'aside-extra', 'apply-bar']) {
      expect(html.match(new RegExp(`data-slot="${slot}"`, 'g'))).toHaveLength(1);
    }
    // Slots sit after the description, and the apply links live inside theirs.
    expect(html.indexOf('data-slot="after-description"')).toBeGreaterThan(html.indexOf('prose-job'));
    expect(html).toMatch(/data-slot="apply-card"><div[^>]*><a [^>]*data-testid="apply-button"/);
    expect(html).toMatch(/data-slot="apply-bar"><a [^>]*data-testid="apply-button"/);
  });

  it('other listing types are not enhanced (their island renders a richer body)', () => {
    const html = renderArticle(snap({ kind: 'scholarship' }), '<p>d</p>', NOW);
    expect(html).toContain('data-ssr="job"');
    expect(html).not.toContain('data-enhance');
  });

  it('breadcrumbs name the country and category, as the island did', () => {
    const html = renderArticle(snap({ categories: ['data_science'] }), '<p>d</p>', NOW);
    const nav = html.slice(html.indexOf('<nav aria-label="Breadcrumb"'), html.indexOf('</nav>'));
    expect(nav).toContain('href="/jobs/"');
    expect(nav).toContain('<a href="/l/ke/" class="rounded underline-offset-[3px] hover:text-main hover:underline">Kenya</a>');
    expect(nav).toContain('href="/categories/data_science/"');
    expect(nav).toContain('>Data Science &amp; Analytics</a>');
    expect(nav.match(/<span aria-hidden="true">\/<\/span>/g)).toHaveLength(2);
    // Not a two-letter code: no country crumb. No category: none either.
    const bare = renderArticle(snap({ anchor_location: { country: 'Kenya' } }), '<p>d</p>', NOW);
    expect(bare.slice(bare.indexOf('<nav'), bare.indexOf('</nav>'))).not.toContain('/l/');
    expect(bare.slice(bare.indexOf('<nav'), bare.indexOf('</nav>'))).not.toContain('/categories/');
  });

  it.each([
    ['SE', '/jobs/?country=SE', 'Sweden'],
    ['JP', '/jobs/?country=JP', 'Japan'],
    ['CD', '/jobs/?country=CD', ''],
    ['ss', '/jobs/?country=SS', ''],
  ])('a country with no /l/ page (%s) links to the filtered job list, never /l/<cc>/', (cc, href, name) => {
    const html = renderArticle(snap({ anchor_location: { country: cc } }), '<p>d</p>', NOW);
    const nav = html.slice(html.indexOf('<nav aria-label="Breadcrumb"'), html.indexOf('</nav>'));
    expect(nav).toContain(`href="${href}"`);
    if (name) expect(nav).toContain(`>${name}</a>`);
    expect(nav).not.toContain('/l/');
  });

  it('BreadcrumbList JSON-LD follows the visible trail: Home, Jobs, country, category, listing', () => {
    const site = 'https://stawicv.com';
    const items = (s: Partial<JobSnapshot>) =>
      (buildBreadcrumbs(site, 'Data Analyst', URL_, 'job', snap(s)).itemListElement as {
        position: number;
        name: string;
        item: string;
      }[]).map(({ position, name, item }) => [position, name, item]);

    expect(items({ categories: ['data_science'] })).toEqual([
      [1, 'Home', `${site}/`],
      [2, 'Jobs', `${site}/jobs/`],
      [3, 'Kenya', `${site}/l/ke/`],
      [4, 'Data Science & Analytics', `${site}/categories/data_science/`],
      [5, 'Data Analyst', URL_],
    ]);
    // No /l/se/ page: the country item points at the filtered list.
    expect(items({ anchor_location: { country: 'SE' } })[2]).toEqual([3, 'Sweden', `${site}/jobs/?country=SE`]);
    // No usable country or category: Home, Jobs, listing.
    expect(items({ anchor_location: { country: 'Kenya' } })).toEqual([
      [1, 'Home', `${site}/`],
      [2, 'Jobs', `${site}/jobs/`],
      [3, 'Data Analyst', URL_],
    ]);
    // Other kinds keep the three-item trail, whatever the snapshot holds.
    const tender = buildBreadcrumbs(site, 'Supply of desks', 'https://stawicv.com/tenders/x/', 'tender', snap({ kind: 'tender' }));
    expect((tender.itemListElement as unknown[]).length).toBe(3);
  });

  it('lists required and nice-to-have skills, escaped', () => {
    const html = renderArticle(
      snap({ attributes: { employment_type: 'full_time', skills: ['SQL', '<b>Excel</b>', 7], skills_nice_to_have: ['Python'] } }),
      '<p>d</p>',
      NOW
    );
    expect(html).toContain('>Required skills</h3>');
    expect(html).toContain('>SQL</li>');
    expect(html).toContain('>&lt;b&gt;Excel&lt;/b&gt;</li>');
    expect(html).not.toContain('>7</li>');
    expect(html).toContain('>Python</li>');
    expect(html.indexOf('skills-heading')).toBeLessThan(html.indexOf('prose-job'));
    expect(renderArticle(snap(), '<p>d</p>', NOW)).not.toContain('skills-heading');
  });

  it('draws how much of the posted → closes window is gone', () => {
    // Posted 27 Nov, closes 27 Dec, now 29 Nov 09:00: 2.375 of 30 days.
    const html = renderArticle(snap(), '<p>d</p>', NOW);
    const pct = Number(html.match(/rounded-full bg-brand" style="width:([\d.]+)%"/)![1]);
    expect(pct).toBeCloseTo((2.375 / 30) * 100, 1);
    expect(html).toContain(`style="left:${pct}%"`);
    // No posted date: words only, no bar.
    const noPosted = renderArticle(snap({ posted_at: undefined }), '<p>d</p>', NOW);
    expect(noPosted).toContain('role="group"');
    expect(noPosted).not.toContain('bg-brand');
  });
});

describe('promoteSectionHeadingsHtml (DescriptionBody\'s outline pass, on the server)', () => {
  it('turns a short label paragraph before a list into an h2, dropping the colon', () => {
    expect(promoteSectionHeadingsHtml('<p>Key responsibilities:</p>\n<ul><li>a</li></ul>')).toBe(
      '<h2>Key responsibilities</h2>\n<ul><li>a</li></ul>'
    );
    expect(promoteSectionHeadingsHtml('<p><strong>What we offer</strong></p><ol><li>a</li></ol>')).toBe(
      '<h2>What we offer</h2><ol><li>a</li></ol>'
    );
  });

  it('leaves sentences, long text, paragraphs not followed by a list, and nested paragraphs alone', () => {
    for (const html of [
      '<p>You will lead the team. Apply now</p><ul><li>a</li></ul>',
      '<p>Done.</p><ul><li>a</li></ul>',
      `<p>${'x'.repeat(71)}</p><ul><li>a</li></ul>`,
      '<p>Benefits</p><p>Good pay</p>',
      '<ul><li><p>Nested label</p><ul><li>a</li></ul></li></ul>',
      '<p>Label</p>text<ul><li>a</li></ul>',
    ]) {
      expect(promoteSectionHeadingsHtml(html)).toBe(html);
    }
  });

  it('escapes the heading text and copes with br inside', () => {
    expect(promoteSectionHeadingsHtml('<p>R&amp;D <br>team</p><ul><li>a</li></ul>')).toBe(
      '<h2>R&amp;D team</h2><ul><li>a</li></ul>'
    );
  });

  it('renderArticle applies it to the description', () => {
    expect(renderArticle(snap(), '<p>The role entails</p><ul><li>a</li></ul>', NOW)).toContain(
      '<section class="prose-job mt-8" aria-label="Job description"><h2>The role entails</h2><ul>'
    );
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

/**
 * Google's required JobPosting properties
 * (developers.google.com/search/docs/appearance/structured-data/job-posting):
 * title, description, datePosted, hiringOrganization.name, and jobLocation
 * with an address, or, for a fully remote job (jobLocationType TELECOMMUTE),
 * applicantLocationRequirements. Returns the violations.
 */
function googleJobPostingErrors(ld: Record<string, unknown>): string[] {
  const errs: string[] = [];
  const str = (v: unknown) => typeof v === 'string' && v.trim() !== '';
  const iso = (v: unknown) => str(v) && !Number.isNaN(Date.parse(v as string)) && /^\d{4}-\d{2}-\d{2}T/.test(v as string);
  if (ld['@context'] !== 'https://schema.org' || ld['@type'] !== 'JobPosting') errs.push('@context/@type');
  if (!str(ld.title)) errs.push('title');
  if (!str(ld.description)) errs.push('description');
  if (!iso(ld.datePosted)) errs.push('datePosted');
  const org = ld.hiringOrganization as Record<string, unknown> | undefined;
  if (!org || org['@type'] !== 'Organization' || !str(org.name)) errs.push('hiringOrganization.name');
  const place = ld.jobLocation as { '@type'?: string; address?: Record<string, unknown> } | undefined;
  const hasPlace =
    place?.['@type'] === 'Place' &&
    place.address?.['@type'] === 'PostalAddress' &&
    ['addressLocality', 'addressRegion', 'addressCountry'].some((k) => str(place.address?.[k]));
  const remote = ld.jobLocationType === 'TELECOMMUTE';
  const applicant = ld.applicantLocationRequirements as Record<string, unknown> | undefined;
  if (!hasPlace && !(remote && applicant && str(applicant.name))) errs.push('jobLocation or applicantLocationRequirements');
  if ('validThrough' in ld && (!iso(ld.validThrough) || Date.parse(ld.validThrough as string) <= Date.parse(ld.datePosted as string))) {
    errs.push('validThrough');
  }
  if ('employmentType' in ld) {
    const ok = ['FULL_TIME', 'PART_TIME', 'CONTRACTOR', 'TEMPORARY', 'INTERN', 'VOLUNTEER', 'PER_DIEM', 'OTHER'];
    const v = ld.employmentType;
    if (!(Array.isArray(v) ? v : [v]).every((x) => ok.includes(x as string))) errs.push('employmentType');
  }
  if ('baseSalary' in ld) {
    const s = ld.baseSalary as { '@type'?: string; currency?: string; value?: Record<string, unknown> };
    const v = s.value ?? {};
    const units = ['HOUR', 'DAY', 'WEEK', 'MONTH', 'YEAR'];
    if (s['@type'] !== 'MonetaryAmount' || !/^[A-Z]{3}$/.test(s.currency ?? '') || v['@type'] !== 'QuantitativeValue' ||
      !units.includes(v.unitText as string) || !(typeof v.value === 'number' || (typeof v.minValue === 'number' && typeof v.maxValue === 'number'))) {
      errs.push('baseSalary');
    }
  }
  return errs;
}

describe('JobPosting passes Google’s required-field rules', () => {
  const cases: Array<[string, Partial<JobSnapshot>]> = [
    ['on-site with city, region and country', {}],
    ['country only', { anchor_location: { country: 'NG' } }],
    ['city only', { anchor_location: { city: 'Kampala' } }],
    ['remote with an applicant country', { remote: true, anchor_location: { country: 'GH' } }],
    ['remote with a city but no country', { remote: true, anchor_location: { city: 'Kigali' } }],
    ['no deadline', { deadline: undefined }],
    ['date-only deadline', { deadline: '2026-12-31' }],
    ['salary range per month', { amount_min: 50000, amount_max: 90000, currency: 'kes', attributes: { employment_type: 'full_time', salary_period: 'monthly' } }],
    ['single salary per year', { amount_min: 12000, currency: 'USD', attributes: { employment_type: 'contract', salary_period: 'annual' } }],
    ['unknown employment type', { attributes: { employment_type: 'seasonal' } }],
  ];
  for (const [name, over] of cases) {
    it(name, () => {
      const out = ld(snap(over));
      expect(out, 'a listing with every required input gets a JobPosting').not.toBeNull();
      expect(googleJobPostingErrors(out!)).toEqual([]);
    });
  }

  it('emits nothing rather than an invalid JobPosting', () => {
    const invalid: Array<Partial<JobSnapshot>> = [
      { title: '' },
      { issuing_entity: '' },
      { posted_at: undefined },
      { posted_at: 'not a date' },
      { anchor_location: {} },
      { remote: true, anchor_location: {} },
    ];
    for (const over of invalid) expect(ld(snap(over)), JSON.stringify(over)).toBeNull();
  });
});

describe('source credit (RemoteOK and Jobicy terms)', () => {
  const remoteok = { name: 'RemoteOK', url: 'https://remoteok.com/remote-jobs/remote-go-engineer-acme-1093' };

  it('shows "Source: RemoteOK" with a followed link to the listing on remoteok.com', () => {
    const html = renderArticle(snap({ source_credit: remoteok, apply_url: 'https://careers.acme.example/jobs/42' }), '<p>d</p>', NOW);
    const credit = html.match(/<p [^>]*data-testid="source-credit"[^>]*>.*?<\/p>/)?.[0] ?? '';
    expect(credit).toContain('Source: <a href="https://remoteok.com/remote-jobs/remote-go-engineer-acme-1093"');
    expect(credit).toContain('>RemoteOK</a>');
    expect(credit).not.toMatch(/nofollow|ugc|sponsored|noreferrer/);
    // After the description, before the apply aside (the island's order).
    expect(html.indexOf('data-testid="source-credit"')).toBeGreaterThan(html.indexOf('prose-job'));
    expect(html.indexOf('data-testid="source-credit"')).toBeLessThan(html.indexOf('aria-label="Apply"'));
  });

  it('credits Jobicy the same way', () => {
    const html = sourceCreditHtml({ source_credit: { name: 'Jobicy', url: 'https://jobicy.com/jobs/12345-backend-engineer' } });
    expect(html).toContain('Source: <a href="https://jobicy.com/jobs/12345-backend-engineer"');
    expect(html).toContain('>Jobicy</a>');
  });

  it('shows nothing without a usable credit, and escapes what it shows', () => {
    expect(renderArticle(snap(), '<p>d</p>', NOW)).not.toContain('source-credit');
    expect(sourceCreditHtml({})).toBe('');
    expect(sourceCreditHtml({ source_credit: { name: 'X', url: 'javascript:alert(1)' } })).toBe('');
    expect(sourceCreditHtml({ source_credit: { name: '', url: 'https://remoteok.com/x' } })).toBe('');
    expect(sourceCreditHtml({ source_credit: 'RemoteOK' })).toBe('');
    const html = sourceCreditHtml({ source_credit: { name: '<b>Evil</b>', url: 'https://remoteok.com/x?a=1&b="2"' } });
    expect(html).not.toContain('<b>');
    expect(html).toContain('&lt;b&gt;Evil&lt;/b&gt;');
    expect(html).toContain('href="https://remoteok.com/x?a=1&amp;b=%222%22"');
  });

  it('leaves the no-redistribution guard keyed as before (Himalayas)', () => {
    const himalayas = snap({ apply_url: 'https://himalayas.app/companies/acme/jobs/dev' });
    expect(redistributionForbidden(himalayas)).toBe(true);
    expect(redistributionForbidden(snap({ source_credit: remoteok }))).toBe(false);
  });
});

describe('free posts (apply_channel stawi_post)', () => {
  const PHONE = '+254712345678';
  const post = (over: Partial<JobSnapshot> = {}) =>
    snap({
      slug: 'house-help-kisumu-ab12cd34',
      title: 'House help',
      issuing_entity: '',
      apply_url: 'https://stawicv.com/jobs/house-help-kisumu-ab12cd34/#apply',
      amount_min: 8000,
      amount_max: 10000,
      currency: 'KES',
      attributes: {
        apply_channel: 'stawi_post',
        poster: 'household',
        salary_period: 'month',
        start_date: '2026-12-05',
        employer_verified: false,
        employment_type: 'full_time',
      },
      ...over,
    });

  it('a household post has no JobPosting (no hiring organisation)', () => {
    expect(ld(post())).toBeNull();
    // Even if a name slipped into issuing_entity.
    expect(ld(post({ issuing_entity: 'Household' }))).toBeNull();
  });

  it('a business post has JobPosting with the business, pay per period, no apply action and no phone', () => {
    const out = ld(
      post({
        issuing_entity: 'Mama Njeri Salon',
        attributes: { ...post().attributes, poster: 'business', contact_phone: PHONE },
      })
    );
    expect(out).not.toBeNull();
    expect(out!.hiringOrganization).toEqual({ '@type': 'Organization', name: 'Mama Njeri Salon' });
    expect(out!.baseSalary).toMatchObject({ currency: 'KES', value: { unitText: 'MONTH' } });
    expect(out!.potentialAction).toBeUndefined();
    const text = JSON.stringify(out);
    expect(text).not.toContain('712345678');
    expect(text).not.toMatch(/tel:|wa\.me/);
  });

  it('renders an apply panel that asks to sign in, with no contact UI and nothing external', () => {
    const html = renderArticle(
      post({ attributes: { ...post().attributes, contact_phone: PHONE } }),
      '<p>Cook and clean.</p>',
      NOW
    );
    expect(html).toContain('<div data-slot="apply"><section id="apply"');
    expect(html).toContain('Apply for this job');
    expect(html).toContain('Posted by a household');
    expect(html).toContain('Sign in to apply');
    expect(html).toContain('/login/?next=%2Fjobs%2Fhouse-help-kisumu-ab12cd34%2F%23apply');
    expect(html).toContain('Never pay to get a job');
    expect(html).toContain('<dt class="text-sm font-semibold text-secondary">Start</dt>');
    expect(html).toContain('5 Dec 2026');
    expect(html).toContain('KES 8,000–10,000/month');
    // The phone bar and the desktop card point at the panel.
    expect(html.match(/href="#apply"[^>]*data-testid="apply-in-site"/g)).toHaveLength(2);
    // The panel comes after the description.
    expect(html.indexOf('id="apply"')).toBeGreaterThan(html.indexOf('Cook and clean.'));
    expect(html).not.toContain('712345678');
    expect(html).not.toMatch(/tel:|wa\.me|Apply on|#contact|data-slot="contact"|phone number/i);
  });

  it('an expired post takes no applications', () => {
    const html = applyPanelHtml(post(), true);
    expect(html).toContain('no longer taking applications');
    expect(html).not.toContain('Sign in to apply');
    const article = renderArticle(post({ deadline: '2026-11-01T00:00:00Z' }), '<p>x</p>', NOW);
    expect(article).not.toContain('data-testid="apply-in-site"');
  });

  it('names a business poster', () => {
    expect(
      applyPanelHtml(
        post({ issuing_entity: 'Duka <b>Bora</b>', attributes: { ...post().attributes, poster: 'business' } }),
        false
      )
    ).toContain('Posted by Duka &lt;b&gt;Bora&lt;/b&gt;');
  });
});

describe('Hire jobs (apply_channel stawi_hire)', () => {
  const hire = () =>
    snap({
      slug: 'nurse-nairobi-ff00aa11',
      title: 'Nurse',
      issuing_entity: 'Afya Clinic',
      apply_url: 'https://stawicv.com/jobs/nurse-nairobi-ff00aa11/#apply',
      attributes: { apply_channel: 'stawi_hire', ats_job_id: 'job_1', employer_verified: true },
    });

  it('applies on the page: an apply panel, no outside apply link, no poster line or safety note', () => {
    const html = renderArticle(hire(), '<p>Care for patients.</p>', NOW);
    expect(html).toContain('id="apply"');
    expect(html).toContain('Sign in to apply');
    expect(html).toContain('/login/?next=%2Fjobs%2Fnurse-nairobi-ff00aa11%2F%23apply');
    expect(html).not.toContain('Apply on stawicv.com');
    expect(html).not.toContain('?apply=1');
    expect(html).not.toContain('Posted by');
    expect(html).not.toContain('Never pay');
  });

  it('other jobs keep the outside apply link and no panel', () => {
    const html = renderArticle(
      snap({ slug: 'dev-x', title: 'Developer', issuing_entity: 'Acme', apply_url: 'https://acme.example/jobs/1' }),
      '<p>Code.</p>',
      NOW
    );
    expect(html).not.toContain('data-slot="apply"');
    expect(html).toContain('Apply on acme.example');
  });
});

describe('company brand on the job page', () => {
  const company = {
    attributes: {
      employment_type: 'full_time',
      logo_url: 'https://cdn.acme.test/logo.png',
      company_profile: 'A farmer-owned dairy co-operative.\nSince 1998.',
      company_website: 'https://acme.test/about',
      company_industry: 'Dairy',
      company_city: 'Nakuru',
      company_country: 'KE',
    },
  };

  it('renders the company description, website and industry/location near the header', () => {
    const html = renderArticle(snap(company), '<p>Analyse milk yield.</p>', NOW);
    expect(html).toContain('data-testid="about-company"');
    expect(html).toContain('About Safaricom');
    expect(html).toContain('Dairy · Nakuru, Kenya');
    expect(html).toContain('A farmer-owned dairy co-operative.');
    expect(html).toContain('href="https://acme.test/about"');
    expect(html).toContain('Visit acme.test');
    expect(html).toContain('src="https://cdn.acme.test/logo.png"');
    expect(html.indexOf('about-company')).toBeLessThan(html.indexOf('Job description'));
  });

  it('escapes company text and refuses non-http(s) website links', () => {
    const html = renderArticle(
      snap({
        attributes: {
          ...company.attributes,
          company_profile: '<script>alert(1)</script>',
          company_website: 'javascript:alert(1)',
        },
      }),
      '<p>Body.</p>',
      NOW
    );
    expect(html).toContain('&lt;script&gt;alert(1)&lt;/script&gt;');
    expect(html).not.toContain('<script>alert(1)</script>');
    expect(html).not.toContain('javascript:alert(1)');
    expect(html).not.toContain('Visit ');
  });

  it('adds the company website and description to JobPosting hiringOrganization', () => {
    const ld = buildJobPosting(snap(company), {
      url: URL_,
      descriptionHtml: '<p>Analyse data.</p>',
      now: NOW,
      siteUrl: 'x',
    })!;
    expect(ld.hiringOrganization).toMatchObject({
      '@type': 'Organization',
      name: 'Safaricom',
      logo: 'https://cdn.acme.test/logo.png',
      sameAs: 'https://acme.test/about',
      description: 'A farmer-owned dairy co-operative.\nSince 1998.',
    });
  });

  it('omits the company block when the company profile has no details', () => {
    expect(renderArticle(snap(), '<p>Body.</p>', NOW)).not.toContain('about-company');
  });

  it('shows the verified-employer badge only when the public flag is true', () => {
    const verified = renderArticle(snap({ attributes: { employment_type: 'full_time', employer_verified: true } }), '<p>Body.</p>', NOW);
    expect(verified).toContain('data-testid="verified-employer-badge"');
    expect(verified).toContain('>Verified employer</span>');
    expect(verified).toContain('data-testid="verified-employer-badge" title="Stawi CV verified this employer');
    for (const off of [
      snap(),
      snap({ attributes: { employment_type: 'full_time', employer_verified: false } }),
      snap({ attributes: { employment_type: 'full_time', employer_verified: 'true' } }),
    ]) {
      const html = renderArticle(off, '<p>Body.</p>', NOW);
      expect(html).not.toContain('verified-employer-badge');
      expect(html).not.toContain('Verified employer');
    }
  });
});
