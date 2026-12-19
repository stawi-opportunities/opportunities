import { describe, expect, it, vi } from 'vitest';
import { RpcError, toPost, type PostPrice, type PostingConfig } from '@/api/posts';
import {
  contactLeak,
  displayState,
  emptyForm,
  expiryLabel,
  formFromPost,
  leakWarning,
  mapServerError,
  newIdempotencyKey,
  offeredDays,
  offeredOr,
  applicantsHref,
  costLabel,
  costNote,
  costOf,
  formatUsd,
  isPaid,
  needsVerification,
  cartPrice,
  shownPay,
  totalNote,
  lengthLabel,
  lengthOptions,
  parsePostingProductId,
  postingProductId,
  priceText,
  takeParam,
  toPostInput,
  validate,
  type PostForm,
} from '../form';

const PRICES = [
  {
    productId: 'post_14d',
    days: 14,
    posts: 1,
    usdCents: 700,
    amountMinor: 0,
    currency: '',
    display: '',
  },
  {
    productId: 'post_30d',
    days: 30,
    posts: 1,
    usdCents: 1300,
    amountMinor: 0,
    currency: '',
    display: '',
  },
  {
    productId: 'post_60d',
    days: 60,
    posts: 1,
    usdCents: 2600,
    amountMinor: 0,
    currency: '',
    display: '',
  },
  {
    productId: 'post_90d',
    days: 90,
    posts: 1,
    usdCents: 3900,
    amountMinor: 0,
    currency: '',
    display: '',
  },
];

const KES_RATE = { currency: 'KES', micros: 130_230_000, id: 'r1' };

const CONFIG: PostingConfig = {
  enabled: true,
  blocker: '',
  workspaceId: '',
  durationDays: [7, 14, 30, 60, 90],
  defaultDurationDays: 7,
  postsPerDay: 3,
  openPostsMax: 10,
  descriptionMin: 20,
  descriptionMax: 1000,
  freePostAvailable: true,
  freePostDays: 7,
  prices: PRICES,
  maxPostsPerPurchase: 10,
  credits: [],
  currency: 'USD',
  usdCard: false,
  paidAvailable: true,
  rate: null,
};
const NOW = new Date('2026-12-02T10:00:00');

function filled(over: Partial<PostForm> = {}): PostForm {
  return {
    ...emptyForm(CONFIG),
    country: 'KE',
    occupation: 'House help',
    town: 'Kisumu',
    description: 'Cooking, cleaning and caring for two children, Monday to Saturday.',
    ...over,
  };
}

describe('emptyForm', () => {
  it('leaves the country to the poster, prefills asap and the default run, and has no contact fields', () => {
    const f = emptyForm(CONFIG);
    expect(Object.keys(f).filter((k) => /contact|phone/i.test(k))).toEqual([]);
    expect(f).toMatchObject({
      country: '',
      startMode: 'asap',
      durationDays: 7,
      payPeriod: 'month',
    });
  });
});

describe('validate', () => {
  it('passes a complete household post', () => {
    expect(validate(filled(), CONFIG, NOW)).toEqual({});
  });

  it('names every missing required field', () => {
    const e = validate(emptyForm(CONFIG), CONFIG, NOW);
    expect(Object.keys(e).sort()).toEqual(['country', 'description', 'job', 'town']);
  });

  it('accepts a typed job instead of a pick, within 80 letters', () => {
    expect(validate(filled({ occupation: '', otherJob: 'Gardener' }), CONFIG, NOW)).toEqual({});
    expect(validate(filled({ occupation: '', otherJob: 'x'.repeat(81) }), CONFIG, NOW).job).toMatch(
      /80/
    );
  });

  it('bounds the description by the server config', () => {
    expect(validate(filled({ description: 'too short' }), CONFIG, NOW).description).toMatch(/20/);
    expect(validate(filled({ description: 'a'.repeat(1001) }), CONFIG, NOW).description).toMatch(
      /1000/
    );
    const tight = { ...CONFIG, descriptionMin: 5 };
    expect(validate(filled({ description: 'Cook!' }), tight, NOW).description).toBeUndefined();
  });

  it('checks pay: whole numbers, min ≤ max, both optional', () => {
    expect(validate(filled({ payMin: '', payMax: '' }), CONFIG, NOW).pay).toBeUndefined();
    expect(validate(filled({ payMin: '8,000', payMax: '10000' }), CONFIG, NOW).pay).toBeUndefined();
    expect(validate(filled({ payMin: '8.5' }), CONFIG, NOW).pay).toMatch(/whole/);
    expect(validate(filled({ payMin: '12000', payMax: '10000' }), CONFIG, NOW).pay).toMatch(
      /more than/
    );
    expect(validate(filled({ payMin: '500', payPeriod: '' }), CONFIG, NOW).pay).toMatch(/often/);
  });

  it('wants a start date from today to 90 days out when "on a date"', () => {
    const at = (d: string) => validate(filled({ startMode: 'date', startDate: d }), CONFIG, NOW);
    expect(at('2026-12-02').startDate).toBeUndefined();
    expect(at('2027-03-02').startDate).toBeUndefined();
    expect(at('2026-12-01').startDate).toBeTruthy();
    expect(at('2027-03-03').startDate).toBeTruthy();
    expect(at('').startDate).toBeTruthy();
    // "As soon as possible" ignores a leftover date.
    expect(validate(filled({ startMode: 'asap', startDate: 'x' }), CONFIG, NOW)).toEqual({});
  });

  it('caps the business name', () => {
    expect(
      validate(filled({ businessName: 'b'.repeat(101) }), CONFIG, NOW).businessName
    ).toBeTruthy();
  });

  it('does not block on contact details in the text (the server decides), but warns', () => {
    const f = filled({ description: 'Good cook needed. Call me on 0712 345 678 any time.' });
    expect(validate(f, CONFIG, NOW)).toEqual({});
    expect(leakWarning(f)).toMatch(/Remove phone numbers/);
    expect(leakWarning(filled())).toBe('');
  });
});

describe('contactLeak', () => {
  it.each([
    ['call 0712345678', 'phone'],
    ['+254 712 345 678', 'phone'],
    ['07-12-34-56-78', 'phone'],
    ['mail jane@example.com', 'email'],
    ['see https://x.example', 'url'],
    ['www.jobs.co.ke', 'url'],
    ['apply at mysalon.co.ke', 'url'],
    ['wa.me/254712345678', 'url'],
  ])('%s → %s', (text, kind) => {
    expect(contactLeak(text)).toBe(kind);
  });

  it.each([
    'Pay KES 8,000 to 10,000 a month',
    'Start 2026-12-05, 6 days a week',
    'Two children aged 3 and 5. Off on Sunday.',
    'Kazi ya nyumbani, Kisumu.',
    'KES 8000-10000 per month',
  ])('no false alarm: %s', (text) => {
    expect(contactLeak(text)).toBeNull();
  });
});

describe('toPostInput', () => {
  it('sends the pick, trimmed text, pay only when given, and "" for asap', () => {
    expect(
      toPostInput(filled({ town: ' Kisumu ', payMin: '8,000', payMax: '10000', durationDays: 30 }))
    ).toEqual({
      occupation: 'House help',
      description: 'Cooking, cleaning and caring for two children, Monday to Saturday.',
      town: 'Kisumu',
      country: 'KE',
      pay: { min: 8000, max: 10000, period: 'month' },
      start_date: '',
      business_name: '',
    });
    expect(toPostInput(filled()).pay).toBeUndefined();
    expect(toPostInput(filled({ startMode: 'date', startDate: '2026-12-09' })).start_date).toBe(
      '2026-12-09'
    );
    expect(toPostInput(filled({ occupation: '', otherJob: ' Welder ' })).occupation).toBe('Welder');
  });
});

describe('formFromPost', () => {
  it('round-trips a stored post into the edit form', () => {
    const post = toPost({
      id: 'p1',
      occupation: 'Cook',
      description: 'Cook for a family of five, lunch and dinner.',
      town: 'Nakuru',
      country: 'KE',
      pay: { min: '9000', max: '12000', currency: 'KES', period: 'month' },
      startDate: '2026-12-10',
      businessName: 'Mama Njeri Hotel',
    });
    const f = formFromPost(post, CONFIG);
    expect(f).toMatchObject({
      occupation: 'Cook',
      otherJob: '',
      payMin: '9000',
      payMax: '12000',
      startMode: 'date',
      startDate: '2026-12-10',
      businessName: 'Mama Njeri Hotel',
    });
    expect(toPostInput(f)).toMatchObject({ occupation: 'Cook', business_name: 'Mama Njeri Hotel' });
  });

  it('puts an unknown occupation under "Another job"', () => {
    const f = formFromPost(toPost({ occupation: 'Beekeeper' }), CONFIG);
    expect(f.occupation).toBe('');
    expect(f.otherJob).toBe('Beekeeper');
  });
});

describe('mapServerError', () => {
  const m = (code: ConstructorParameters<typeof RpcError>[0], msg = '') =>
    mapServerError(new RpcError(code, msg));

  it('puts field problems on the field', () => {
    expect(
      m('invalid_argument', 'description must not contain phone numbers, emails or URLs')
    ).toEqual({
      field: 'description',
      message: expect.stringMatching(/Remove phone numbers/),
    });
    expect(m('invalid_argument', 'start_date must be within 90 days').field).toBe('startDate');
    expect(m('invalid_argument', 'pay min must not exceed max').field).toBe('pay');
    expect(m('invalid_argument', 'town is required').field).toBe('town');
    expect(m('permission_denied', 'verify an email or phone first')).toEqual({
      message: expect.stringMatching(/Confirm your email address or phone number/),
    });
  });

  it('explains limits, switched-off posting and network trouble', () => {
    expect(m('resource_exhausted', 'you can post 3 jobs per 24 hours').message).toMatch(/tomorrow/);
    expect(m('failed_precondition').message).toMatch(/not available/);
    expect(m('unavailable').message).toMatch(/connection/);
    expect(m('unauthenticated').message).toMatch(/Sign in again/);
    expect(m('internal').field).toBeUndefined();
  });
});

describe('displayState', () => {
  const post = (status: string) => toPost({ id: 'p', status });
  it('prefers the ATS for closed/expired, the catalog otherwise, "in review" when unknown', () => {
    expect(displayState(post('closed'), 'live')).toBe('closed');
    expect(displayState(post('expired'), 'live')).toBe('expired');
    expect(displayState(post('open'), 'live')).toBe('live');
    expect(displayState(post('open'), 'removed')).toBe('removed');
    expect(displayState(post('open'), 'pending')).toBe('in_review');
    expect(displayState(post('open'), undefined)).toBe('in_review');
    // Not on the board: the ATS says so, whatever the catalog has.
    expect(displayState(post('awaiting_payment'), undefined)).toBe('awaiting_payment');
    expect(displayState(post('refunded'), 'live')).toBe('refunded');
  });
});

describe('labels', () => {
  const now = Date.parse('2026-12-02T10:00:00Z');
  it('counts days left in words', () => {
    expect(expiryLabel(toPost({ status: 'open', expiresAt: '2026-12-23T10:00:00Z' }), now)).toBe(
      'Ends in 21 days'
    );
    expect(expiryLabel(toPost({ status: 'open', expiresAt: '2026-12-03T09:00:00Z' }), now)).toBe(
      'Ends tomorrow'
    );
    expect(
      expiryLabel(toPost({ status: 'expired', expiresAt: '2026-11-20T10:00:00Z' }), now)
    ).toMatch(/^Ended 20 Nov/);
  });

  it.each([
    ['2026-12-02T07:00:00Z', 'Ended 2 Dec'], // three hours ago, not swept yet
    ['2026-12-02T10:00:00Z', 'Ended 2 Dec'],
    ['2026-12-02T10:00:01Z', 'Ends today'],
    ['2026-12-02T23:59:59Z', 'Ends today'],
    ['2026-12-03T00:00:01Z', 'Ends tomorrow'],
    ['2026-12-04T10:00:00Z', 'Ends in 2 days'],
    ['nope', ''],
  ])('an open post that ends at %s reads "%s"', (expiresAt, label) => {
    expect(expiryLabel(toPost({ status: 'open', expiresAt }), now)).toBe(label);
  });

  // A post ends at a time of day, so it ends on the poster's own day.
  it.each([
    ['UTC', 2, 1],
    ['Africa/Nairobi', 2, 2],
    ['America/Los_Angeles', 1, 1],
    ['Pacific/Auckland', 2, 2],
  ])('names the day a post ended for a reader in %s', (zone, early, late) => {
    vi.stubEnv('TZ', zone);
    try {
      const ended = (expiresAt: string) =>
        expiryLabel(toPost({ status: 'expired', expiresAt }), now);
      expect(ended('2026-12-02T00:30:00Z')).toBe(`Ended ${early} Dec`);
      expect(ended('2026-12-01T23:30:00Z')).toBe(`Ended ${late} Dec`);
    } finally {
      vi.unstubAllEnvs();
    }
  });

  it("links a post's applicants in its personal Hire workspace", () => {
    expect(applicantsHref({ id: 'job 1', workspaceId: 'ws/me' })).toBe(
      '/ats/pipeline/?job=job%201&workspace=ws%2Fme'
    );
    // Before the backend names the workspace there is nowhere to go.
    expect(applicantsHref({ id: 'job1', workspaceId: '' })).toBe('');
  });

  it('reads both blocker names as "verify an email or phone first"', () => {
    expect(needsVerification({ blocker: 'verification_required' })).toBe(true);
    expect(needsVerification({ blocker: 'phone_required' })).toBe(true);
    expect(needsVerification({ blocker: '' })).toBe(false);
  });

  it('makes a fresh idempotency key each time', () => {
    expect(newIdempotencyKey()).not.toBe(newIdempotencyKey());
  });
});

describe('paying for posts', () => {
  it('formats US cents', () => {
    expect(formatUsd(500)).toBe('US$5');
    expect(formatUsd(2125)).toBe('US$21.25');
    expect(formatUsd(3750)).toBe('US$37.50');
  });

  it('prices a new post: free first (7 days only), then a paid post of that length, then money', () => {
    expect(costOf(CONFIG, 7, { newPost: true })).toEqual({ kind: 'free' });
    expect(costOf(CONFIG, 14, { newPost: true })).toEqual({
      kind: 'price',
      price: 'US$7',
    });
    const used = { ...CONFIG, freePostAvailable: false, credits: [{ days: 30, count: 2 }] };
    // 7 days is the free length only: it is not sold.
    expect(costOf(used, 7, { newPost: true })).toEqual({ kind: 'unknown' });
    expect(costOf(used, 30, { newPost: true })).toEqual({ kind: 'credit', left: 2 });
    expect(costOf(used, 90, { newPost: true })).toEqual({ kind: 'price', price: 'US$39' });
    // More days are never the free post.
    expect(costOf(CONFIG, 7, { newPost: false })).toEqual({ kind: 'unknown' });
    expect(costOf({ ...CONFIG, prices: [] }, 14, { newPost: true })).toEqual({ kind: 'unknown' });
  });

  it('shows the local price, falling back to US$ (priceText)', () => {
    const p = PRICES[0]!;
    expect(priceText(p)).toBe('US$7');
    expect(priceText({ ...p, amountMinor: 3700000, currency: 'UGX' })).toBe('UGX 37,000');
    expect(priceText({ ...p, display: 'GHS 120' })).toBe('GHS 120');
  });

  it('labels each choice in plain words', () => {
    expect(costLabel({ kind: 'free' })).toBe('Free');
    expect(costLabel({ kind: 'credit', left: 1 })).toBe('Uses 1 of your paid posts');
    expect(costLabel({ kind: 'price', price: 'US$13' })).toBe('US$13');
    expect(costLabel({ kind: 'unknown' })).toBe('');
    expect(costNote({ kind: 'price', price: 'US$7' }, 14)).toMatch(/pay once/);
    expect(costNote({ kind: 'free' }, 7)).toMatch(/free for 7 days/);
    expect(isPaid({ kind: 'price', price: 'US$1' })).toBe(true);
    expect(isPaid({ kind: 'credit', left: 1 })).toBe(false);
  });

  it('offers every length while paid posting is on, else only what costs nothing now', () => {
    const off = { ...CONFIG, paidAvailable: false, prices: [] };
    const cases: {
      name: string;
      cfg: PostingConfig;
      newPost: boolean;
      want: number[];
    }[] = [
      { name: 'paid on', cfg: CONFIG, newPost: true, want: [7, 14, 30, 60, 90] },
      {
        name: 'paid on, free post used: 7 days is not sold',
        cfg: { ...CONFIG, freePostAvailable: false },
        newPost: true,
        want: [14, 30, 60, 90],
      },
      {
        name: 'paid on, a legacy 7-day paid post left',
        cfg: { ...CONFIG, freePostAvailable: false, credits: [{ days: 7, count: 1 }] },
        newPost: true,
        want: [7, 14, 30, 60, 90],
      },
      { name: 'paid off, free post left', cfg: off, newPost: true, want: [7] },
      {
        name: 'paid off, free post used, a 14-day paid post left',
        cfg: { ...off, freePostAvailable: false, credits: [{ days: 14, count: 1 }] },
        newPost: true,
        want: [14],
      },
      {
        name: 'paid off, free post and paid posts used',
        cfg: { ...off, freePostAvailable: false },
        newPost: true,
        want: [],
      },
      { name: 'paid off, adding days to a running post', cfg: off, newPost: false, want: [] },
    ];
    for (const tc of cases) {
      expect(offeredDays(tc.cfg, { newPost: tc.newPost }), tc.name).toEqual(tc.want);
    }
    expect(offeredOr(14, [7, 14])).toBe(14);
    expect(offeredOr(7, [14])).toBe(14);
    expect(offeredOr(7, [])).toBe(7);
  });

  it('prices jobs × length as one payment, with no volume discount', () => {
    const thirty = { ...PRICES[1]!, amountMinor: 169300, currency: 'KES' };
    const cases: {
      name: string;
      one: PostPrice;
      posts: number;
      id: string;
      usd: number;
      shown: string;
    }[] = [
      {
        name: '1 job × 1 month',
        one: PRICES[1]!,
        posts: 1,
        id: 'post_30d',
        usd: 1300,
        shown: 'US$13',
      },
      {
        name: '1 job × 3 months',
        one: PRICES[3]!,
        posts: 1,
        id: 'post_90d',
        usd: 3900,
        shown: 'US$39',
      },
      {
        name: '3 jobs × 1 month',
        one: PRICES[1]!,
        posts: 3,
        id: 'post_30d_x3',
        usd: 3900,
        shown: 'US$39',
      },
      {
        name: '5 jobs × 14 days',
        one: PRICES[0]!,
        posts: 5,
        id: 'post_14d_x5',
        usd: 3500,
        shown: 'US$35',
      },
      {
        name: '3 jobs × 1 month in KES',
        one: thirty,
        posts: 3,
        id: 'post_30d_x3',
        usd: 3900,
        shown: 'KES 5,079',
      },
    ];
    for (const tc of cases) {
      const cart = cartPrice(tc.one, tc.posts, KES_RATE);
      expect(cart.productId, tc.name).toBe(tc.id);
      expect(cart.usdCents, tc.name).toBe(tc.usd);
      expect(cart.posts, tc.name).toBe(tc.posts);
      expect(priceText(cart), tc.name).toBe(tc.shown);
    }
    expect(postingProductId(14, 1)).toBe('post_14d');
    expect(postingProductId(30, 10)).toBe('post_30d_x10');
    expect(cartPrice(PRICES[1]!, 0).productId, 'at least one post').toBe('post_30d');
  });

  // The same totals as pkg/billing: the dollar total at the rate, never units added up.
  it.each([
    ['KES', 130.23, 700, 3, 'KES 2,735'], // 3 × KES 912 would be 2,736
    ['GHS', 11.902, 1300, 10, 'GHS 1,547'], // 10 × GHS 155 would be 1,550
    ['UGX', 4342.73, 700, 2, 'UGX 60,798'],
    ['NGN', 1393.09, 1300, 1, 'NGN 18,110'],
  ])('converts the total in %s', (currency, perDollar, usdCents, posts, shown) => {
    const one = { ...PRICES[0]!, usdCents, amountMinor: 100, currency };
    const rate = { currency, micros: Math.round(perDollar * 1e6), id: 'r1' };
    expect(priceText(cartPrice(one, posts, rate))).toBe(shown);
  });

  it('notes dollars under a local total, and roughly the local value under a card total', () => {
    const local = { ...CONFIG, currency: 'KES', rate: KES_RATE };
    const kes = cartPrice({ ...PRICES[0]!, amountMinor: 91200, currency: 'KES' }, 3, KES_RATE);
    expect(totalNote(local, kes)).toBe("US$21 at today's rate");
    expect(shownPay(local)).toEqual({ rateId: 'r1' });
    expect(shownPay(local, 'USD')).toEqual({ currency: 'USD' });

    const germany = { ...CONFIG, rate: { currency: 'EUR', micros: 933670, id: 'r1' } };
    const usd = cartPrice({ ...PRICES[0]!, amountMinor: 700, currency: 'USD' }, 3, germany.rate);
    expect(priceText(usd)).toBe('US$21');
    expect(totalNote(germany, usd)).toBe('about €20. Card is charged in US dollars.');
    expect(shownPay(germany)).toEqual({ currency: 'USD' });
    expect(totalNote(CONFIG, usd)).toBe('');
  });

  it('offers at most two lengths, whatever is sold, free or already paid', () => {
    const used = { ...CONFIG, freePostAvailable: false };
    const keys = (cfg: PostingConfig, newPost = true) =>
      lengthOptions(cfg, { newPost }).map((o) => o.key);
    const cases: { name: string; got: string[]; want: string[] }[] = [
      { name: 'free post left: it and the month', got: keys(CONFIG), want: ['7d', 'month'] },
      { name: 'free post used: 14 days or monthly', got: keys(used), want: ['14d', 'month'] },
      { name: 'adding days: 14 days or monthly', got: keys(CONFIG, false), want: ['14d', 'month'] },
      {
        name: 'paid posts of 7 and 14 days left: those first',
        got: keys({
          ...used,
          credits: [
            { days: 7, count: 1 },
            { days: 14, count: 1 },
          ],
        }),
        want: ['7d', '14d'],
      },
      {
        name: 'a server that sells more lengths',
        got: keys({
          ...used,
          durationDays: [7, 14, 21, 30, 45, 60],
          prices: [...PRICES, { ...PRICES[0]!, days: 21 }, { ...PRICES[0]!, days: 45 }],
        }),
        want: ['14d', 'month'],
      },
    ];
    for (const tc of cases) {
      expect(tc.got, tc.name).toEqual(tc.want);
      expect(tc.got.length, tc.name).toBeLessThanOrEqual(2);
    }
    expect(lengthOptions(used, { newPost: true })[1]!.days).toEqual([30, 60, 90]);
  });

  it('reads what a posting product id bought, legacy ones included', () => {
    expect(parsePostingProductId('post_30d_x3')).toEqual({ days: 30, posts: 3 });
    expect(parsePostingProductId('post_90d')).toEqual({ days: 90, posts: 1 });
    expect(parsePostingProductId('post_7d_x10')).toEqual({ days: 7, posts: 10 });
    for (const bad of ['', 'ats_report', 'post_0d', 'post_30d_x0', 'post_30d_x100', 'post_1000d']) {
      expect(parsePostingProductId(bad), bad).toBeNull();
    }
  });

  it('names a length in days or months', () => {
    expect([7, 14, 30, 60, 90].map(lengthLabel)).toEqual([
      '7 days',
      '14 days',
      '1 month',
      '2 months',
      '3 months',
    ]);
  });

  it('says paid posts are off only for a paid action the server answered', () => {
    const off = new RpcError('unavailable', 'ats: a dependent service is unavailable', 503, true);
    expect(mapServerError(off, { paid: true }).message).toBe(
      'Paid posts are not available yet. Your first post is free.'
    );
    expect(mapServerError(off).message).toMatch(/could not reach/);
    // No answer at all is the network, paid or not.
    expect(mapServerError(new RpcError('unavailable', 'x'), { paid: true }).message).toMatch(
      /could not reach/
    );
  });

  it('shows no end date for a post waiting on payment', () => {
    expect(
      expiryLabel(toPost({ status: 'awaiting_payment', expiresAt: '2026-12-23T10:00:00Z' }))
    ).toBe('');
  });

  it('takes a parameter out of the address bar, keeping the rest', () => {
    const replaceState = (_s: unknown, _t: string, url: string) => calls.push(url);
    const calls: string[] = [];
    const hist = { state: null, replaceState } as unknown as History;
    expect(
      takeParam('payment', { href: 'https://x.test/post-job/?payment=pay_1&a=b#mine' }, hist)
    ).toBe('pay_1');
    expect(calls).toEqual(['/post-job/?a=b#mine']);
    expect(takeParam('payment', { href: 'https://x.test/post-job/' }, hist)).toBeNull();
    expect(takeParam('extend', { href: 'https://x.test/?extend=%3Cscript%3E' }, hist)).toBeNull();
  });
});
