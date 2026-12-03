import { useState } from 'react';
import { Button } from '@/components/ui/Button';
import type { BoardState, Post, PostStatus, PostingConfig } from '@/api/posts';
import { postCopy as c } from '@/postjob/copy';
import { STATE_COPY, applicantsHref, displayState, expiryLabel } from '@/postjob/form';
import { Choices } from './PostForm';

const BADGE: Record<BoardState, string> = {
  live: 'tag-brand',
  in_review: 'tag-warn',
  pending: 'tag-warn',
  removed: 'tag-danger',
  closed: 'tag',
  expired: 'tag',
};

/**
 * The poster's own posts: where each stands on the board, when it ends,
 * See applicants (in Stawi CV Hire), and Close / Renew / Edit.
 */
export function MyPosts({
  posts,
  statuses,
  config,
  busyId,
  onEdit,
  onClose,
  onRenew,
}: {
  posts: Post[];
  statuses: Record<string, PostStatus>;
  config: PostingConfig;
  busyId: string | null;
  onEdit: (p: Post) => void;
  onClose: (p: Post) => void;
  onRenew: (p: Post, days: number) => void;
}) {
  if (!posts.length) {
    return <p className="text-secondary">{c('mine.empty')}</p>;
  }
  return (
    <ul className="flex flex-col gap-3" data-testid="my-posts">
      {posts.map((p) => (
        <PostRow
          key={`${p.id}:${p.status}:${p.expiresAt}`}
          post={p}
          status={statuses[p.id]}
          config={config}
          busy={busyId === p.id}
          onEdit={() => onEdit(p)}
          onClose={() => onClose(p)}
          onRenew={(d) => onRenew(p, d)}
        />
      ))}
    </ul>
  );
}

function PostRow({
  post,
  status,
  config,
  busy,
  onEdit,
  onClose,
  onRenew,
}: {
  post: Post;
  status?: PostStatus;
  config: PostingConfig;
  busy: boolean;
  onEdit: () => void;
  onClose: () => void;
  onRenew: (days: number) => void;
}) {
  const [panel, setPanel] = useState<'none' | 'close' | 'renew'>('none');
  const [days, setDays] = useState(String(config.defaultDurationDays));
  const state = displayState(post, status?.state);
  const open = post.status === 'open' && state !== 'removed';
  const title = post.title || post.occupation;
  const place = [post.town, post.country].filter(Boolean).join(', ');
  const href = status?.slug && state === 'live' ? `/jobs/${encodeURIComponent(status.slug)}/` : '';
  // The post's applicants live in the poster's personal Hire workspace.
  const applicants = applicantsHref({
    id: post.id,
    workspaceId: post.workspaceId || config.workspaceId,
  });

  return (
    <li className="panel flex flex-col gap-3" data-post-id={post.id} data-state={state}>
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h3 className="break-words text-lg font-bold text-main">{title}</h3>
          <p className="text-sm text-secondary">{place}</p>
        </div>
        <span className={`${BADGE[state]} shrink-0`} data-testid="post-state">
          {c(STATE_COPY[state])}
        </span>
      </div>
      {post.expiresAt && <p className="text-sm text-secondary">{expiryLabel(post)}</p>}
      {state === 'removed' && <p className="callout-warn">{c('mine.removedNote')}</p>}

      {panel === 'close' && (
        <div className="callout flex flex-col gap-3" role="group" aria-label={c('mine.close')}>
          <p>{c('mine.closeConfirm')}</p>
          <div className="flex flex-wrap gap-2">
            <Button variant="danger" loading={busy} onClick={onClose}>
              {c('mine.closeYes')}
            </Button>
            <Button variant="ghost" onClick={() => setPanel('none')}>
              {c('mine.keep')}
            </Button>
          </div>
        </div>
      )}
      {panel === 'renew' && (
        <div className="callout flex flex-col gap-3" role="group" aria-label={c('mine.renewTitle')}>
          <Choices
            label={c('mine.renewTitle')}
            value={days}
            options={config.durationDays.map((d) => ({
              value: String(d),
              label: c('run.days', { n: d }),
            }))}
            onChange={setDays}
            name="renew"
            big
          />
          <div className="flex flex-wrap gap-2">
            <Button loading={busy} onClick={() => onRenew(Number(days))}>
              {c('mine.renewYes')}
            </Button>
            <Button variant="ghost" onClick={() => setPanel('none')}>
              {c('form.cancel')}
            </Button>
          </div>
        </div>
      )}

      {panel === 'none' && (
        <div className="flex flex-wrap gap-2">
          {applicants && (
            <Button
              as="a"
              href={applicants}
              size="sm"
              data-testid="post-applicants"
              title={c('mine.applicantsHint')}
            >
              {c('mine.applicants')}
            </Button>
          )}
          {href && (
            <Button as="a" href={href} variant="secondary" size="sm">
              {c('mine.view')}
            </Button>
          )}
          {open && (
            <Button variant="secondary" size="sm" onClick={onEdit} disabled={busy}>
              {c('mine.edit')}
            </Button>
          )}
          {post.renewable && state !== 'removed' && (
            <Button variant="secondary" size="sm" onClick={() => setPanel('renew')} disabled={busy}>
              {c('mine.renew')}
            </Button>
          )}
          {open && (
            <Button variant="ghost" size="sm" onClick={() => setPanel('close')} disabled={busy}>
              {c('mine.close')}
            </Button>
          )}
        </div>
      )}
    </li>
  );
}
