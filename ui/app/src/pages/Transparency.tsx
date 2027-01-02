import { useQuery } from '@tanstack/react-query';
import {
  fetchTransparencySnapshot,
  type OutcomeCounts,
  type SuppressedCount,
  type SuppressedNumber,
  type TransparencySnapshot,
} from '@/api/transparency';
import { QUERY_KEYS } from '@/constants/queryKeys';

function formatCount(n: number): string {
  return new Intl.NumberFormat('en-US').format(n);
}

function formatPercent(rate: number): string {
  return new Intl.NumberFormat('en-US', {
    style: 'percent',
    maximumFractionDigits: 2,
  }).format(rate);
}

function formatDays(days: number): string {
  const text = new Intl.NumberFormat('en-US', { maximumFractionDigits: 1 }).format(days);
  return `${text} ${days === 1 ? 'day' : 'days'}`;
}

function dateText(value: string): string {
  if (!value) return '';
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) return value;
  return date.toLocaleDateString('en-GB', {
    day: 'numeric',
    month: 'short',
    year: 'numeric',
    timeZone: 'UTC',
  });
}

function isPublished(count: SuppressedCount | SuppressedNumber): boolean {
  return !count.suppressed && typeof count.value === 'number' && Number.isFinite(count.value);
}

function CountValue({ metric, testId }: { metric: SuppressedCount; testId: string }) {
  if (!isPublished(metric)) {
    return (
      <span data-testid={testId} className="text-3xl font-bold text-main">
        Withheld
      </span>
    );
  }
  return (
    <span data-testid={testId} className="text-3xl font-bold text-main">
      {formatCount(metric.value as number)}
    </span>
  );
}

function OutcomeCard({
  title,
  counts,
  id,
  testId,
}: {
  title: string;
  counts: OutcomeCounts;
  id: string;
  testId: string;
}) {
  return (
    <article
      className="rounded-xl bg-surface-muted px-5 py-5"
      data-testid={testId}
      aria-labelledby={id}
    >
      <h3 id={id} className="text-lg font-semibold text-main">
        {title}
      </h3>
      <p className="mt-3 text-sm text-secondary">ATS-confirmed</p>
      <CountValue metric={counts.ats_confirmed} testId={`${testId}-ats`} />
      <p className="mt-3 text-sm text-secondary">
        Two-source verified:{' '}
        {isPublished(counts.two_source_verified) ? (
          <strong className="text-main" data-testid={`${testId}-two-source`}>
            {formatCount(counts.two_source_verified.value as number)}
          </strong>
        ) : (
          <strong className="text-main" data-testid={`${testId}-two-source`}>
            Withheld
          </strong>
        )}
      </p>
    </article>
  );
}

function SnapshotView({ snap }: { snap: TransparencySnapshot }) {
  const threshold = snap.suppression_threshold;
  const withheldNote = `Groups with fewer than ${threshold} records are withheld.`;
  const refundRatePublished = isPublished(snap.refunds.rate);
  const medianPublished = isPublished(snap.median_time_to_interview_days);

  return (
    <div data-testid="transparency-snapshot">
      <p className="text-sm text-secondary" data-testid="transparency-meta">
        Snapshot for {dateText(snap.snapshot_date) || snap.snapshot_date} · Last {snap.window_days}{' '}
        days ({dateText(snap.window_start)} to {dateText(snap.window_end)}) · {withheldNote}
      </p>

      <section className="mt-8" aria-labelledby="verified-outcomes-h">
        <h2 id="verified-outcomes-h" className="text-2xl">
          Verified outcomes
        </h2>
        <p className="mt-2 max-w-2xl text-secondary">
          Only ATS-confirmed and two-source verified events count here. Email-only and self-reported
          outcomes are never included in these figures.
        </p>
        <div className="mt-5 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
          <OutcomeCard
            id="interviews-h"
            title="Interviews"
            counts={snap.interviews}
            testId="transparency-interviews"
          />
          <OutcomeCard id="hires-h" title="Hires" counts={snap.hires} testId="transparency-hires" />
          <article
            className="rounded-xl bg-surface-muted px-5 py-5"
            data-testid="transparency-median-time"
            aria-labelledby="median-time-h"
          >
            <h3 id="median-time-h" className="text-lg font-semibold text-main">
              Median time to interview
            </h3>
            <p
              className="mt-3 text-3xl font-bold text-main"
              data-testid="transparency-median-time-value"
            >
              {medianPublished
                ? formatDays(snap.median_time_to_interview_days.value as number)
                : 'Withheld'}
            </p>
            <p className="mt-3 text-sm text-secondary">
              Days from application to the first ATS-confirmed or two-source verified interview.
            </p>
          </article>
          <article
            className="rounded-xl bg-surface-muted px-5 py-5"
            data-testid="transparency-refund-rate"
            aria-labelledby="refund-rate-h"
          >
            <h3 id="refund-rate-h" className="text-lg font-semibold text-main">
              Refund rate
            </h3>
            <p
              className="mt-3 text-3xl font-bold text-main"
              data-testid="transparency-refund-rate-value"
            >
              {refundRatePublished ? formatPercent(snap.refunds.rate.value as number) : 'Withheld'}
            </p>
            <p className="mt-3 text-sm text-secondary">
              {refundRatePublished &&
              isPublished(snap.refunds.refunded) &&
              isPublished(snap.refunds.paid_checkouts)
                ? `${formatCount(snap.refunds.refunded.value as number)} refunded of ${formatCount(
                    snap.refunds.paid_checkouts.value as number
                  )} paid checkouts in the window.`
                : 'Withheld because the paid or refunded group is below the threshold.'}
            </p>
          </article>
          <article
            className="rounded-xl bg-surface-muted px-5 py-5"
            data-testid="transparency-scam-removed"
            aria-labelledby="scam-removed-h"
          >
            <h3 id="scam-removed-h" className="text-lg font-semibold text-main">
              Scam listings removed
            </h3>
            <p
              className="mt-3 text-3xl font-bold text-main"
              data-testid="transparency-scam-removed-value"
            >
              {isPublished(snap.scam_listings_removed)
                ? formatCount(snap.scam_listings_removed.value as number)
                : 'Withheld'}
            </p>
            <p className="mt-3 text-sm text-secondary">
              Listings hidden as scams in the window, from classified signals, user flags or
              moderator review.
            </p>
          </article>
        </div>
      </section>

      <section
        className="mt-10 rounded-xl border border-muted px-5 py-5"
        aria-labelledby="email-only-h"
        data-testid="transparency-email-only"
      >
        <h2 id="email-only-h" className="text-2xl">
          Email-only outcomes
        </h2>
        <p className="mt-2 max-w-2xl text-secondary">
          Detected or confirmed from a connected mailbox with no ATS record. These are reported
          separately and are never added to the verified figures above.
        </p>
        <dl className="mt-5 grid gap-4 sm:grid-cols-2">
          <div>
            <dt className="text-sm text-secondary">Email-only interviews</dt>
            <dd
              className="mt-1 text-2xl font-bold text-main"
              data-testid="transparency-email-interviews"
            >
              {isPublished(snap.interviews.email_only)
                ? formatCount(snap.interviews.email_only.value as number)
                : 'Withheld'}
            </dd>
          </div>
          <div>
            <dt className="text-sm text-secondary">Email-only hires</dt>
            <dd
              className="mt-1 text-2xl font-bold text-main"
              data-testid="transparency-email-hires"
            >
              {isPublished(snap.hires.email_only)
                ? formatCount(snap.hires.email_only.value as number)
                : 'Withheld'}
            </dd>
          </div>
        </dl>
      </section>
    </div>
  );
}

/**
 * Public transparency page island (/transparency/). Shows only the latest
 * daily snapshot from GET /matching/transparency, with small groups withheld;
 * when no snapshot exists yet, says so instead of showing estimates.
 */
export default function Transparency() {
  const q = useQuery({
    queryKey: QUERY_KEYS.TRANSPARENCY,
    queryFn: ({ signal }) => fetchTransparencySnapshot({ signal }),
    staleTime: 5 * 60_000,
    retry: false,
  });

  if (q.isPending) {
    return (
      <p role="status" className="text-secondary">
        Loading the latest transparency snapshot…
      </p>
    );
  }
  if (q.isError) {
    return (
      <div role="alert" className="callout">
        <p>The transparency snapshot could not be loaded right now.</p>
        <button type="button" className="btn-secondary mt-3" onClick={() => void q.refetch()}>
          Try again
        </button>
      </div>
    );
  }
  if (!q.data.published || !q.data.snapshot) {
    return (
      <div className="callout" data-testid="transparency-unpublished">
        <p>No transparency snapshot has been published yet.</p>
        <p className="mt-2 text-secondary">
          The snapshot is produced daily from verified outcome, refund and moderation records. Small
          groups are withheld.
        </p>
      </div>
    );
  }
  return <SnapshotView snap={q.data.snapshot} />;
}
