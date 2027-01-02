import { getConfig } from '@/utils/config';

export interface FairnessRateValue {
  numerator: number;
  denominator: number;
  rate: number;
}

export interface FairnessGroupCell {
  occupation?: string;
  group: string;
  seekers: number;
  match: FairnessRateValue;
  verified_interview: FairnessRateValue;
  email_only_interview: FairnessRateValue;
}

export interface FairnessDimensionReport {
  dimension: string;
  suppressed: boolean;
  cells: FairnessGroupCell[];
}

export interface FairnessGap {
  dimension: string;
  metric: string;
  occupation?: string;
  group: string;
  reference_group: string;
  cell_rate: number;
  reference_rate: number;
  gap_pp: number;
  exceeds_threshold: boolean;
}

export interface FairnessExposureCell {
  occupation: string;
  seniority: string;
  location: string;
  exposures: number;
  distinct_seekers: number;
  listings: number;
  max_listing_share: number;
  min_listing_share: number;
  exposure_gap_pp: number;
  exceeds_threshold: boolean;
}

export interface FairnessMitigation {
  id: string;
  kind: string;
  status: string;
  metric: string;
  dimension: string;
  group?: string;
  occupation?: string;
  seniority?: string;
  location?: string;
  reference_group?: string;
  gap_pp: number;
  threshold_pp: number;
  applied: boolean;
  requires_human_review: boolean;
  action: string;
}

export interface FairnessCoverage {
  attribute: string;
  status: string;
  note?: string;
  buckets?: { value: string; seekers: number }[];
}

export interface FairnessMethodology {
  version: string;
  thresholds: {
    min_group_size: number;
    gap_threshold_percentage_points: number;
    shortlist_floor: number;
  };
  reference_rule: string;
  suppression_rule: string;
  outcome_evidence_rule: string;
  exposure_rule: string;
  mitigation_rule: string;
  definitions: { name: string; description: string }[];
  proxy_attributes: {
    name: string;
    source: string;
    derivation: string;
    buckets?: string[];
    available: boolean;
    missing_data_note?: string;
  }[];
}

export interface FairnessReport {
  generated_at: string;
  status: 'measured' | 'insufficient_data' | string;
  summary: string;
  methodology: FairnessMethodology;
  window: { days: number; since: string; until: string };
  coverage: FairnessCoverage[];
  dimensions: FairnessDimensionReport[];
  gaps: FairnessGap[];
  exposure: { definition: string; suppressed: boolean; cells: FairnessExposureCell[] };
  mitigations: FairnessMitigation[];
  limitations: string[];
}

function isFairnessReport(value: unknown): value is FairnessReport {
  if (!value || typeof value !== 'object') return false;
  const r = value as Partial<FairnessReport>;
  return (
    typeof r.status === 'string' &&
    typeof r.summary === 'string' &&
    Array.isArray(r.dimensions) &&
    Array.isArray(r.gaps) &&
    Array.isArray(r.coverage) &&
    Array.isArray(r.mitigations) &&
    Array.isArray(r.limitations) &&
    !!r.exposure &&
    Array.isArray(r.exposure.cells) &&
    !!r.methodology
  );
}

/**
 * GET /matching/public/fairness-report — the published aggregate fairness
 * report. Never cached, aggregate-only and k>=5 suppressed server-side; the
 * page shows the explicit insufficient-data status when nothing is measurable.
 */
export async function fetchPublicFairnessReport(days = 90): Promise<FairnessReport> {
  const base = getConfig().candidatesAPIURL.replace(/\/$/, '');
  const res = await fetch(`${base}/matching/public/fairness-report?days=${days}`, {
    method: 'GET',
    credentials: 'omit',
    cache: 'no-store',
  });
  if (!res.ok) throw new Error(`public fairness report: HTTP ${res.status}`);
  const body: unknown = await res.json();
  if (!isFairnessReport(body)) throw new Error('invalid fairness report response');
  return body;
}
