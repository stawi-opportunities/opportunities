import { getConfig } from '@/utils/config';

/** A whole-number figure that may be withheld for small-group suppression. */
export interface SuppressedCount {
  value?: number;
  suppressed: boolean;
}

/** A decimal figure (days or 0..1 rate) that may be withheld. */
export interface SuppressedNumber {
  value?: number;
  suppressed: boolean;
}

/** Verified counts with the separately labelled email-only counts. */
export interface OutcomeCounts {
  ats_confirmed: SuppressedCount;
  two_source_verified: SuppressedCount;
  email_only: SuppressedCount;
}

export interface RefundSummary {
  rate: SuppressedNumber;
  refunded: SuppressedCount;
  paid_checkouts: SuppressedCount;
}

export interface TransparencySnapshot {
  snapshot_date: string;
  generated_at: string;
  window_days: number;
  window_start: string;
  window_end: string;
  suppression_threshold: number;
  interviews: OutcomeCounts;
  hires: OutcomeCounts;
  median_time_to_interview_days: SuppressedNumber;
  refunds: RefundSummary;
  scam_listings_removed: SuppressedCount;
}

export interface TransparencyResponse {
  published: boolean;
  snapshot?: TransparencySnapshot;
}

/** Public transparency endpoint URL (matching service, no auth). */
export function transparencyUrl(base: string = getConfig().candidatesAPIURL): string {
  return `${base.replace(/\/+$/, '')}/matching/transparency`;
}

const obj = (v: unknown): Record<string, unknown> =>
  v && typeof v === 'object' && !Array.isArray(v) ? (v as Record<string, unknown>) : {};
const str = (v: unknown, fallback = ''): string => (typeof v === 'string' ? v : fallback);
const num = (v: unknown, fallback = 0): number =>
  typeof v === 'number' && Number.isFinite(v) ? v : fallback;

function count(raw: unknown): SuppressedCount {
  const r = obj(raw);
  const suppressed =
    r.suppressed === true || typeof r.value !== 'number' || !Number.isFinite(r.value);
  if (suppressed) return { suppressed: true };
  return { value: r.value as number, suppressed: false };
}

function decimal(raw: unknown): SuppressedNumber {
  const r = obj(raw);
  const suppressed =
    r.suppressed === true || typeof r.value !== 'number' || !Number.isFinite(r.value);
  if (suppressed) return { suppressed: true };
  return { value: r.value as number, suppressed: false };
}

function outcomes(raw: unknown): OutcomeCounts {
  const r = obj(raw);
  return {
    ats_confirmed: count(r.ats_confirmed),
    two_source_verified: count(r.two_source_verified),
    email_only: count(r.email_only),
  };
}

export function normalizeTransparencyResponse(raw: unknown): TransparencyResponse {
  const r = obj(raw);
  if (r.published !== true) return { published: false };
  const s = obj(r.snapshot);
  if (Object.keys(s).length === 0) return { published: false };
  const refunds = obj(s.refunds);
  return {
    published: true,
    snapshot: {
      snapshot_date: str(s.snapshot_date),
      generated_at: str(s.generated_at),
      window_days: num(s.window_days),
      window_start: str(s.window_start),
      window_end: str(s.window_end),
      suppression_threshold: num(s.suppression_threshold),
      interviews: outcomes(s.interviews),
      hires: outcomes(s.hires),
      median_time_to_interview_days: decimal(s.median_time_to_interview_days),
      refunds: {
        rate: decimal(refunds.rate),
        refunded: count(refunds.refunded),
        paid_checkouts: count(refunds.paid_checkouts),
      },
      scam_listings_removed: count(s.scam_listings_removed),
    },
  };
}

/**
 * GET /matching/transparency — public, no auth. Returns the latest daily
 * snapshot, or `{published:false}` when none has been published yet.
 */
export async function fetchTransparencySnapshot(
  init: { signal?: AbortSignal } = {}
): Promise<TransparencyResponse> {
  const res = await fetch(transparencyUrl(), { credentials: 'omit', signal: init.signal });
  if (!res.ok) {
    throw new Error(`fetchTransparencySnapshot: HTTP ${res.status}`);
  }
  return normalizeTransparencyResponse(await res.json());
}
