import { authRuntime } from '@/auth/runtime';
import type { FitExplanation } from '@/types/fitExplanation';

export interface JobFitResult {
  score: number;
  label: string;
  signals: string[];
  suggestions: string[];
  title?: string;
  /** "keywords" | "vector+stored" | "vector+live" */
  method?: string;
  vector_score?: number;
  keyword_score?: number;
  /** Significant job terms found in the CV/profile text. */
  matched_keywords?: string[];
  /** Significant job terms not found in the CV text: gaps to check before applying. */
  missing_keywords?: string[];
  /** Structured qualification explanation with grounded evidence, gaps and why-now. */
  fit_explanation?: FitExplanation;
}

/** Paid ATS report vs matched jobs — emailed after checkout. */
export interface ATSReportCheckoutResponse {
  ok: boolean;
  product_id: string;
  amount_usd: number;
  usd_cents: number;
  /** What the payer is charged: hundredths of the unit, the currency, "KES 1,050". */
  amount_minor?: number;
  display?: string;
  currency: string;
  status: string;
  redirect_url?: string;
  prompt_id?: string;
  message?: string;
}

/**
 * POST /matching/me/tools/ats-report — start the checkout for the match-aware
 * ATS report at the caller's local price, or by card in USD (currency "USD")
 * where offered. rateId: the rate of the local price on screen (that amount is
 * charged, or the answer is 409 price_changed). After payment, the report is emailed as an HTML attachment.
 */
export async function purchaseATSReport(
  currency?: string,
  rateId?: string
): Promise<ATSReportCheckoutResponse> {
  return authRuntime().fetch('/matching/me/tools/ats-report', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({
      ...(currency ? { currency } : {}),
      ...(rateId ? { rate_id: rateId } : {}),
    }),
    timeoutMs: 60_000,
  });
}

/** POST /matching/me/tools/job-fit — free vector+keyword fitness vs a job description. */
export async function fitJob(input: {
  job_text?: string;
  opportunity_id?: string;
  title?: string;
}): Promise<JobFitResult> {
  return authRuntime().fetch('/matching/me/tools/job-fit', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(input),
    timeoutMs: 30_000,
  });
}
