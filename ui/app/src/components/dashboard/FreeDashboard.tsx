import { useId, useState, type FormEvent } from 'react';
import { useQuery } from '@tanstack/react-query';
import { fetchMatchSummary } from '@/api/candidates';
import { fetchProfileFields } from '@/api/profile';
import { QUERY_KEYS } from '@/constants/queryKeys';
import { onboardingCountryName } from '@/constants/countries';
import { Button } from '@/components/ui/Button';
import { SubscribePrompt } from '@/components/dashboard/SubscribePrompt';
import { MatchesBoardLinks } from '@/components/external/MatchesBoardLinks';
import type { TierAccess } from '@/utils/freeTier';

/** Placeholder rows only: nothing of a locked job is ever in the page. */
function LockedPreview({ count }: { count: number }) {
  return (
    <ul
      aria-hidden="true"
      className="pointer-events-none select-none blur-[3px]"
      data-testid="free-locked-preview"
    >
      {Array.from({ length: count }, (_, i) => (
        <li key={i} className="flex items-center gap-4 border-b border-muted py-4 last:border-b-0">
          <span className="h-11 w-11 shrink-0 rounded-leaf-sm bg-surface-muted" />
          <span className="flex flex-1 flex-col gap-2">
            <span
              className="h-3.5 rounded-full bg-muted-strong/60"
              style={{ width: `${70 - (i % 3) * 12}%` }}
            />
            <span className="h-3 w-2/5 rounded-full bg-surface-hover" />
          </span>
          <span className="h-6 w-14 rounded-full bg-brand-soft" />
        </li>
      ))}
    </ul>
  );
}

function plural(n: number, one: string, many: string): string {
  return `${n} ${n === 1 ? one : many}`;
}

/**
 * The search-first dashboard home for a seeker without a plan when
 * free_tier.json visibleMatches is 0 (no free shortlist). With the shipped
 * visibleMatches >= 1 the dashboard shows MatchesPanel instead: the free
 * shortlist with each match's fit reason. Counts come from
 * GET /me/matches/summary (what background matching really found); with no
 * answer no number is shown. No countdowns, no invented numbers, no job
 * details behind the lock.
 */
export function FreeDashboard({
  tier,
  welcome = false,
  onComparePlans,
}: {
  tier: TierAccess;
  welcome?: boolean;
  onComparePlans?: () => void;
}) {
  const ids = { q: useId(), l: useId(), search: useId(), upsell: useId() };
  const profile = useQuery({
    queryKey: QUERY_KEYS.PROFILE_FIELDS,
    queryFn: fetchProfileFields,
    staleTime: 60_000,
  });
  const summary = useQuery({
    queryKey: QUERY_KEYS.MATCH_SUMMARY,
    queryFn: fetchMatchSummary,
    staleTime: 60_000,
  });
  const job = profile.data?.target_job_title?.trim() || profile.data?.current_title?.trim() || '';
  const country = profile.data?.preferred_countries?.[0]?.toUpperCase() ?? '';
  const place =
    profile.data?.preferred_locations?.[0]?.trim() ||
    (country ? onboardingCountryName(country) : '');
  const [q, setQ] = useState<string | null>(null);
  const [l, setL] = useState<string | null>(null);
  const qv = q ?? job;
  const lv = l ?? place;

  function search(e: FormEvent) {
    e.preventDefault();
    const params = new URLSearchParams();
    if (qv.trim()) params.set('q', qv.trim());
    if (lv.trim()) params.set('l', lv.trim());
    const qs = params.toString();
    window.location.assign(`/jobs/${qs ? `?${qs}` : ''}`);
  }

  const s = summary.data;
  const days = Math.round(tier.limits.alertDelayHours / 24);
  const dayWord = (n: number) => `${n} ${n === 1 ? 'day' : 'days'}`;
  // A paused plan renews (SubscribePrompt shows Renew); a free seeker subscribes.
  const act = tier.paused ? 'Renew your plan' : 'Subscribe';
  const preview = s ? Math.min(s.strong || s.matches, tier.limits.lockedPreview) : 0;

  return (
    <div className="ds-stack" data-testid="free-dashboard">
      {welcome && (
        <div
          className="rounded-xl bg-brand-soft px-4 py-4 sm:px-5"
          role="status"
          data-testid="welcome-free"
        >
          <p className="text-lg font-bold text-main">You&apos;re all set.</p>
          <p className="mt-0.5 text-sm text-main">
            Search for jobs below. Subscribe any time and we find the jobs that fit you.
          </p>
        </div>
      )}

      <section aria-labelledby={ids.search} className="ds-stack">
        <div>
          <h2 id={ids.search} className="text-2xl font-bold">
            Find jobs
          </h2>
          <p className="mt-1 text-secondary">Search every job yourself. It is free.</p>
        </div>
        <form
          role="search"
          aria-labelledby={ids.search}
          onSubmit={search}
          className="flex flex-col gap-3 rounded-xl border border-muted bg-surface p-4 sm:flex-row sm:items-end sm:p-5"
          data-testid="free-search"
        >
          <label htmlFor={ids.q} className="min-w-0 flex-1">
            <span className="field-label">Job</span>
            <input
              id={ids.q}
              name="q"
              className="input-field"
              value={qv}
              onChange={(e) => setQ(e.target.value)}
              placeholder="For example: Cook, Nurse, Driver"
              enterKeyHint="search"
            />
          </label>
          <label htmlFor={ids.l} className="min-w-0 flex-1">
            <span className="field-label">Where</span>
            <input
              id={ids.l}
              name="l"
              className="input-field"
              value={lv}
              onChange={(e) => setL(e.target.value)}
              placeholder="Town or country"
            />
          </label>
          <Button type="submit" size="lg" className="sm:shrink-0">
            Search jobs
          </Button>
        </form>
      </section>

      <section
        aria-labelledby={ids.upsell}
        className="rounded-xl border-[1.5px] border-brand bg-surface px-4 py-5 sm:px-6"
        data-testid="free-upsell"
      >
        <h2 id={ids.upsell} className="text-xl font-bold text-main">
          {!s
            ? 'Let us find the jobs that fit you'
            : s.strong > 0
              ? `${plural(s.strong, 'strong match', 'strong matches')} found for you`
              : s.matches > 0
                ? `${plural(s.matches, 'job matches', 'jobs match')} your profile`
                : 'We are looking for strong matches for you'}
        </h2>
        <p className="mt-2 text-main">
          {!s
            ? ''
            : s.strong > 0 || s.matches > 0
              ? `${act} to see them. `
              : 'Nothing strong yet; we keep checking new jobs every day. '}
          Subscribers see every match with the fit % and how to apply, and get their best match the
          moment it appears.
        </p>
        {preview > 0 && (
          <div className="mt-4 rounded-lg border border-muted px-4">
            <LockedPreview count={preview} />
          </div>
        )}
        {days > 0 && (
          <p className="mt-3 text-sm text-secondary" data-testid="free-teaser-note">
            {tier.paused ? 'Until you renew, we' : 'On the free plan we'} send you one sample match
            at most every {dayWord(days)}, {dayWord(days)} after subscribers get it (if you get our
            messages).
          </p>
        )}
      </section>

      <SubscribePrompt tier={tier} searchFirst onComparePlans={onComparePlans} />

      {/* Boards on other sites for their job and place: more to search. */}
      <MatchesBoardLinks />
    </div>
  );
}
