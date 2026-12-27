// Typed access to the product identity and free-tier limits for the React
// apps (candidate app, Hire, admin). The values live in ui/data/*.json,
// which Hugo also reads, so a rename or a limit change is one edit.
import brandJson from '../data/brand.json';
import freeTierJson from '../data/free_tier.json';

export interface Brand {
  name: string;
  shortName: string;
  /** The name split for the lockup: [logo word, accent in green caps]. */
  wordmark: string[];
  siteUrl: string;
  tagline: string;
  description: string;
  hireName: string;
  adminName: string;
  legalEntity: string;
  parentName: string;
  parentUrl: string;
  supportEmail: string;
  /** Number Managed subscribers can call (international form); '' offers no call and supportEmail is shown instead. */
  supportPhone: string;
  /** Support WhatsApp number (international form) for /contact/; '' hides it. */
  supportWhatsApp: string;
  /** WhatsApp group invite for signed-in users (updates and support); '' hides it. */
  whatsappGroupUrl: string;
  /** Wordmark image (light and dark backgrounds) and the leaf mark (favicon, small spaces). */
  logo: string;
  logoDark: string;
  markSvg: string;
  ogImage: string;
  themeColor: string;
  themeColorDark: string;
}

export interface FreeTier {
  /** Matches shown in full on the free shortlist. */
  visibleMatches: number;
  /** Further matches shown blurred behind the upgrade prompt. */
  lockedPreview: number;
  /** New-match alerts reach free users this many hours after paid users. */
  alertDelayHours: number;
  /** Saved jobs a free user can keep. */
  savedJobsLimit: number;
  /** Whether free users get the one-tap apply shortcut on matches. */
  directApply: boolean;
  /** Whether free users see the per-job fit score. */
  fitScore: boolean;
}

export const BRAND: Brand = brandJson;
export const FREE_TIER: FreeTier = freeTierJson;
