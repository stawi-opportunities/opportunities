import { useEffect, useState } from 'react';
import { authRuntime } from '@/auth/runtime';

/** Token roles that moderate job posts on the /admin/ console. */
export const REVIEW_ROLES = ['owner', 'admin', 'internal', 'moderator'];

/**
 * "Posts to review" under the dashboard sections, linking to the /admin/
 * console's job moderation, for people whose token carries a moderating
 * role. Everyone else sees nothing. The console checks access itself; this
 * only decides whether to offer the link.
 */
export function ReviewPostsLink() {
  const [show, setShow] = useState(false);

  useEffect(() => {
    let live = true;
    const runtime = authRuntime();
    const check = () => {
      if (runtime.getState() !== 'authenticated') {
        setShow(false);
        return;
      }
      runtime.getRoles().then(
        (roles) => live && setShow(roles.some((r) => REVIEW_ROLES.includes(r))),
        () => live && setShow(false)
      );
    };
    const off = runtime.onAuthStateChange(check);
    check();
    return () => {
      live = false;
      off();
    };
  }, []);

  if (!show) return null;
  return (
    <a
      href="/admin/"
      className="mt-4 flex min-h-[48px] items-center gap-2 rounded-xl border border-muted bg-surface px-4 text-sm font-semibold text-main hover:border-muted-strong"
      data-testid="dashboard-review-posts"
    >
      <svg
        className="h-5 w-5 shrink-0 text-brand-ink"
        fill="none"
        viewBox="0 0 24 24"
        strokeWidth={1.75}
        stroke="currentColor"
        aria-hidden="true"
      >
        <path
          strokeLinecap="round"
          strokeLinejoin="round"
          d="M9 12.75 11.25 15 15 9.75M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z"
        />
      </svg>
      Posts to review
    </a>
  );
}
