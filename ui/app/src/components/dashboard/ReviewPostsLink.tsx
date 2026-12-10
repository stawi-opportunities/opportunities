import { useEffect, useState, type ReactElement } from 'react';
import { authRuntime } from '@/auth/runtime';

/**
 * Token roles the /admin/ console lets in (its accessFromRoles): owners and
 * admins see everything, moderators only Posts to review.
 */
export const REVIEW_ROLES = ['owner', 'admin', 'moderator'];
export const CONSOLE_ROLES = ['owner', 'admin'];

/** The console's moderation queue (its POSTS_TO_REVIEW route under /admin). */
export const POSTS_TO_REVIEW_URL = '/admin/jobs?review=posts';
export const CONSOLE_URL = '/admin/';

/** The signed-in token's roles; empty while signed out or loading. */
function useTokenRoles(): string[] {
  const [roles, setRoles] = useState<string[]>([]);
  useEffect(() => {
    let live = true;
    const runtime = authRuntime();
    const signedIn = () => runtime.getState() === 'authenticated';
    const check = () => {
      if (!signedIn()) {
        setRoles([]);
        return;
      }
      runtime.getRoles().then(
        // The session may have ended while the roles were read.
        (r) => live && setRoles(signedIn() ? r : []),
        () => live && setRoles([])
      );
    };
    const off = runtime.onAuthStateChange(check);
    check();
    return () => {
      live = false;
      off();
    };
  }, []);
  return roles;
}

const icon = (d: string): ReactElement => (
  <svg
    className="h-5 w-5 shrink-0 text-brand-ink"
    fill="none"
    viewBox="0 0 24 24"
    strokeWidth={1.75}
    stroke="currentColor"
    aria-hidden="true"
  >
    <path strokeLinecap="round" strokeLinejoin="round" d={d} />
  </svg>
);

const linkClass =
  'mt-4 flex min-h-[48px] items-center gap-2 rounded-xl border border-muted bg-surface px-4 text-sm font-semibold text-main hover:border-muted-strong';

/**
 * Links to the /admin/ console under the dashboard sections, by token role:
 * "Posts to review" (job moderation) for owners, admins and moderators, and
 * "Operator console" for owners and admins. Everyone else sees nothing. The
 * console checks access itself; this only decides what to offer.
 */
export function ReviewPostsLink() {
  const roles = useTokenRoles();
  const has = (allowed: string[]) => roles.some((r) => allowed.includes(r));
  return (
    <>
      {has(REVIEW_ROLES) && (
        <a href={POSTS_TO_REVIEW_URL} className={linkClass} data-testid="dashboard-review-posts">
          {icon('M9 12.75 11.25 15 15 9.75M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0Z')}
          Posts to review
        </a>
      )}
      {has(CONSOLE_ROLES) && (
        <a href={CONSOLE_URL} className={linkClass} data-testid="dashboard-operator-console">
          {icon('M3.75 5.25h16.5v10.5H3.75zM8.25 19.5h7.5M12 15.75v3.75')}
          Operator console
        </a>
      )}
    </>
  );
}
