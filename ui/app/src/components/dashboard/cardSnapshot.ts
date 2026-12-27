// Card data for dashboard panels. The /me opportunities feed already joins
// the listing (title, company, place, dates, slug), so cards are built from
// the feed row; the public snapshot is only a fallback for rows without one.
import { fetchOpportunities, type FeedItem } from '@/api/candidates';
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

/** Upper bound on pages read, so a broken cursor can never loop forever. */
const MAX_FEED_PAGES = 20;

/**
 * Every saved or applied job, across pages: the counts shown beside these
 * lists (and the free-plan cap) are about all of them, not the first page.
 */
export async function fetchWholeFeed(filter: 'starred' | 'applied'): Promise<FeedItem[]> {
  const out: FeedItem[] = [];
  const seen = new Set<string>();
  let cursor: string | undefined;
  for (let i = 0; i < MAX_FEED_PAGES; i++) {
    const page = await fetchOpportunities({ filter, limit: 50, cursor });
    for (const it of page.items) {
      if (seen.has(it.opportunity_id)) continue;
      seen.add(it.opportunity_id);
      out.push(it);
    }
    if (!page.next_cursor || page.next_cursor === cursor || page.items.length === 0) break;
    cursor = page.next_cursor;
  }
  return out;
}
