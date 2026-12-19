import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Button } from '@/components/ui/Button';
import { PostForm } from '@/components/postjob/PostForm';
import { MyPosts } from '@/components/postjob/MyPosts';
import {
  fetchPostStatuses,
  postsApi,
  similarPostId,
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
  STATE_COPY,
  displayState,
  emptyForm,
  formFromInput,
  draftErrorMessage,
  formFromDraft,
  formFromPost,
  applicantsHref,
  cardUsdPrice,
  changedPrice,
  shownPay,
  costOf,
  isPaid,
  mapServerError,
  needsVerification,
  offeredDays,
  lengthLabel,
  parsePostingProductId,
  takeParam,
  toPostInput,
  type FormErrors,
  type PostForm as Form,
} from '@/postjob/form';
import { currentAccount, pendingStore } from '@/postjob/pending';
import { createPostSubmitter } from '@/postjob/submit';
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
  const [account, setAccount] = useState<string | null>(null);
  useEffect(() => {
    if (!live) return;
    let on = true;
    void currentAccount().then((id) => on && setAccount(id));
    return () => {
      on = false;
    };
  }, [live]);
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
  if (!live || cfgQ.isLoading || account === null) return <PageSkeleton />;
  const cfg = cfgQ.data;
  if (!cfg || !cfg.enabled) return <Unavailable />;
  if (needsVerification(cfg)) return <VerificationRequired />;
  return <Poster key={account} account={account} config={cfg} draftToken={draftToken} />;
}

// form: what the poster typed for a job they turn out to have already.
type View =
  | { kind: 'form' }
  | { kind: 'edit'; post: Post; form?: Form }
  | { kind: 'done'; post: Post };

/** A create refused because the poster already has that job. */
class ExistingPostError extends Error {
  constructor(readonly post: Post) {
    super('similar post');
  }
}

function Poster({
  account,
  config,
  draftToken,
}: {
  account: string;
  config: PostingConfig;
  draftToken: string | null;
}) {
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
  // A retry after a lost answer is the same post, whichever way it is paid.
  const [submitter] = useState(() => createPostSubmitter(pendingStore(account)));
  // Sent before a reload, never answered: offered again as it was.
  const [unanswered, setUnanswered] = useState(() => submitter.unanswered());
  // The poster already has the job they just sent, until they decide.
  const [existing, setExisting] = useState<{ post: Post; f: Form; currency?: 'USD' } | null>(null);
  // A checkout for another price than the page showed, until the poster decides.
  const [repriced, setRepriced] = useState<{ url: string; price: string; shown: string } | null>(
    null
  );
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
  const pay = (payment: PostPayment, currency?: 'USD') => {
    const changed = changedPrice(config, payment, currency);
    if (changed) {
      setRepriced({ url: payment.redirectUrl, ...changed });
      requestAnimationFrame(() => topRef.current?.scrollIntoView({ block: 'start' }));
      return;
    }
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
    mutationFn: async (a: { f: Form; currency?: 'USD'; separate?: boolean; go?: Post }) => {
      const { f, currency } = a;
      const input = toPostInput(f);
      const choice = { days: f.durationDays, posts: f.posts, ...shownPay(config, currency) };
      if (a.go) {
        // Continue the unpaid post they have, with what they typed now.
        const had = toPostInput(formFromPost(a.go, config));
        if (JSON.stringify(had) !== JSON.stringify(input)) {
          const post = await postsApi.updateMyPost(a.go.id, input);
          setExisting({ post, f, currency });
        }
        return submitter.renew(a.go.id, choice);
      }
      try {
        return await submitter.post({
          input,
          ...choice,
          draftToken: draft ? draftToken : null,
          separate: a.separate,
        });
      } catch (e) {
        const id = similarPostId(e);
        if (!id) throw e;
        throw new ExistingPostError(await postsApi.getMyPost(id));
      }
    },
    onMutate: () => {
      setServerErrors({});
      setFormError('');
    },
    onSuccess: ({ post, payment }, { currency }) => {
      setUseDraft(false);
      setExisting(null);
      setUnanswered(null);
      refresh();
      // Saved, waiting for payment: the checkout comes back to ?payment=.
      if (payment) return pay(payment, currency);
      setView({ kind: 'done', post });
      requestAnimationFrame(() => topRef.current?.scrollIntoView({ block: 'start' }));
    },
    onError: (e, { f, currency }) => {
      if (!(e instanceof ExistingPostError)) return fail(e, f);
      submitter.settle();
      setExisting({ post: e.post, f, currency });
      refresh();
      requestAnimationFrame(() => topRef.current?.scrollIntoView({ block: 'start' }));
    },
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
      posts?: number;
      currency?: 'USD';
    }): Promise<{ payment: PostPayment | null; added?: number; asked?: number }> => {
      if (a.kind === 'close') {
        await postsApi.closeMyPost(a.post.id);
        return { payment: null };
      }
      const days = a.days ?? config.defaultDurationDays;
      const choice = {
        days,
        posts: a.posts ?? 1,
        ...shownPay(config, a.currency),
      };
      const { payment, applied } = await submitter.renew(a.post.id, choice);
      return { payment, added: applied.days, asked: days };
    },
    onMutate: (a) => setBusyId(a.post.id),
    onSettled: () => setBusyId(null),
    onSuccess: ({ payment, added, asked }, a) => {
      refresh();
      if (payment) return pay(payment, a.currency);
      // An earlier request, whose answer was lost, went through instead.
      if (added !== undefined && asked !== undefined && added !== asked) {
        return toast(c('mine.renewedEarlier', { added, asked }), 'info', { durationMs: 10_000 });
      }
      toast(a.kind === 'close' ? c('mine.closed') : c('mine.renewed'), 'success');
    },
    onError: (e, a) => {
      const paid =
        a.kind === 'renew' &&
        isPaid(costOf(config, a.days ?? config.defaultDurationDays, { newPost: false }));
      toast(mapServerError(toRpcError(e), { paid }).message, 'error');
    },
  });

  // The notice's own buttons are far above the form's error line, so what
  // goes wrong with them is said next to them.
  const { go: wentOn, separate } = create.variables ?? {};
  const noticeFailed = view.kind === 'form' && existing !== null && Boolean(wentOn || separate);
  const noticeError = noticeFailed ? (Object.values(serverErrors)[0] ?? formError) : '';

  const initial = useMemo(
    () =>
      view.kind === 'edit'
        ? (view.form ?? formFromPost(view.post, config))
        : draft
          ? formFromDraft(draft.post, config)
          : unanswered
            ? formFromInput(unanswered.input, unanswered)
            : emptyForm(config),
    [view, config, draft, unanswered]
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
            onRetry={(postId, days, posts, currency) =>
              act.mutate({
                kind: 'renew',
                post: (postsQ.data ?? []).find((p) => p.id === postId) ?? toPostStub(postId),
                days,
                posts,
                currency,
              })
            }
            onDismiss={() => setPaymentId(null)}
          />
        )}
        {repriced ? (
          <section className="callout-warn flex flex-col gap-3" role="alert" data-testid="repriced">
            <p className="text-xl font-bold">{c('price.changed', { price: repriced.price })}</p>
            <p>{c('price.changedLead', { price: repriced.price, shown: repriced.shown })}</p>
            <div className="flex flex-wrap gap-2">
              <Button
                size="lg"
                loading={redirecting}
                onClick={() => {
                  setRedirecting(true);
                  paymentNav.go(repriced.url);
                }}
              >
                {c('price.pay', { price: repriced.price })}
              </Button>
              <Button
                variant="ghost"
                size="lg"
                onClick={() => {
                  setRepriced(null);
                  // The job is saved, under My job posts: start a new form.
                  setView({ kind: 'form' });
                  setFormKey((k) => k + 1);
                }}
              >
                {c('price.later')}
              </Button>
            </div>
          </section>
        ) : view.kind === 'done' ? (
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
            {view.kind === 'form' && <PaidPosts config={config} />}
            {view.kind === 'form' && existing && (
              <div className="callout-warn mb-6" role="alert" data-testid="existing-post">
                <h2 className="text-lg font-semibold">{c('existing.title')}</h2>
                <p className="mt-1">
                  {c('existing.lead', {
                    job: existing.post.title || existing.post.occupation,
                    town: existing.post.town,
                    state: c(
                      STATE_COPY[displayState(existing.post, statuses[existing.post.id]?.state)]
                    ),
                  })}
                </p>
                {noticeError && (
                  <p className="field-error mt-2" data-testid="existing-error">
                    {noticeError}
                  </p>
                )}
                <div className="mt-3 flex flex-wrap gap-2">
                  <Button
                    size="lg"
                    loading={create.isPending || redirecting}
                    onClick={() => {
                      const { post, f, currency } = existing;
                      if (post.status === 'awaiting_payment') {
                        create.mutate({ f, currency, go: post });
                        return;
                      }
                      setExisting(null);
                      setView({ kind: 'edit', post, form: f });
                    }}
                  >
                    {existing.post.status === 'awaiting_payment'
                      ? c('existing.continue')
                      : c('existing.edit')}
                  </Button>
                  <Button
                    variant="ghost"
                    size="lg"
                    disabled={create.isPending || redirecting}
                    onClick={() =>
                      create.mutate({ f: existing.f, currency: existing.currency, separate: true })
                    }
                  >
                    {c('existing.separate')}
                  </Button>
                </div>
              </div>
            )}
            {view.kind === 'form' && unanswered && !draft && !existing && (
              <div className="callout mb-6" role="status" data-testid="resend-note">
                <p>{c('resend.note')}</p>
                <Button
                  variant="ghost"
                  onClick={() => {
                    submitter.settle();
                    setUnanswered(null);
                    setFormKey((k) => k + 1);
                  }}
                >
                  {c('resend.drop')}
                </Button>
              </div>
            )}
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
                formError={noticeFailed ? '' : formError}
                onSubmit={(f, currency) =>
                  view.kind === 'edit'
                    ? update.mutate({ id: view.post.id, f })
                    : create.mutate({ f, currency })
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
              onRenew={(p, days, posts, currency) =>
                act.mutate({ kind: 'renew', post: p, days, posts, currency })
              }
            />
          )}
        </section>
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
  onRetry: (postId: string, days: number, posts: number, currency?: 'USD') => void;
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
      const posts = product?.posts ?? 1;
      const cardUsd = cardUsdPrice(config, days, posts);
      body = (
        <>
          <Button size="lg" loading={busy} onClick={() => onRetry(postId, days, posts)}>
            {c('paid.retry')}
          </Button>
          {cardUsd && (
            <Button
              variant="secondary"
              size="lg"
              disabled={busy}
              onClick={() => onRetry(postId, days, posts, 'USD')}
              data-testid="pay-card-usd"
            >
              {c('form.payCardUsd', { price: cardUsd })}
            </Button>
          )}
        </>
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

/** The paid posts the poster has not used yet. */
function PaidPosts({ config }: { config: PostingConfig }) {
  const have = config.credits.filter((x) => x.count > 0).sort((a, b) => a.days - b.days);
  if (!have.length) return null;
  return (
    <p className="callout mb-6" data-testid="post-credits">
      {c('packs.have')}{' '}
      {have.map((x) => c('packs.haveItem', { n: x.count, length: lengthLabel(x.days) })).join(', ')}
    </p>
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
