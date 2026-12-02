import { usePostingEnabled } from '@/postjob/probe';

/** "Post a job — free" under the dashboard sections, once posting is on. */
export function PostJobLink() {
  const enabled = usePostingEnabled();
  if (!enabled) return null;
  return (
    <a
      href="/post-job/"
      className="mt-4 flex min-h-[48px] items-center gap-2 rounded-xl border border-muted bg-surface px-4 text-sm font-semibold text-main hover:border-muted-strong"
      data-testid="dashboard-post-job"
    >
      <span aria-hidden="true" className="text-brand-ink">
        +
      </span>
      Post a job — free
    </a>
  );
}
