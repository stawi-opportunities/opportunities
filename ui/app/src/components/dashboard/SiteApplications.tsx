import { useQuery } from '@tanstack/react-query';
import { listMyApplications, type MyApplication } from '@/apply/api';
import { appliedOn } from '@/apply/ApplyPanel';
import { applyCopy as c, type ApplyCopyKey } from '@/apply/copy';

const STAGE_KEYS: Record<string, ApplyCopyKey> = {
  applied: 'stage.applied',
  screen: 'stage.screen',
  interview: 'stage.interview',
  offer: 'stage.offer',
  hired: 'stage.hired',
  rejected: 'stage.rejected',
  withdrawn: 'stage.withdrawn',
};

/** Where an application stands, in words (a closed status wins over the stage). */
export function stageLabel(a: Pick<MyApplication, 'stage' | 'status'>): string {
  const key =
    a.status === 'rejected' || a.status === 'withdrawn' || a.status === 'hired'
      ? a.status
      : a.stage;
  const k = STAGE_KEYS[key];
  return k ? c(k) : c('stage.applied');
}

/**
 * Applications sent on Stawi CV itself (Stawi CV Hire jobs and free job
 * posts; AtsService.ListMyApplications). Shown above the feed pipeline when
 * there are any; nothing when there are none or the ATS cannot be reached.
 */
export function SiteApplications() {
  const q = useQuery({
    queryKey: ['my-site-applications'],
    queryFn: listMyApplications,
    retry: false,
    staleTime: 60_000,
  });
  const apps = q.data ?? [];
  if (!apps.length) return null;
  return (
    <section aria-labelledby="site-apps-heading" data-testid="site-applications">
      <h2 id="site-apps-heading" className="text-lg font-semibold text-main">
        {c('mine.title')}
      </h2>
      <p className="mt-1 text-sm text-secondary">{c('mine.lead')}</p>
      <ul className="mt-3 flex flex-col gap-2">
        {apps.map((a) => (
          <li
            key={a.id}
            className="flex flex-wrap items-start justify-between gap-x-3 gap-y-1 rounded-lg border border-muted bg-surface p-3"
          >
            <div className="min-w-0">
              <p className="break-words font-semibold text-main">{a.jobTitle || '—'}</p>
              {a.employerName && <p className="text-sm text-secondary">{a.employerName}</p>}
              {appliedOn(a.createdAt) && (
                <p className="text-xs text-secondary">
                  {c('mine.applied', { date: appliedOn(a.createdAt) })}
                </p>
              )}
            </div>
            <span className="tag shrink-0" data-testid="site-application-stage">
              {stageLabel(a)}
            </span>
          </li>
        ))}
      </ul>
    </section>
  );
}
