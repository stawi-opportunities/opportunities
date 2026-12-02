import { OCCUPATIONS } from '@/onboarding/basics';
import {
  RpcError,
  type BoardState,
  type ContactMethod,
  type PayPeriod,
  type Post,
  type PostInput,
  type PostingConfig,
} from '@/api/posts';
import { postCopy as c, type PostCopyKey } from './copy';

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
  contactMethod: ContactMethod;
  contactPhone: string;
  /** "" = as soon as possible. */
  startDate: string;
  startMode: 'asap' | 'date';
  durationDays: number;
  businessName: string;
}

export type FieldName =
  | 'job'
  | 'town'
  | 'country'
  | 'pay'
  | 'description'
  | 'contactPhone'
  | 'startDate'
  | 'businessName';

export type FormErrors = Partial<Record<FieldName, string>>;

export const PAY_PERIODS: PayPeriod[] = ['hour', 'day', 'week', 'month', 'job'];
export const CONTACT_METHODS: ContactMethod[] = ['call', 'whatsapp', 'both'];
export const TITLE_MAX = 80;
export const BUSINESS_MAX = 100;
export const START_MAX_DAYS = 90;

const KNOWN = new Map(OCCUPATIONS.map((o) => [o.label.toLowerCase(), o.label]));

export function emptyForm(
  config: Pick<PostingConfig, 'verifiedPhones' | 'defaultDurationDays'>
): PostForm {
  return {
    occupation: '',
    otherJob: '',
    town: '',
    country: 'KE',
    payMin: '',
    payMax: '',
    payPeriod: 'month',
    description: '',
    contactMethod: 'both',
    contactPhone: config.verifiedPhones[0] ?? '',
    startDate: '',
    startMode: 'asap',
    durationDays: config.defaultDurationDays,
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
    country: p.country || 'KE',
    payMin: p.pay.min ? String(p.pay.min) : '',
    payMax: p.pay.max ? String(p.pay.max) : '',
    payPeriod: period || 'month',
    description: p.description,
    contactMethod: CONTACT_METHODS.includes(p.contactMethod as ContactMethod)
      ? (p.contactMethod as ContactMethod)
      : 'both',
    contactPhone: p.contactPhone,
    startDate: p.startDate,
    startMode: p.startDate ? 'date' : 'asap',
    durationDays: config.defaultDurationDays,
    businessName: p.businessName,
  };
}

/**
 * The form prefilled from a WhatsApp/SMS draft. The sender's number is the
 * contact when it is one of the verified phones (it should be: the server
 * checks the caller signed in with it), else the first verified phone.
 */
export function formFromDraft(
  p: Post,
  config: Pick<PostingConfig, 'defaultDurationDays' | 'verifiedPhones'>
): PostForm {
  const f = formFromPost(p, config);
  const phone = config.verifiedPhones.includes(p.contactPhone)
    ? p.contactPhone
    : (config.verifiedPhones[0] ?? '');
  return { ...f, contactPhone: phone, country: p.country || 'KE' };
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
  config: Pick<PostingConfig, 'descriptionMin' | 'descriptionMax' | 'verifiedPhones'>,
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

  if (!f.contactPhone || !config.verifiedPhones.includes(f.contactPhone)) {
    e.contactPhone = c('contact.phoneError');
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
    contact_phone: f.contactPhone,
    contact_method: f.contactMethod,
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
export function mapServerError(err: RpcError): { field?: FieldName; message: string } {
  const m = err.message.toLowerCase();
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
      if (/contact|phone/.test(m))
        return { field: 'contactPhone', message: c('contact.phoneError') };
      return { message: c('err.invalid') };
    }
    case 'permission_denied':
      return { field: 'contactPhone', message: c('err.phone') };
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

/**
 * The board state to show for a post: the catalog's answer when there is
 * one, else what the ATS knows (closed/expired), else "in review" (a new
 * post the catalog has not applied yet).
 */
export function displayState(p: Post, board?: BoardState): BoardState {
  if (p.status === 'closed') return 'closed';
  if (p.status === 'expired') return 'expired';
  if (!board || board === 'pending') return 'in_review';
  return board;
}

export const STATE_COPY: Record<BoardState, PostCopyKey> = {
  pending: 'state.pending',
  in_review: 'state.in_review',
  live: 'state.live',
  removed: 'state.removed',
  closed: 'state.closed',
  expired: 'state.expired',
};

/** Whole days from now until `iso` (rounded up), or null for no date. */
export function daysLeft(iso: string, now: number = Date.now()): number | null {
  const t = Date.parse(iso);
  if (!Number.isFinite(t)) return null;
  return Math.ceil((t - now) / 86_400_000);
}

export function expiryLabel(p: Post, now: number = Date.now()): string {
  const d = daysLeft(p.expiresAt, now);
  if (d === null) return '';
  if (d < 0 || p.status === 'expired') {
    const when = new Date(Date.parse(p.expiresAt)).toLocaleDateString('en-GB', {
      day: 'numeric',
      month: 'short',
    });
    return c('mine.ended', { date: when });
  }
  if (d === 0) return c('mine.expiresToday');
  if (d === 1) return c('mine.expiresTomorrow');
  return c('mine.expiresIn', { n: d });
}

export function revealsLabel(n: number): string {
  if (n <= 0) return c('mine.noReveals');
  if (n === 1) return c('mine.reveal');
  return c('mine.reveals', { n });
}

/** "+254 712 345 678" for display; the stored value stays E.164. */
export function prettyPhone(e164: string): string {
  const m = e164.match(/^\+(\d{3})(\d{3})(\d{3})(\d{0,6})$/);
  if (!m) return e164;
  return `+${m[1]} ${m[2]} ${m[3]}${m[4] ? ` ${m[4]}` : ''}`;
}
