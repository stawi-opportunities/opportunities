import { useEffect, useMemo, useRef, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/components/ui/Button';
import { PostForm } from '@/components/postjob/PostForm';
import { MyPosts } from '@/components/postjob/MyPosts';
import {
  fetchPostStatuses,
  postsApi,
  toRpcError,
  type Post,
  type PostStatus,
  type PostingConfig,
} from '@/api/posts';
import { useAuth } from '@/providers/AuthProvider';
import { startLoginReturningTo } from '@/auth/startLogin';
import { useToast } from '@/hooks/useToast';
import { postCopy as c } from '@/postjob/copy';
import {
  displayState,
  emptyForm,
  draftErrorMessage,
  formFromDraft,
  formFromPost,
  applicantsHref,
  mapServerError,
  needsVerification,
  newIdempotencyKey,
  toPostInput,
  type FormErrors,
  type PostForm as Form,
} from '@/postjob/form';
import { recordPosting } from '@/postjob/probe';
import { clearDraftToken, takeDraftToken } from '@/postjob/draft';

const PAGE_PATH = '/post-job/';

/**
 * /post-job/: post a job for free (households and small businesses), and
 * the poster's own posts under it (#mine).
 *
 * Shown only once GetPostingConfig says posting is enabled for the signed-in
 * caller; until then (older backend, network error, not configured) the
 * page says "coming soon" and links to jobs. Signed-out visitors are asked
 * to sign in first, since that is the only way to ask.
 */
export default function PostJob() {
  const { hasSession, ready, state } = useAuth();
  const signedIn = hasSession && state !== 'unauthenticated';
  // A WhatsApp/SMS draft link's token, read once (out of the URL already).
  const [draftToken] = useState(() => takeDraftToken());

  if (!ready && !hasSession) return <PageSkeleton />;
  if (!signedIn) return <SignInGate draft={Boolean(draftToken)} />;
  return <SignedInPostJob draftToken={draftToken} />;
}

function SignedInPostJob({ draftToken }: { draftToken: string | null }) {
  const { state } = useAuth();
  // Ask only once the session is restored (a hinted session may still be
  // initializing; asking then would fail and read as "not available").
  const live = state === 'authenticated' || state === 'refreshing';
  const cfgQ = useQuery({
    queryKey: ['posting-config'],
    queryFn: postsApi.getPostingConfig,
    enabled: live,
    retry: false,
    staleTime: 5 * 60_000,
  });
  useEffect(() => {
    if (cfgQ.data) recordPosting(cfgQ.data.enabled);
    // Posting off: the draft link cannot be used here; do not keep it.
    if (cfgQ.data && !cfgQ.data.enabled) clearDraftToken();
  }, [cfgQ.data]);

  if (state === 'error') return <Unavailable />;
  if (!live || cfgQ.isLoading) return <PageSkeleton />;
  const cfg = cfgQ.data;
  if (!cfg || !cfg.enabled) return <Unavailable />;
  if (needsVerification(cfg)) return <VerificationRequired />;
  return <Poster config={cfg} draftToken={draftToken} />;
}

type View = { kind: 'form' } | { kind: 'edit'; post: Post } | { kind: 'done'; post: Post };

function Poster({ config, draftToken }: { config: PostingConfig; draftToken: string | null }) {
  const qc = useQueryClient();
  const [useDraft, setUseDraft] = useState(true);
  const draftQ = useQuery({
    queryKey: ['post-draft', draftToken],
    queryFn: () => postsApi.claimPostDraft(draftToken!),
    enabled: Boolean(draftToken),
    retry: false,
    staleTime: Infinity,
    gcTime: Infinity,
  });
  // Claimed or refused: the one-time token is done with either way.
  useEffect(() => {
    if (draftQ.isSuccess || draftQ.isError) clearDraftToken();
  }, [draftQ.isSuccess, draftQ.isError]);
  const draftError = draftQ.isError ? draftErrorMessage(toRpcError(draftQ.error)) : null;
  const draft = useDraft ? draftQ.data : undefined;
  const { push: toast } = useToast();
  const [view, setView] = useState<View>({ kind: 'form' });
  const [formKey, setFormKey] = useState(0);
  const [serverErrors, setServerErrors] = useState<FormErrors>({});
  const [formError, setFormError] = useState('');
  const [busyId, setBusyId] = useState<string | null>(null);
  // One key per post attempt: a retry after a lost answer is the same post.
  const attemptKey = useRef(newIdempotencyKey());
  const topRef = useRef<HTMLDivElement | null>(null);
  const mineRef = useRef<HTMLElement | null>(null);

  const postsQ = useQuery({
    queryKey: ['my-posts'],
    queryFn: postsApi.listMyPosts,
    retry: 1,
  });
  const ids = useMemo(() => (postsQ.data ?? []).map((p) => p.id), [postsQ.data]);
  const statusQ = useQuery({
    queryKey: ['my-posts-status', ids.join(',')],
    queryFn: () => fetchPostStatuses(ids),
    enabled: ids.length > 0,
    retry: 1,
  });
  const statuses = useMemo(() => {
    const m: Record<string, PostStatus> = {};
    for (const s of statusQ.data ?? []) m[s.id] = s;
    return m;
  }, [statusQ.data]);

  // Arriving at /post-job/#mine: show the list.
  useEffect(() => {
    if (window.location.hash === '#mine' && postsQ.data) {
      mineRef.current?.scrollIntoView({ block: 'start' });
    }
  }, [postsQ.data]);

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['my-posts'] });
    void qc.invalidateQueries({ queryKey: ['my-posts-status'] });
  };

  const fail = (e: unknown) => {
    const m = mapServerError(toRpcError(e));
    if (m.field) {
      setServerErrors({ [m.field]: m.message });
      setFormError(c('form.fixErrors'));
    } else {
      setServerErrors({});
      setFormError(m.message);
    }
  };

  const create = useMutation({
    mutationFn: (f: Form) =>
      postsApi.createPost(toPostInput(f), f.durationDays, attemptKey.current),
    onMutate: () => {
      setServerErrors({});
      setFormError('');
    },
    onSuccess: (post) => {
      attemptKey.current = newIdempotencyKey();
      setUseDraft(false);
      setView({ kind: 'done', post });
      refresh();
      requestAnimationFrame(() => topRef.current?.scrollIntoView({ block: 'start' }));
    },
    onError: fail,
  });

  const update = useMutation({
    mutationFn: ({ id, f }: { id: string; f: Form }) => postsApi.updateMyPost(id, toPostInput(f)),
    onMutate: () => {
      setServerErrors({});
      setFormError('');
    },
    onSuccess: () => {
      toast(c('mine.saved'), 'success');
      setView({ kind: 'form' });
      setFormKey((k) => k + 1);
      refresh();
      requestAnimationFrame(() => mineRef.current?.scrollIntoView({ block: 'start' }));
    },
    onError: fail,
  });

  const act = useMutation({
    mutationFn: async (a: { kind: 'close' | 'renew'; post: Post; days?: number }) =>
      a.kind === 'close'
        ? postsApi.closeMyPost(a.post.id)
        : postsApi.renewMyPost(a.post.id, a.days ?? config.defaultDurationDays),
    onMutate: (a) => setBusyId(a.post.id),
    onSettled: () => setBusyId(null),
    onSuccess: (_p, a) => {
      toast(a.kind === 'close' ? c('mine.closed') : c('mine.renewed'), 'success');
      refresh();
    },
    onError: (e) => toast(mapServerError(toRpcError(e)).message, 'error'),
  });

  const initial = useMemo(
    () =>
      view.kind === 'edit'
        ? formFromPost(view.post, config)
        : draft
          ? formFromDraft(draft.post, config)
          : emptyForm(config),
    [view, config, draft]
  );

  return (
    <div className="container-narrow py-6 sm:py-12" ref={topRef}>
      <div className="mx-auto flex max-w-xl flex-col gap-10">
        {view.kind === 'done' ? (
          <Done
            post={
              view.post.workspaceId ? view.post : { ...view.post, workspaceId: config.workspaceId }
            }
            status={statuses[view.post.id]}
            onAnother={() => {
              setView({ kind: 'form' });
              setFormKey((k) => k + 1);
            }}
            onMine={() => mineRef.current?.scrollIntoView({ block: 'start' })}
          />
        ) : (
          <section aria-labelledby="post-heading">
            <header className="mb-6">
              <p className="eyebrow">{c('page.free')}</p>
              <h1 id="post-heading" className="mt-1 text-3xl sm:text-4xl">
                {view.kind === 'edit' ? c('form.editTitle') : c('page.title')}
              </h1>
              {view.kind === 'form' && <p className="lead mt-3">{c('page.lead')}</p>}
            </header>
            {view.kind === 'form' && draft && (
              <p className="callout mb-6" role="status" data-testid="draft-note">
                {c('draft.note')}
              </p>
            )}
            {view.kind === 'form' && useDraft && draftError && (
              <p className="callout-warn mb-6" role="alert" data-testid="draft-error">
                {draftError}
              </p>
            )}
            {view.kind === 'form' && draftQ.isLoading ? (
              <div aria-busy="true" aria-label={c('draft.loading')} className="skeleton h-96" />
            ) : (
              <PostForm
                key={
                  view.kind === 'edit'
                    ? `edit-${view.post.id}`
                    : `new-${formKey}${draft ? '-draft' : ''}`
                }
                config={config}
                initial={initial}
                mode={view.kind === 'edit' ? 'edit' : 'create'}
                busy={create.isPending || update.isPending}
                serverErrors={serverErrors}
                formError={formError}
                onSubmit={(f) =>
                  view.kind === 'edit' ? update.mutate({ id: view.post.id, f }) : create.mutate(f)
                }
                onCancel={
                  view.kind === 'edit'
                    ? () => {
                        setView({ kind: 'form' });
                        setServerErrors({});
                        setFormError('');
                      }
                    : undefined
                }
              />
            )}
            {view.kind === 'form' && config.postsPerDay > 0 && config.openPostsMax > 0 && (
              <p className="mt-4 text-sm text-secondary">
                {c('form.limits', { day: config.postsPerDay, open: config.openPostsMax })}
              </p>
            )}
          </section>
        )}

        <section
          id="mine"
          ref={mineRef}
          aria-labelledby="mine-heading"
          className="scroll-mt-28 border-t border-muted pt-8"
        >
          <h2 id="mine-heading" className="mb-4 text-2xl">
            {c('mine.title')}
          </h2>
          {postsQ.isLoading && <div className="skeleton h-32" />}
          {postsQ.isError && (
            <p className="callout-warn" role="alert">
              {c('mine.error')}{' '}
              <button type="button" className="link" onClick={() => void postsQ.refetch()}>
                {c('page.retry')}
              </button>
            </p>
          )}
          {postsQ.data && (
            <MyPosts
              posts={postsQ.data}
              statuses={statuses}
              config={config}
              busyId={busyId}
              onEdit={(p) => {
                setServerErrors({});
                setFormError('');
                setView({ kind: 'edit', post: p });
                requestAnimationFrame(() => topRef.current?.scrollIntoView({ block: 'start' }));
              }}
              onClose={(p) => act.mutate({ kind: 'close', post: p })}
              onRenew={(p, days) => act.mutate({ kind: 'renew', post: p, days })}
            />
          )}
        </section>
      </div>
    </div>
  );
}

function Done({
  post,
  status,
  onAnother,
  onMine,
}: {
  post: Post;
  status?: PostStatus;
  onAnother: () => void;
  onMine: () => void;
}) {
  const { push: toast } = useToast();
  const state = displayState(post, status?.state);
  const live = state === 'live' && Boolean(status?.slug);
  const href = live ? `/jobs/${encodeURIComponent(status!.slug)}/` : '';
  const applicants = applicantsHref(post);
  const headingRef = useRef<HTMLHeadingElement | null>(null);
  useEffect(() => headingRef.current?.focus(), []);

  async function share() {
    const url = `${window.location.origin}${href}`;
    try {
      if (navigator.share) {
        await navigator.share({ title: post.occupation, url });
        return;
      }
      await navigator.clipboard.writeText(url);
      toast(c('done.copied'), 'success');
    } catch {
      /* dismissed */
    }
  }

  return (
    <section className="well flex flex-col gap-4" data-testid="post-done" data-state={state}>
      <span
        aria-hidden="true"
        className={`grid h-14 w-14 place-items-center rounded-leaf-sm text-2xl ${
          live ? 'bg-brand text-brand-on' : 'bg-warning-soft text-warning-ink'
        }`}
      >
        {live ? '✓' : '⏳'}
      </span>
      <h1 ref={headingRef} tabIndex={-1} className="text-3xl outline-none">
        {live ? c('done.liveTitle') : c('done.reviewTitle')}
      </h1>
      <p className="text-secondary" data-testid="done-lead">
        {live ? c('done.liveLead') : c('done.reviewLead')}
      </p>
      <div className="flex flex-col gap-2 sm:flex-row sm:flex-wrap">
        {live && (
          <>
            {applicants && (
              <Button as="a" href={applicants} size="lg" data-testid="done-applicants">
                {c('done.applicants')}
              </Button>
            )}
            <Button as="a" href={href} variant={applicants ? 'secondary' : 'primary'} size="lg">
              {c('done.view')}
            </Button>
            <Button variant="secondary" size="lg" onClick={() => void share()}>
              {c('done.share')}
            </Button>
          </>
        )}
        {!live && (
          <Button size="lg" onClick={onMine}>
            {c('done.mine')}
          </Button>
        )}
        <Button variant="ghost" size="lg" onClick={onAnother}>
          {c('done.another')}
        </Button>
      </div>
    </section>
  );
}

function SignInGate({ draft }: { draft: boolean }) {
  const { login } = useAuth();
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  return (
    <div className="container-narrow py-12 sm:py-20">
      <div
        className="well mx-auto flex max-w-md flex-col gap-4 text-center"
        data-testid="post-signin"
      >
        <h1 className="text-3xl">{c('gate.title')}</h1>
        <p className="text-secondary">{draft ? c('gate.leadDraft') : c('gate.lead')}</p>
        <Button
          size="lg"
          block
          loading={busy}
          onClick={() => {
            setBusy(true);
            setError('');
            void startLoginReturningTo(login, PAGE_PATH + window.location.hash).then((r) => {
              setBusy(false);
              if (!r.ok && r.message) setError(c('gate.signinError'));
            });
          }}
        >
          {c('gate.signin')}
        </Button>
        {error && (
          <p className="field-error" role="alert">
            {error}
          </p>
        )}
      </div>
    </div>
  );
}

/** The account has no confirmed email or phone yet (blocker from the backend). */
function VerificationRequired() {
  const { logout } = useAuth();
  return (
    <div className="container-narrow py-12 sm:py-20">
      <div className="well mx-auto flex max-w-md flex-col gap-4" data-testid="post-verify-required">
        <h1 className="text-3xl">{c('verify.title')}</h1>
        <p className="text-secondary">{c('verify.lead')}</p>
        <Button size="lg" block onClick={() => void logout()}>
          {c('verify.signout')}
        </Button>
        <p className="text-sm text-secondary">{c('verify.after')}</p>
      </div>
    </div>
  );
}

function Unavailable() {
  return (
    <div className="container-narrow py-12 sm:py-20">
      <div
        className="well mx-auto flex max-w-md flex-col gap-4 text-center"
        data-testid="post-unavailable"
      >
        <h1 className="text-3xl">{c('page.unavailable.title')}</h1>
        <p className="text-secondary">{c('page.unavailable.lead')}</p>
        <Button as="a" href="/jobs/" size="lg" block>
          {c('page.unavailable.browse')}
        </Button>
      </div>
    </div>
  );
}

function PageSkeleton() {
  return (
    <div className="container-narrow py-8 sm:py-14" aria-busy="true" aria-label={c('page.loading')}>
      <div className="mx-auto flex max-w-xl flex-col gap-6">
        <div className="skeleton h-5 w-48" />
        <div className="skeleton h-12 w-4/5" />
        <div className="skeleton h-48" />
      </div>
    </div>
  );
}
