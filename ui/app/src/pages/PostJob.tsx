import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/components/ui/Button';
import { Choices, DaysLabel, PostForm } from '@/components/postjob/PostForm';
import { MyPosts } from '@/components/postjob/MyPosts';
import {
  fetchPostStatuses,
  postsApi,
  toRpcError,
  type Post,
  type PostPayment,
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
  costOf,
  cartPrice,
  isPaid,
  mapServerError,
  needsVerification,
  newIdempotencyKey,
  offeredDays,
  lengthLabel,
  lengthPrices,
  parsePostingProductId,
  priceText,
  takeParam,
  toPostInput,
  type FormErrors,
  type PostForm as Form,
} from '@/postjob/form';
import { recordPosting } from '@/postjob/probe';
import { clearDraftToken, takeDraftToken } from '@/postjob/draft';

const PAGE_PATH = '/post-job/';
/** How often, and how long, to ask about a payment after the checkout. */
export const paymentPoll = { everyMs: 3_000, forMs: 120_000 };

/** Send the browser to a checkout (a seam for tests). */
export const paymentNav = {
  go: (url: string) => window.location.assign(url),
};

/**
 * /post-job/: post a job (households and small businesses; the first post
 * is free, the rest are paid once each), and the poster's own posts under
 * it (#mine). The checkout returns to ?payment=<id>; a reminder before a
 * post ends links to ?extend=<post id>.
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
    if (cfgQ.data) recordPosting(cfgQ.data);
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
  // Read once and taken out of the address bar (a reload does not repeat them).
  const [paymentId, setPaymentId] = useState(() => takeParam('payment'));
  const [extendId] = useState(() => takeParam('extend'));
  const [redirecting, setRedirecting] = useState(false);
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

  // Arriving at /post-job/#mine: show the list (an ?extend= row scrolls itself).
  useEffect(() => {
    if (window.location.hash === '#mine' && postsQ.data && !extendId) {
      mineRef.current?.scrollIntoView({ block: 'start' });
    }
  }, [postsQ.data, extendId]);

  const refresh = () => {
    void qc.invalidateQueries({ queryKey: ['my-posts'] });
    void qc.invalidateQueries({ queryKey: ['my-posts-status'] });
    // Free post used, paid posts spent or bought.
    void qc.invalidateQueries({ queryKey: ['posting-config'] });
  };

  /** Off to the checkout; the page is left, so it stays busy until then. */
  const pay = (payment: PostPayment) => {
    setRedirecting(true);
    paymentNav.go(payment.redirectUrl);
  };

  const fail = (e: unknown, f?: Form) => {
    const paid = f ? isPaid(costOf(config, f.durationDays, { newPost: true })) : false;
    const m = mapServerError(toRpcError(e), { paid });
    if (m.field) {
      setServerErrors({ [m.field]: m.message });
      setFormError(c('form.fixErrors'));
    } else {
      setServerErrors({});
      setFormError(m.message);
    }
  };

  const create = useMutation({
    mutationFn: ({ f }: { f: Form }) =>
      postsApi.createPost(
        toPostInput(f),
        f.durationDays,
        attemptKey.current,
        draft ? draftToken : null
      ),
    onMutate: () => {
      setServerErrors({});
      setFormError('');
    },
    onSuccess: ({ post, payment }) => {
      attemptKey.current = newIdempotencyKey();
      setUseDraft(false);
      refresh();
      // Saved, waiting for payment: the checkout comes back to ?payment=.
      if (payment) return pay(payment);
      setView({ kind: 'done', post });
      requestAnimationFrame(() => topRef.current?.scrollIntoView({ block: 'start' }));
    },
    onError: (e, { f }) => fail(e, f),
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
    onError: (e) => fail(e),
  });

  const act = useMutation({
    mutationFn: async (a: {
      kind: 'close' | 'renew';
      post: Post;
      days?: number;
    }): Promise<PostPayment | null> => {
      if (a.kind === 'close') {
        await postsApi.closeMyPost(a.post.id);
        return null;
      }
      return (await postsApi.renewMyPost(a.post.id, a.days ?? config.defaultDurationDays)).payment;
    },
    onMutate: (a) => setBusyId(a.post.id),
    onSettled: () => setBusyId(null),
    onSuccess: (payment, a) => {
      refresh();
      if (payment) return pay(payment);
      toast(a.kind === 'close' ? c('mine.closed') : c('mine.renewed'), 'success');
    },
    onError: (e, a) => {
      const paid =
        a.kind === 'renew' &&
        isPaid(costOf(config, a.days ?? config.defaultDurationDays, { newPost: false }));
      toast(mapServerError(toRpcError(e), { paid }).message, 'error');
    },
  });

  const buyPack = useMutation({
    mutationFn: ({ productId }: { productId: string }) => postsApi.buyPostPack(productId),
    onSuccess: (payment) => {
      if (payment) pay(payment);
      else toast(c('err.generic'), 'error');
    },
    onError: (e) => toast(mapServerError(toRpcError(e), { paid: true }).message, 'error'),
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
        {paymentId && (
          <PaymentReturn
            paymentId={paymentId}
            config={config}
            busy={act.isPending || redirecting}
            onSettled={refresh}
            onRetry={(postId, days) =>
              act.mutate({
                kind: 'renew',
                post: (postsQ.data ?? []).find((p) => p.id === postId) ?? toPostStub(postId),
                days,
              })
            }
            onDismiss={() => setPaymentId(null)}
          />
        )}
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
              {(config.freePostAvailable || config.paidAvailable) && (
                <p className="eyebrow">
                  {config.freePostAvailable ? c('page.free') : c('page.paid')}
                </p>
              )}
              <h1 id="post-heading" className="mt-1 text-3xl sm:text-4xl">
                {view.kind === 'edit'
                  ? c('form.editTitle')
                  : config.freePostAvailable
                    ? c('page.title')
                    : c('page.titlePaid')}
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
            ) : view.kind === 'form' && offeredDays(config, { newPost: true }).length === 0 ? (
              // Paid posting off and nothing free left: say so up front
              // instead of after the poster fills in the whole form.
              <p className="callout" role="status" data-testid="paid-off">
                {c('page.paidOff')}
              </p>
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
                redirecting={redirecting}
                serverErrors={serverErrors}
                formError={formError}
                onSubmit={(f) =>
                  view.kind === 'edit'
                    ? update.mutate({ id: view.post.id, f })
                    : create.mutate({ f })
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
              extendId={extendId}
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

        {view.kind !== 'edit' && (
          <Packs
            config={config}
            busy={buyPack.isPending || redirecting}
            onBuy={(productId) => buyPack.mutate({ productId })}
          />
        )}
      </div>
    </div>
  );
}

/** The bare post RenewMyPost needs when the list has not loaded it. */
function toPostStub(id: string): Post {
  return { ...emptyPost, id };
}

const emptyPost: Post = {
  id: '',
  occupation: '',
  title: '',
  description: '',
  town: '',
  country: '',
  pay: { min: 0, max: 0, currency: '', period: '' },
  employmentType: '',
  startDate: '',
  businessName: '',
  status: '',
  expiresAt: '',
  createdAt: '',
  updatedAt: '',
  holdReason: '',
  renewable: false,
  workspaceId: '',
  free: false,
  pendingPaymentId: '',
};

/**
 * Back from the checkout (?payment=<id>): ask GetPostPayment every few
 * seconds for up to two minutes, and say where the payment stands.
 */
function PaymentReturn({
  paymentId,
  config,
  busy,
  onSettled,
  onRetry,
  onDismiss,
}: {
  paymentId: string;
  config: PostingConfig;
  busy: boolean;
  onSettled: () => void;
  onRetry: (postId: string, days: number) => void;
  onDismiss: () => void;
}) {
  const [started, setStarted] = useState(() => Date.now());
  const [timedOut, setTimedOut] = useState(false);
  const q = useQuery({
    queryKey: ['post-payment', paymentId],
    queryFn: () => postsApi.getPostPayment(paymentId),
    retry: 1,
    refetchInterval: (query) => {
      const st = query.state.data?.status;
      if (st && st !== 'pending') return false;
      if (Date.now() - started >= paymentPoll.forMs) return false;
      return paymentPoll.everyMs;
    },
  });
  const status = q.data?.status;
  // Once per final answer (onSettled is a new function every render).
  useEffect(() => {
    if (status && status !== 'pending') onSettled();
  }, [status]);
  useEffect(() => {
    if (status && status !== 'pending') return;
    const t = setTimeout(
      () => setTimedOut(true),
      Math.max(0, started + paymentPoll.forMs - Date.now())
    );
    return () => clearTimeout(t);
  }, [started, status]);

  // What the payment bought, read from its product id (any length or count).
  const product = parsePostingProductId(q.data?.productId ?? '');
  const days = product?.days ?? config.defaultDurationDays;
  // Bought on its own (no post waited on it): posts to use later.
  const pack = !!product && !q.data?.postId;

  let tone = 'callout';
  let title = c('paid.pending');
  let lead = timedOut ? c('paid.slow') : c('paid.pendingLead');
  let body: ReactNode = null;
  if (q.isError && !q.data) {
    tone = 'callout-warn';
    title = c('paid.error');
    lead = '';
  } else if (status === 'paid') {
    tone = 'callout';
    title = pack
      ? product.posts > 1
        ? c('paid.pack', { n: product.posts })
        : c('paid.one')
      : c('paid.post');
    lead = pack ? c('paid.packLead') : c('paid.postLead');
  } else if (status === 'failed') {
    tone = 'callout-warn';
    title = c('paid.failed');
    lead = c('paid.failedLead');
    if (q.data?.postId) {
      const postId = q.data.postId;
      body = (
        <Button size="lg" loading={busy} onClick={() => onRetry(postId, days)}>
          {c('paid.retry')}
        </Button>
      );
    }
  } else if (status === 'refunded') {
    tone = 'callout';
    title = c('paid.refunded');
    lead = '';
  }
  const waiting = !status || status === 'pending';

  return (
    <section
      className={`${tone} flex flex-col gap-3`}
      role="status"
      aria-live="polite"
      data-testid="payment-return"
      data-status={q.isError && !q.data ? 'error' : (status ?? 'pending')}
    >
      <p className="text-xl font-bold">{title}</p>
      {lead && <p>{lead}</p>}
      <div className="flex flex-wrap gap-2">
        {body}
        {waiting && (timedOut || q.isError) && (
          <Button
            variant="secondary"
            size="lg"
            onClick={() => {
              setStarted(Date.now());
              setTimedOut(false);
              void q.refetch();
            }}
          >
            {c('paid.check')}
          </Button>
        )}
        {!waiting && (
          <Button variant="ghost" size="lg" onClick={onDismiss}>
            {c('paid.ok')}
          </Button>
        )}
      </div>
    </section>
  );
}

/**
 * Several posts in one payment: the poster picks how many jobs and how long
 * each stays up (the lengths the server sells), and pays once for jobs × the
 * one-post price. Also lists the paid posts the poster has.
 */
function Packs({
  config,
  busy,
  onBuy,
}: {
  config: PostingConfig;
  busy: boolean;
  onBuy: (productId: string) => void;
}) {
  const lengths = lengthPrices(config);
  const max = Math.max(1, config.maxPostsPerPurchase);
  const [posts, setPosts] = useState(Math.min(3, max));
  const [days, setDays] = useState(
    () => lengths.find((p) => p.days === 30)?.days ?? lengths[0]?.days ?? 0
  );
  const have = config.credits.filter((x) => x.count > 0).sort((a, b) => a.days - b.days);
  if (!lengths.length && !have.length) return null;
  const one = lengths.find((p) => p.days === days) ?? lengths[0];
  const cart = one ? cartPrice(one, posts) : undefined;
  return (
    <section
      aria-labelledby="packs-heading"
      className="border-t border-muted pt-8"
      data-testid="post-packs"
    >
      {have.length > 0 && (
        <p className="callout mb-6" data-testid="post-credits">
          {c('packs.have')}{' '}
          {have
            .map((x) => c('packs.haveItem', { n: x.count, length: lengthLabel(x.days) }))
            .join(', ')}
        </p>
      )}
      {cart && one && (
        <>
          <h2 id="packs-heading" className="text-2xl">
            {c('packs.title')}
          </h2>
          <p className="mb-4 mt-1 text-secondary">{c('packs.lead')}</p>
          <div className="panel flex flex-col gap-4" data-product={cart.productId}>
            <label className="flex flex-col gap-1">
              <span className="font-semibold text-main">{c('packs.count')}</span>
              <select
                className="input-field"
                value={posts}
                onChange={(e) => setPosts(Number(e.target.value))}
                data-testid="pack-count"
              >
                {Array.from({ length: max }, (_, i) => i + 1).map((n) => (
                  <option key={n} value={n}>
                    {n}
                  </option>
                ))}
              </select>
            </label>
            <Choices
              label={c('packs.length')}
              value={String(one.days)}
              options={lengths.map((p) => ({
                value: String(p.days),
                label: <DaysLabel days={p.days} tag={priceText(p)} />,
              }))}
              onChange={(v) => setDays(Number(v))}
              name="pack-length"
            />
            <div className="flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between">
              <p className="font-bold text-main" data-testid="pack-item">
                {cart.posts > 1
                  ? c('packs.item', { posts: cart.posts, length: lengthLabel(cart.days) })
                  : c('packs.itemOne', { length: lengthLabel(cart.days) })}
              </p>
              <Button
                variant="secondary"
                size="lg"
                loading={busy}
                disabled={busy}
                onClick={() => onBuy(cart.productId)}
              >
                {c('packs.buy', { price: priceText(cart) })}
              </Button>
            </div>
          </div>
        </>
      )}
    </section>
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
            void startLoginReturningTo(
              login,
              // Keeps ?payment= / ?extend= (the draft token is already out of the URL).
              PAGE_PATH + window.location.search + window.location.hash
            ).then((r) => {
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
