// Listing types (jobs, scholarships, tenders, funding, deals): one list
// template, one detail template, the same filters. Source: ui/data/kinds.json.
import kindsJson from '../data/kinds.json';

export interface KindMeta {
  kind: string;
  /** Plural label: "Scholarships". */
  label: string;
  /** Lower-case singular: "scholarship". */
  singular: string;
  /** URL segment of the list page: /scholarships/. */
  path: string;
  /** Hugo page that renders /<path>/<slug>/ (see static/_redirects). */
  detailShell: string;
  /** Verb on the apply button: "Apply on example.org", "Bid on …". */
  applyVerb: string;
  intro: string;
  empty: string;
}

export const KINDS: KindMeta[] = kindsJson.kinds;

export function kindMeta(kind: string | null | undefined): KindMeta {
  const k = (kind || 'job').toLowerCase();
  return KINDS.find((m) => m.kind === k) ?? KINDS[0]!;
}

/** The kind whose list lives at /<path>/, if any. */
export function kindFromPath(segment: string | null | undefined): KindMeta | undefined {
  return KINDS.find((m) => m.path === segment);
}
