import { useEffect, useRef, useState } from 'react';
import { Button } from '@/components/ui/Button';
import type { Post, PostStatus, PostingConfig } from '@/api/posts';
import { postCopy as c } from '@/postjob/copy';
import {
  STATE_COPY,
  applicantsHref,
  cardUsdPrice,
  cartPrice,
  costOf,
  displayState,
  expiryLabel,
  lengthOptions,
  offeredOr,
  priceFor,
  priceText,
  type DisplayState,
} from '@/postjob/form';
import { LengthPicker } from './LengthPicker';

const BADGE: Record<DisplayState, string> = {
  awaiting_payment: 'tag-warn',
  refunded: 'tag-danger',
  live: 'tag-brand',
  in_review: 'tag-warn',
  pending: 'tag-warn',
  removed: 'tag-danger',
  closed: 'tag',
  expired: 'tag',
};

/**
 * The poster's own posts: where each stands on the board, when it ends,
 * See applicants (in Stawi CV Hire), and Close / Add days / Edit, or Pay now
 * for a post waiting on its payment. `extendId` opens that post's "add
 * days" choice at once (the link in the reminder before a post ends).
 */
export function MyPosts({
  posts,
  statuses,
  config,
  busyId,
  extendId,
  onEdit,
  onClose,
  onRenew,
}: {
  posts: Post[];
  statuses: Record<string, PostStatus>;
  config: PostingConfig;
  busyId: string | null;
  extendId?: string | null;
  onEdit: (p: Post) => void;
  onClose: (p: Post) => void;
  onRenew: (p: Post, days: number, posts: number, currency?: 'USD') => void;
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
          extend={extendId === p.id}
          onEdit={() => onEdit(p)}
          onClose={() => onClose(p)}
          onRenew={(d, n, cur) => onRenew(p, d, n, cur)}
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
  extend,
  onEdit,
  onClose,
  onRenew,
}: {
  post: Post;
  status?: PostStatus;
  config: PostingConfig;
  busy: boolean;
  extend?: boolean;
  onEdit: () => void;
  onClose: () => void;
  onRenew: (days: number, posts: number, currency?: 'USD') => void;
}) {
  const state = displayState(post, status?.state);
  const awaiting = state === 'awaiting_payment';
  // Paid posting off: only lengths that cost no money now (the free post
  // for one awaiting its first payment, an unused paid post) are offered.
  const renewDays = lengthOptions(config, { newPost: awaiting }).flatMap((o) => o.days);
  const canAdd =
    post.renewable && state !== 'removed' && state !== 'refunded' && renewDays.length > 0;
  const [panel, setPanel] = useState<'none' | 'close' | 'renew'>(
    extend && canAdd ? 'renew' : 'none'
  );
  const [pick, setPick] = useState({
    days: offeredOr(config.defaultDurationDays, renewDays),
    posts: 1,
  });
  const rowRef = useRef<HTMLLIElement | null>(null);
  useEffect(() => {
    if (extend) rowRef.current?.scrollIntoView({ block: 'start' });
  }, [extend]);
  const cost = costOf(config, pick.days, { newPost: awaiting });
  const one = priceFor(config, pick.days);
  const cardUsd = cost.kind === 'price' ? cardUsdPrice(config, pick.days, pick.posts) : '';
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
    <li
      ref={rowRef}
      className="panel flex scroll-mt-28 flex-col gap-3"
      data-post-id={post.id}
      data-state={state}
    >
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0">
          <h3 className="break-words text-lg font-bold text-main">{title}</h3>
          <p className="text-sm text-secondary">{place}</p>
        </div>
        <div className="flex shrink-0 flex-col items-end gap-1">
          <span className={BADGE[state]} data-testid="post-state">
            {c(STATE_COPY[state])}
          </span>
          {post.free && (
            <span className="tag-brand" data-testid="post-free">
              {c('mine.free')}
            </span>
          )}
        </div>
      </div>
      {post.expiresAt && expiryLabel(post) && (
        <p className="text-sm text-secondary">{expiryLabel(post)}</p>
      )}
      {state === 'removed' && <p className="callout-warn">{c('mine.removedNote')}</p>}
      {awaiting && <p className="callout-warn">{c('mine.awaitingNote')}</p>}
      {state === 'refunded' && <p className="callout">{c('mine.refundedNote')}</p>}

      {panel === 'close' && (
        <div className="callout flex flex-col gap-3" role="group" aria-label={c('mine.close')}>
          <p>{c(awaiting ? 'mine.closeUnpaidConfirm' : 'mine.closeConfirm')}</p>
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
        <div
          className="callout flex flex-col gap-3"
          role="group"
          aria-label={awaiting ? c('run.title') : c('mine.renewTitle')}
          data-testid="renew-panel"
        >
          <LengthPicker
            config={config}
            newPost={awaiting}
            jobs={awaiting}
            label={awaiting ? c('run.title') : c('mine.renewTitle')}
            name="renew"
            value={pick}
            onChange={setPick}
          />
          <div className="flex flex-wrap gap-2">
            <Button size="lg" loading={busy} onClick={() => onRenew(pick.days, pick.posts)}>
              {cost.kind === 'price'
                ? c('mine.renewPay', {
                    price: one ? priceText(cartPrice(one, pick.posts, config.rate)) : cost.price,
                  })
                : awaiting
                  ? c('mine.postNow')
                  : c('mine.renewYes')}
            </Button>
            {cardUsd && (
              <Button
                variant="secondary"
                size="lg"
                onClick={() => onRenew(pick.days, pick.posts, 'USD')}
                disabled={busy}
                data-testid="pay-card-usd"
              >
                {c('form.payCardUsd', { price: cardUsd })}
              </Button>
            )}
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
          {canAdd && awaiting && (
            <Button onClick={() => setPanel('renew')} disabled={busy} data-testid="post-pay">
              {c('mine.payNow')}
            </Button>
          )}
          {canAdd && !awaiting && (
            <Button variant="secondary" size="sm" onClick={() => setPanel('renew')} disabled={busy}>
              {c('mine.renew')}
            </Button>
          )}
          {(open || awaiting) && (
            <Button variant="ghost" size="sm" onClick={() => setPanel('close')} disabled={busy}>
              {c('mine.close')}
            </Button>
          )}
        </div>
      )}
    </li>
  );
}
