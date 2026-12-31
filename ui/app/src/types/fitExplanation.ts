/** One job requirement matched by real candidate evidence. */
export interface FitRequirement {
  requirement: string;
  evidence: string;
  source?: string;
}

/** A requirement not found in the candidate's evidence. */
export interface FitGap {
  requirement: string;
  /** "hard" = explicit eligibility blocker; "soft" = gap to check/address. */
  kind: 'hard' | 'soft' | string;
  evidence: string;
  /** Honest next step; never asks the candidate to invent experience. */
  action?: string;
}

export interface FitWhyNow {
  /** active_recommendation | profile_preferences | similar_role | browse */
  reason: string;
  explanation: string;
}

/** Structured fit explanation shared by matched-job cards and job pages. */
export interface FitExplanation {
  summary: string;
  requirements_met?: FitRequirement[];
  gaps?: FitGap[];
  why_now?: FitWhyNow;
  evidence_sources?: string[];
  model_version?: string;
}
