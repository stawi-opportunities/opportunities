import { describe, expect, it } from 'vitest';
import { RpcError, toPost, type PostingConfig } from '@/api/posts';
import {
  contactLeak,
  daysLeft,
  displayState,
  emptyForm,
  expiryLabel,
  formFromPost,
  leakWarning,
  mapServerError,
  newIdempotencyKey,
  prettyPhone,
  revealsLabel,
  toPostInput,
  validate,
  type PostForm,
} from '../form';

const CONFIG: PostingConfig = {
  enabled: true,
  blocker: '',
  verifiedPhones: ['+254712345678'],
  durationDays: [14, 21, 30],
  defaultDurationDays: 21,
  postsPerDay: 3,
  openPostsMax: 10,
  descriptionMin: 20,
  descriptionMax: 1000,
};
const NOW = new Date('2026-12-02T10:00:00');

function filled(over: Partial<PostForm> = {}): PostForm {
  return {
    ...emptyForm(CONFIG),
    occupation: 'House help',
    town: 'Kisumu',
    description: 'Cooking, cleaning and caring for two children, Monday to Saturday.',
    ...over,
  };
}

describe('emptyForm', () => {
  it('prefills the verified phone, Kenya, both contact ways, asap and the default run', () => {
    const f = emptyForm(CONFIG);
    expect(f).toMatchObject({
      contactPhone: '+254712345678',
      country: 'KE',
      contactMethod: 'both',
      startMode: 'asap',
      durationDays: 21,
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
    expect(Object.keys(e).sort()).toEqual(['description', 'job', 'town']);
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

  it('only allows a verified phone as the contact', () => {
    expect(
      validate(filled({ contactPhone: '+254700000000' }), CONFIG, NOW).contactPhone
    ).toBeTruthy();
    expect(validate(filled({ contactPhone: '' }), CONFIG, NOW).contactPhone).toBeTruthy();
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
      contact_phone: '+254712345678',
      contact_method: 'both',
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
      contactPhone: '+254712345678',
      contactMethod: 'call',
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
      contactMethod: 'call',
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
    expect(
      m('permission_denied', 'the contact number must be the phone number you signed in with')
    ).toEqual({ field: 'contactPhone', message: expect.stringMatching(/signed in with/) });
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
  });
});

describe('labels', () => {
  const now = Date.parse('2026-12-02T10:00:00Z');
  it('counts days left and reveals in words', () => {
    expect(daysLeft('2026-12-23T10:00:00Z', now)).toBe(21);
    expect(daysLeft('nope', now)).toBeNull();
    expect(expiryLabel(toPost({ status: 'open', expiresAt: '2026-12-23T10:00:00Z' }), now)).toBe(
      'Ends in 21 days'
    );
    expect(expiryLabel(toPost({ status: 'open', expiresAt: '2026-12-03T09:00:00Z' }), now)).toBe(
      'Ends tomorrow'
    );
    expect(
      expiryLabel(toPost({ status: 'expired', expiresAt: '2026-11-20T10:00:00Z' }), now)
    ).toMatch(/^Ended 20 Nov/);
    expect(revealsLabel(0)).toMatch(/Nobody/);
    expect(revealsLabel(1)).toBe('1 person viewed your number');
    expect(revealsLabel(4)).toBe('4 people viewed your number');
  });

  it('formats a Kenyan number for reading', () => {
    expect(prettyPhone('+254712345678')).toBe('+254 712 345 678');
    expect(prettyPhone('0712')).toBe('0712');
  });

  it('makes a fresh idempotency key each time', () => {
    expect(newIdempotencyKey()).not.toBe(newIdempotencyKey());
  });
});
