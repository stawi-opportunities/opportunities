// Card data for dashboard panels. The /me opportunities feed already joins
// the listing (title, company, place, dates, slug), so cards are built from
// the feed row; the public snapshot is only a fallback for rows without one.
import type { FeedItem } from '@/api/candidates';
import type { OpportunitySnapshot as ApiSnapshot } from '@/types/snapshot';
import type { OpportunitySnapshot } from '@/components/OpportunityCard';

export function toCardSnapshot(snap: ApiSnapshot | null): OpportunitySnapshot | null {
  if (!snap) return null;
  return {
    title: snap.title,
    company: snap.issuing_entity,
    location: snap.anchor_location
      ? [snap.anchor_location.city, snap.anchor_location.region, snap.anchor_location.country]
          .filter(Boolean)
          .join(', ')
      : undefined,
    posted_at: snap.posted_at,
    deadline: snap.deadline,
    salary_min: snap.amount_min,
    salary_max: snap.amount_max,
    currency: snap.currency,
    kind: snap.kind,
    id: snap.id,
    slug: snap.slug,
    has_how_to_apply: snap.has_how_to_apply,
    apply_url: snap.apply_url,
  };
}

export function feedItemToSnapshot(it: FeedItem): OpportunitySnapshot | null {
  if (!it.title && !it.slug) return null;
  return {
    title: it.title || it.opportunity_id,
    company: it.company,
    location: [it.city, it.region, it.country].filter(Boolean).join(', ') || undefined,
    posted_at: it.posted_at,
    deadline: it.deadline,
    salary_min: it.salary_min,
    salary_max: it.salary_max,
    currency: it.currency,
    kind: it.kind,
    id: it.opportunity_id,
    slug: it.slug,
    has_how_to_apply: it.has_how_to_apply,
    apply_url: it.apply_url,
  };
}
