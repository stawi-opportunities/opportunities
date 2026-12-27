import { OCCUPATIONS } from '@/onboarding/basics';
import {
  RpcError,
  type BoardState,
  type ExchangeRate,
  type PayPeriod,
  type Post,
  type PostInput,
  type PostPrice,
  type PostPayment,
  type PostingConfig,
} from '@/api/posts';
import { postCopy as c, type PostCopyKey } from './copy';
import { daysUntil, isClosed } from '@/utils/deadline';
import { shortDate } from '@/utils/listing';
import { aboutMoney, aboutNote, atTodaysRate, formatMoney } from '@/utils/money';

/** What the post form holds (strings as typed; converted on submit). */
export interface PostForm {
  /** A label from OCCUPATIONS, or "" when "Another job" is typed. */
  occupation: string;
  otherJob: string;
  town: string;
  country: string;
  payMin: string;
  payMax: string;
  payPeriod: PayPeriod | '';
  description: string;
  /** "" = as soon as possible. */
  startDate: string;
  startMode: 'asap' | 'date';
  durationDays: number;
  /** How many jobs to pay for at once (1: just this one). */
  posts: number;
  businessName: string;
}

export type FieldName =
  | 'job'
  | 'town'
  | 'country'
  | 'pay'
  | 'description'
  | 'startDate'
  | 'businessName';

export type FormErrors = Partial<Record<FieldName, string>>;

export const PAY_PERIODS: PayPeriod[] = ['hour', 'day', 'week', 'month', 'job'];
export const TITLE_MAX = 80;
export const BUSINESS_MAX = 100;
export const START_MAX_DAYS = 90;

const KNOWN = new Map(OCCUPATIONS.map((o) => [o.label.toLowerCase(), o.label]));

export function emptyForm(config: Pick<PostingConfig, 'defaultDurationDays'>): PostForm {
  return {
    occupation: '',
    otherJob: '',
    town: '',
    country: '',
    payMin: '',
    payMax: '',
    payPeriod: 'month',
    description: '',
    startDate: '',
    startMode: 'asap',
    durationDays: config.defaultDurationDays,
    posts: 1,
    businessName: '',
  };
}

/** The form for editing an existing post. */
export function formFromPost(
  p: Post,
  config: Pick<PostingConfig, 'defaultDurationDays'>
): PostForm {
  const known = KNOWN.get(p.occupation.trim().toLowerCase());
  const period = PAY_PERIODS.includes(p.pay.period as PayPeriod) ? (p.pay.period as PayPeriod) : '';
  return {
    occupation: known ?? '',
    otherJob: known ? '' : p.occupation,
    town: p.town,
    country: p.country,
    payMin: p.pay.min ? String(p.pay.min) : '',
    payMax: p.pay.max ? String(p.pay.max) : '',
    payPeriod: period || 'month',
    description: p.description,
    startDate: p.startDate,
    startMode: p.startDate ? 'date' : 'asap',
    durationDays: config.defaultDurationDays,
    posts: 1,
    businessName: p.businessName,
  };
}

/**
 * The form prefilled from a WhatsApp/SMS draft. A post carries no contact
 * details: the sender's number only proved who may open the draft.
 */
export function formFromDraft(
  p: Post,
  config: Pick<PostingConfig, 'defaultDurationDays'>
): PostForm {
  return formFromPost(p, config);
}

/** What to tell the poster when a draft link cannot be opened. */
export function draftErrorMessage(err: RpcError): string | null {
  switch (err.code) {
    case 'permission_denied':
      return c('draft.phone');
    case 'not_found':
      // A plain 404 (no Connect body) is a backend without the RPC.
      return err.message ? c('draft.gone') : null;
    case 'failed_precondition':
    case 'unimplemented':
      return null;
    case 'unavailable':
    case 'deadline_exceeded':
      return c('err.network');
    default:
      return c('draft.error');
  }
}

/** The job name the form names: the pick, else what was typed. */
export function jobName(f: PostForm): string {
  return (f.occupation || f.otherJob).trim();
}

/**
 * Contact details in public text: phone numbers (7+ digits, with spaces,
 * dashes or dots between), links and emails. The server rejects them too;
 * this only warns early. Pay amounts ("8,000") and years are not numbers
 * long enough to match.
 */
export function contactLeak(text: string): 'phone' | 'url' | 'email' | null {
  if (/[^\s@]+@[^\s@]+\.[a-z]{2,}/i.test(text)) return 'email';
  if (/\b(?:https?:\/\/|www\.)\S+/i.test(text)) return 'url';
  if (/\b[a-z0-9-]+\.(?:com|co\.ke|or\.ke|org|net|info|biz)\b/i.test(text)) {
    return 'url';
  }
  if (/\bwa\.me\b/i.test(text)) return 'url';
  // A run of digits with optional separators: count digits only.
  // Dates and pay ranges ("8000-10000") are not numbers to call.
  const plain = text.replace(/\b\d{4}-\d{2}-\d{2}\b/g, ' ');
  const runs = plain.match(/\+?\d[\d\s().-]{5,}\d/g) ?? [];
  const range = /^[1-9]\d{2,6}\s*-\s*[1-9]\d{2,6}$/;
  if (runs.some((r) => !range.test(r.trim()) && r.replace(/\D/g, '').length >= 7)) {
    return 'phone';
  }
  return null;
}

function wholeNumber(v: string): number | null {
  const t = v.replace(/[,\s]/g, '');
  if (!t) return 0;
  if (!/^\d{1,12}$/.test(t)) return null;
  return Number(t);
}

/** YYYY-MM-DD for a Date, in local time. */
export function isoDay(d: Date): string {
  const p = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${p(d.getMonth() + 1)}-${p(d.getDate())}`;
}

export function startBounds(now: Date): { min: string; max: string } {
  const max = new Date(now);
  max.setDate(max.getDate() + START_MAX_DAYS);
  return { min: isoDay(now), max: isoDay(max) };
}

/**
 * A warning (not a block: the server decides) when the public text carries
 * contact details.
 */
export function leakWarning(f: Pick<PostForm, 'description' | 'otherJob'>): string {
  return contactLeak(f.description) || contactLeak(f.otherJob) ? c('desc.leak') : '';
}

/** Field errors for the form (empty object when it can be sent). */
export function validate(
  f: PostForm,
  config: Pick<PostingConfig, 'descriptionMin' | 'descriptionMax'>,
  now: Date = new Date()
): FormErrors {
  const e: FormErrors = {};
  const job = jobName(f);
  if (!job) e.job = c('job.error');
  else if (job.length > TITLE_MAX) e.job = c('job.tooLong');
  if (!f.town.trim()) e.town = c('place.townError');
  if (!f.country) e.country = c('place.countryError');

  const min = wholeNumber(f.payMin);
  const max = wholeNumber(f.payMax);
  if (min === null || max === null) e.pay = c('pay.error');
  else if (min > 0 && max > 0 && min > max) e.pay = c('pay.order');
  else if ((min > 0 || max > 0) && !f.payPeriod) e.pay = c('pay.periodError');

  const desc = f.description.trim();
  if (desc.length < config.descriptionMin) {
    e.description = c('desc.short', { min: config.descriptionMin });
  } else if (desc.length > config.descriptionMax) {
    e.description = c('desc.long', { max: config.descriptionMax });
  }

  if (f.startMode === 'date') {
    const { min: lo, max: hi } = startBounds(now);
    if (!/^\d{4}-\d{2}-\d{2}$/.test(f.startDate) || f.startDate < lo || f.startDate > hi) {
      e.startDate = c('start.error');
    }
  }
  if (f.businessName.trim().length > BUSINESS_MAX) e.businessName = c('business.tooLong');
  return e;
}

/** The form a request body was made from (toPostInput gives it back). */
export function formFromInput(p: PostInput, choice: { days: number; posts: number }): PostForm {
  const known = KNOWN.get(p.occupation.trim().toLowerCase());
  return {
    ...emptyForm({ defaultDurationDays: choice.days }),
    occupation: known ?? '',
    otherJob: known ? '' : p.occupation,
    town: p.town,
    country: p.country,
    payMin: p.pay?.min ? String(p.pay.min) : '',
    payMax: p.pay?.max ? String(p.pay.max) : '',
    payPeriod: (p.pay?.period as PayPeriod) || 'month',
    description: p.description,
    startDate: p.start_date ?? '',
    startMode: p.start_date ? 'date' : 'asap',
    posts: choice.posts,
    businessName: p.business_name ?? '',
  };
}

/** The request body for CreatePost / UpdateMyPost. */
export function toPostInput(f: PostForm): PostInput {
  const min = wholeNumber(f.payMin) ?? 0;
  const max = wholeNumber(f.payMax) ?? 0;
  const hasPay = min > 0 || max > 0;
  return {
    occupation: jobName(f),
    description: f.description.trim(),
    town: f.town.trim(),
    country: f.country,
    ...(hasPay ? { pay: { min, max, period: f.payPeriod || 'month' } } : {}),
    start_date: f.startMode === 'date' ? f.startDate : '',
    business_name: f.businessName.trim(),
  };
}

/** A per-attempt key, so a resend after a dropped answer posts once. */
export function newIdempotencyKey(): string {
  const r =
    typeof crypto !== 'undefined' && 'randomUUID' in crypto
      ? crypto.randomUUID()
      : `${Date.now()}-${Math.random().toString(36).slice(2, 12)}`;
  return `post_${r}`;
}

/**
 * A server error as something the poster can act on: a message on the
 * field it is about when the server names one, else a form-level message.
 */
export function mapServerError(
  err: RpcError,
  opts: { paid?: boolean } = {}
): { field?: FieldName; message: string } {
  const m = err.message.toLowerCase();
  // A paid action the server answered "unavailable" to: paid posting is off.
  if (opts.paid && err.code === 'unavailable' && err.connect) {
    return { message: c('err.paidOff') };
  }
  switch (err.code) {
    case 'invalid_argument': {
      if (/phone|url|link|email|contact detail/.test(m) && /description|title|text/.test(m)) {
        return { field: 'description', message: c('desc.leak') };
      }
      if (/description/.test(m)) return { field: 'description', message: c('err.invalid') };
      if (/start/.test(m)) return { field: 'startDate', message: c('start.error') };
      if (/pay|salary|period/.test(m)) return { field: 'pay', message: c('pay.order') };
      if (/town|city/.test(m)) return { field: 'town', message: c('place.townError') };
      if (/country/.test(m)) return { field: 'country', message: c('place.countryError') };
      if (/business/.test(m)) return { field: 'businessName', message: c('business.tooLong') };
      if (/occupation|title|job/.test(m)) return { field: 'job', message: c('job.error') };
      return { message: c('err.invalid') };
    }
    case 'permission_denied':
      return { message: c('err.verify') };
    case 'resource_exhausted':
      return {
        message: /site|today|daily/.test(m) && !/you/.test(m) ? c('err.siteLimit') : c('err.limit'),
      };
    case 'failed_precondition':
      return { message: c('err.off') };
    case 'not_found':
      return { message: c('err.notFound') };
    case 'unavailable':
    case 'deadline_exceeded':
      return { message: c('err.network') };
    case 'unauthenticated':
      return { message: c('err.signin') };
    default:
      return { message: c('err.generic') };
  }
}

/** What a post's row says it is: a board state, or waiting to be paid / refunded. */
export type DisplayState = BoardState | 'awaiting_payment' | 'refunded';

/**
 * The state to show for a post: unpaid or refunded (the ATS), the catalog's
 * answer when there is one, else what the ATS knows (closed/expired), else
 * "in review" (a new post the catalog has not applied yet).
 */
export function displayState(p: Post, board?: BoardState): DisplayState {
  if (p.status === 'awaiting_payment') return 'awaiting_payment';
  if (p.status === 'refunded') return 'refunded';
  if (p.status === 'closed') return 'closed';
  if (p.status === 'expired') return 'expired';
  if (!board || board === 'pending') return 'in_review';
  return board;
}

export const STATE_COPY: Record<DisplayState, PostCopyKey> = {
  awaiting_payment: 'state.awaiting_payment',
  refunded: 'state.refunded',
  pending: 'state.pending',
  in_review: 'state.in_review',
  live: 'state.live',
  removed: 'state.removed',
  closed: 'state.closed',
  expired: 'state.expired',
};

export function expiryLabel(p: Post, now: number = Date.now()): string {
  // Not on the board: no end date to speak of.
  if (p.status === 'awaiting_payment' || p.status === 'refunded') return '';
  const d = daysUntil(p.expiresAt, now);
  if (d === null) return '';
  if (isClosed(p.expiresAt, now) || p.status === 'expired') {
    return c('mine.ended', { date: shortDate(p.expiresAt, now) });
  }
  if (d === 0) return c('mine.expiresToday');
  if (d === 1) return c('mine.expiresTomorrow');
  return c('mine.expiresIn', { n: d });
}

/**
 * Where the poster sees a post's applicants: its pipeline in their personal
 * Hire workspace ("" until the post has one).
 */
export function applicantsHref(p: Pick<Post, 'id' | 'workspaceId'>): string {
  if (!p.id || !p.workspaceId) return '';
  return `/ats/pipeline/?job=${encodeURIComponent(p.id)}&workspace=${encodeURIComponent(p.workspaceId)}`;
}

/** The backend's "verify an email or phone first" (older: "phone_required"). */
export function needsVerification(cfg: Pick<PostingConfig, 'blocker'>): boolean {
  return cfg.blocker === 'verification_required' || cfg.blocker === 'phone_required';
}

// --- Paying for posts ---

/** US$7, US$2.50 (prices come in US cents). */
export function formatUsd(cents: number): string {
  return formatMoney(cents, 'USD');
}

/** What a product costs the poster: the server's local price ("KES 650"), else US$. */
export function priceText(
  p: Pick<PostPrice, 'display' | 'amountMinor' | 'currency' | 'usdCents'>
): string {
  if (p.display) return p.display;
  if (p.amountMinor > 0 && p.currency) return formatMoney(p.amountMinor, p.currency);
  return formatUsd(p.usdCents);
}

/** The single-post price of a length, if the server sells it. */
export function priceFor(
  cfg: Pick<PostingConfig, 'prices'>,
  days: number,
  posts = 1
): PostPrice | undefined {
  return cfg.prices.find((p) => p.days === days && p.posts === posts);
}

/** Unused paid posts of a length. */
export function creditsFor(cfg: Pick<PostingConfig, 'credits'>, days: number): number {
  return cfg.credits.find((c) => c.days === days)?.count ?? 0;
}

/** The product id of `posts` posts of `days` days (billing.PostingProductID). */
export function postingProductId(days: number, posts: number): string {
  return posts > 1 ? `post_${days}d_x${posts}` : `post_${days}d`;
}

/** The days and posts a posting product id names (billing.ParsePostingProductID); null if none. */
export function parsePostingProductId(id: string): { days: number; posts: number } | null {
  const m = /^post_([1-9][0-9]{0,2})d(?:_x([1-9][0-9]?))?$/.exec(id);
  if (!m) return null;
  return { days: Number(m[1]), posts: m[2] ? Number(m[2]) : 1 };
}

/**
 * What `posts` posts of one length cost, paid once: posts × the one-post US$
 * price (no volume discount). A local price is that total at the day's rate,
 * in whole units, exactly as the server charges it (billing.PostPrice).
 */
export function cartPrice(
  one: PostPrice,
  posts: number,
  rate: ExchangeRate | null = null
): PostPrice {
  const n = Math.max(1, Math.floor(posts));
  const usdCents = one.usdCents * n;
  const converted = rate && one.currency !== 'USD' && one.currency === rate.currency;
  const amountMinor = converted
    ? Math.round((usdCents * rate.micros) / 1e8) * 100
    : one.amountMinor * n;
  return {
    productId: postingProductId(one.days, n),
    days: one.days,
    posts: n,
    usdCents,
    amountMinor,
    currency: one.currency,
    display: amountMinor > 0 && one.currency ? formatMoney(amountMinor, one.currency) : '',
  };
}

/**
 * The real price and the one shown, when a started checkout charges
 * something else than the page says (a price change, or a site and API on
 * different releases); null when they agree or either is unknown.
 */
export function changedPrice(
  config: Pick<PostingConfig, 'prices' | 'rate'>,
  payment: PostPayment,
  currency?: 'USD'
): { price: string; shown: string } | null {
  const one = priceFor(config, payment.days);
  if (!one || payment.amountMinor <= 0 || !payment.currency) return null;
  const cart = cartPrice(one, payment.posts, config.rate);
  const local = currency !== 'USD' && cart.amountMinor > 0 && cart.currency;
  const [amount, cur] = local ? [cart.amountMinor, cart.currency] : [cart.usdCents, 'USD'];
  if (amount === payment.amountMinor && cur === payment.currency) return null;
  return {
    price: formatMoney(payment.amountMinor, payment.currency),
    shown: formatMoney(amount, cur),
  };
}

/**
 * What a cart costs by card in US dollars, offered beside a local price
 * (mobile money); "" where the price is in US dollars already or card is
 * not offered.
 */
export function cardUsdPrice(config: PostingConfig, days: number, posts: number): string {
  const one = priceFor(config, days);
  if (!one || !config.usdCard || !one.currency || one.currency === 'USD') return '';
  return formatMoney(cartPrice(one, posts).usdCents, 'USD');
}

/**
 * The line under a total: what a local amount is in US dollars, or roughly
 * what a card price in US dollars is in the caller's own currency. "" when
 * there is neither (dollar countries, or no rate to use).
 */
export function totalNote(config: PostingConfig, total: PostPrice): string {
  if (total.currency && total.currency !== 'USD') return atTodaysRate(total.usdCents);
  return config.rate ? aboutNote(aboutMoney(total.usdCents, config.rate)) : '';
}

/** What a pay button sends to be charged exactly its price: US dollars, or the rate of its local amount. */
export function shownPay(
  config: Pick<PostingConfig, 'currency' | 'rate'>,
  currency?: 'USD'
): { currency?: 'USD'; rateId?: string } {
  if (currency === 'USD' || config.currency === 'USD') return { currency: 'USD' };
  return config.rate?.currency === config.currency ? { rateId: config.rate.id } : {};
}

/** "14 days", "1 month", "3 months" (a month is a 30-day period). */
export function lengthLabel(days: number): string {
  if (days >= 30 && days % 30 === 0) {
    const n = days / 30;
    return n === 1 ? c('run.month') : c('run.months', { n });
  }
  return c('run.days', { n: days });
}

/**
 * What a post (or more days) of `days` costs the poster, as the server
 * decides it: free (a new post of the free length while the free post is
 * unused), a paid post they have, else a price ("unknown" when the server
 * sells no such length).
 */
export type PostCost =
  | { kind: 'free' }
  | { kind: 'credit'; left: number }
  | { kind: 'price'; price: string }
  | { kind: 'unknown' };

/**
 * What a length costs, in the server's order: the free post (for a new post
 * or one still awaiting its first payment: newPost), then an unused paid
 * post of that length, then the price.
 */
export function costOf(
  cfg: Pick<PostingConfig, 'freePostAvailable' | 'freePostDays' | 'prices' | 'credits'>,
  days: number,
  opts: { newPost: boolean }
): PostCost {
  if (opts.newPost && cfg.freePostAvailable && days === cfg.freePostDays) return { kind: 'free' };
  const left = creditsFor(cfg, days);
  if (left > 0) return { kind: 'credit', left };
  const p = priceFor(cfg, days);
  return p ? { kind: 'price', price: priceText(p) } : { kind: 'unknown' };
}

/** The short tag under a length choice: Free / Uses 1 of your paid posts / US$7. */
export function costLabel(cost: PostCost): string {
  switch (cost.kind) {
    case 'free':
      return c('cost.free');
    case 'credit':
      return c('cost.credit');
    case 'price':
      return cost.price;
    default:
      return '';
  }
}

/** The line under the length choice that says what happens next. */
export function costNote(cost: PostCost, days: number): string {
  switch (cost.kind) {
    case 'free':
      return c('cost.freeNote', { n: days });
    case 'credit':
      return c('cost.creditNote', { n: cost.left, length: lengthLabel(days) });
    case 'price':
      return c('cost.priceNote');
    default:
      return '';
  }
}

/** True when the cost is money now (the server answers with a checkout). */
export const isPaid = (cost: PostCost) => cost.kind === 'price' || cost.kind === 'unknown';

type OfferConfig = Pick<
  PostingConfig,
  'durationDays' | 'freePostAvailable' | 'freePostDays' | 'prices' | 'credits' | 'paidAvailable'
>;

/**
 * The lengths to offer: every priced length while paid posting is available, else
 * only those that cost no money now (the free post, an unused paid post).
 * Empty when paid posting is off and nothing is left to use.
 */
export function offeredDays(cfg: OfferConfig, opts: { newPost: boolean }): number[] {
  return cfg.durationDays.filter((d) => {
    const cost = costOf(cfg, d, opts);
    // A length with no price (the free length once the free post is used)
    // is not offered: there is nothing to pay for it with.
    if (cost.kind === 'unknown') return false;
    return cfg.paidAvailable || !isPaid(cost);
  });
}

/** One choice of length: a fixed number of days, or by the month. */
export interface LengthOption {
  key: string;
  /** The lengths it covers, shortest first: one, or 30, 60, 90 days for months. */
  days: number[];
  monthly: boolean;
}

/** The most options a buyer is shown at a time (billing.MaxChoices). */
export const MAX_OPTIONS = 2;

/**
 * The lengths as at most two choices. Every month length is one choice
 * ("Monthly", with a stepper for how many). When more than two are left (the
 * free post, 14 days and monthly) what costs no money now comes first, then
 * the month: 14 days is offered once the free post is used.
 */
export function lengthOptions(cfg: OfferConfig, opts: { newPost: boolean }): LengthOption[] {
  const days = offeredDays(cfg, opts).sort((a, b) => a - b);
  const months = days.filter((d) => d % 30 === 0);
  const all: LengthOption[] = days
    .filter((d) => d % 30 !== 0)
    .map((d) => ({ key: `${d}d`, days: [d], monthly: false }));
  if (months.length) all.push({ key: 'month', days: months, monthly: true });
  if (all.length <= MAX_OPTIONS) return all;
  const rank = (o: LengthOption) =>
    o.days.some((d) => !isPaid(costOf(cfg, d, opts))) ? 0 : o.monthly ? 1 : 2;
  const kept = [...all].sort((a, b) => rank(a) - rank(b)).slice(0, MAX_OPTIONS);
  return all.filter((o) => kept.includes(o));
}

/** days when it is offered, else the first length that is (days if none). */
export function offeredOr(days: number, offered: number[]): number {
  return offered.includes(days) ? days : (offered[0] ?? days);
}

/**
 * Read a ?<name>= value from the address and drop it from the bar (keeping
 * the rest), so a reload does not act on it again.
 */
export function takeParam(
  name: string,
  loc: Pick<Location, 'href'> = window.location,
  hist: Pick<History, 'replaceState' | 'state'> = window.history
): string | null {
  try {
    const u = new URL(loc.href);
    const v = u.searchParams.get(name);
    if (v === null) return null;
    u.searchParams.delete(name);
    hist.replaceState(hist.state, '', u.pathname + u.search + u.hash);
    return /^[A-Za-z0-9_.:-]{1,200}$/.test(v) ? v : null;
  } catch {
    return null;
  }
}
