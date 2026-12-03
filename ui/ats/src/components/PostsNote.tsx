import { MANAGE_POSTS_URL } from "../api";

/**
 * Top of every page in a personal workspace: what this workspace is, and
 * where its jobs are managed (the Post a job page, outside Hire).
 */
export function PostsNote() {
  return (
    <section
      aria-labelledby="posts-ws-h"
      className="mb-6 flex flex-col gap-3 rounded-xl bg-brand-soft p-4 sm:flex-row sm:items-center sm:justify-between sm:p-5"
      data-testid="posts-workspace"
    >
      <div className="min-w-0">
        <h2 id="posts-ws-h" className="text-lg text-brand-ink">
          My job posts
        </h2>
        <p className="text-secondary">Applicants to your free job posts. Shortlist, reject or book an interview here.</p>
      </div>
      <a href={MANAGE_POSTS_URL} className="btn-secondary btn-sm shrink-0 self-start sm:self-auto">
        Manage my posts
      </a>
    </section>
  );
}
