import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import PostJob, { paymentNav, paymentPoll } from '../PostJob';
import { DRAFT_KEY } from '@/postjob/draft';
import { ToastProvider } from '@/providers/ToastProvider';

// The visitor is in Kenya in these tests.
vi.mock('@/utils/visitorCountry', () => ({ useVisitorCountry: () => 'KE' }));
vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({
    state: 'authenticated',
    hasSession: true,
    ready: true,
    login: vi.fn(),
    logout: vi.fn(),
  }),
}));

// The ATS (Connect JSON) and the board status route, answered per method.
type Handler = (body: Record<string, unknown>) => unknown;
let handlers: Record<string, Handler> = {};
const calls: { method: string; body: Record<string, unknown>; key?: string }[] = [];
vi.mock('@/auth/runtime', () => ({
  authRuntime: () => ({
    getClaims: async () => ({ sub: 'poster_1' }),
    fetch: async (path: string, init?: { body?: string; headers?: Record<string, string> }) => {
      if (path.startsWith('/opportunities/posts/status')) return { posts: [] };
      const method = path.split('/').pop()!;
      const body = JSON.parse(init?.body ?? '{}') as Record<string, unknown>;
      calls.push({ method, body, key: init?.headers?.['Idempotency-Key'] });
      const h = handlers[method];
      if (!h) throw new Error(`API 501: {"code":"unimplemented","message":"${method}"}`);
      return h(body);
    },
  }),
}));

const PRICES = [
  { productId: 'post_14d', days: 14, posts: 1, usdCents: 700 },
  { productId: 'post_30d', days: 30, posts: 1, usdCents: 1300 },
  { productId: 'post_60d', days: 60, posts: 1, usdCents: 2600 },
  { productId: 'post_90d', days: 90, posts: 1, usdCents: 3900 },
];

function config(over: Record<string, unknown> = {}) {
  return {
    enabled: true,
    durationDays: [7, 14, 30, 60, 90],
    defaultDurationDays: 7,
    maxPostsPerPurchase: 10,
    postsPerDay: 3,
    openPostsMax: 10,
    descriptionMin: 20,
    descriptionMax: 1000,
    freePostAvailable: true,
    freePostDays: 7,
    prices: PRICES,
    paidAvailable: true,
    ...over,
  };
}

const DAY = 86_400_000;
const checkout = (id: string, productId = 'post_14d') => ({
  paymentId: id,
  productId,
  redirectUrl: `https://pay.test/${id}`,
  usdCents: 700,
  days: 14,
  posts: 1,
});

let go: ReturnType<typeof vi.fn>;

function renderAt(url: string) {
  window.history.replaceState(null, '', url);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <ToastProvider>
        <PostJob />
      </ToastProvider>
    </QueryClientProvider>
  );
}

async function fillForm() {
  const form = await screen.findByTestId('post-form');
  fireEvent.click(within(form).getByRole('radio', { name: /^Cook/ }));
  fireEvent.change(within(form).getByLabelText('Town or area'), { target: { value: 'Kisumu' } });
  fireEvent.change(within(form).getByLabelText('Describe the job'), {
    target: { value: 'Cook lunch and dinner for a family of five.' },
  });
  return form;
}

beforeEach(() => {
  calls.length = 0;
  sessionStorage.clear();
  go = vi.fn();
  paymentNav.go = go as unknown as (url: string) => void;
  paymentPoll.everyMs = 20;
  paymentPoll.forMs = 2_000;
  handlers = {
    GetPostingConfig: () => config(),
    ListMyPosts: () => ({ posts: [] }),
  };
  Element.prototype.scrollIntoView = vi.fn();
});
afterEach(() => window.history.replaceState(null, '', '/'));

describe('PostJob: paying for posts', () => {
  it('posts the free 7-day post without a checkout', async () => {
    handlers.CreatePost = () => ({ post: { id: 'p1', occupation: 'Cook', free: true } });
    renderAt('/post-job/');
    expect(await screen.findByRole('heading', { level: 1 })).toHaveTextContent(
      'Post a job for free'
    );
    const form = await fillForm();
    expect(within(form).getByRole('radio', { name: '7 days Free' })).toHaveAttribute(
      'aria-checked',
      'true'
    );
    fireEvent.click(within(form).getByRole('button', { name: 'Post the job' }));
    expect(await screen.findByTestId('post-done')).toBeInTheDocument();
    expect(go).not.toHaveBeenCalled();
    expect(calls.find((c) => c.method === 'CreatePost')!.body).toMatchObject({ duration_days: 7 });
  });

  it('sends a paid post (from a WhatsApp draft) to the checkout', async () => {
    sessionStorage.setItem(DRAFT_KEY, 'dr_token12345');
    handlers.ClaimPostDraft = () => ({
      post: {
        occupation: 'Cook',
        town: 'Kisumu',
        country: 'KE',
        description: 'Cook lunch and dinner for a family of five.',
      },
    });
    handlers.CreatePost = () => ({
      post: { id: 'p2', status: 'awaiting_payment', pendingPaymentId: 'pay_1' },
      payment: checkout('pay_1'),
    });
    renderAt('/post-job/');
    await screen.findByTestId('draft-note');
    const form = await screen.findByTestId('post-form');
    fireEvent.click(within(form).getByRole('radio', { name: 'Monthly US$13 a month' }));
    fireEvent.click(within(form).getByRole('button', { name: 'Post the job and pay US$13' }));
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_1'));
    expect(calls.find((c) => c.method === 'CreatePost')!.body).toMatchObject({
      duration_days: 30,
      draft_token: 'dr_token12345',
    });
    expect(screen.queryByTestId('post-done')).toBeNull();
    expect(screen.getByRole('button', { name: /Taking you to payment/ })).toBeInTheDocument();
  });

  it('says paid posts are off when the server cannot start a checkout', async () => {
    handlers.CreatePost = () => {
      throw new Error(
        'API 503: {"code":"unavailable","message":"ats: a dependent service is unavailable"}'
      );
    };
    renderAt('/post-job/');
    const form = await fillForm();
    fireEvent.click(within(form).getByRole('radio', { name: /^Monthly/ }));
    fireEvent.click(within(form).getByRole('button', { name: /Post the job and pay/ }));
    expect(await screen.findByTestId('post-form-error')).toHaveTextContent(
      'Paid posts are not available yet. Your first post is free.'
    );
  });

  it('shows "Post a job" and the lengths sold once the free post is used', async () => {
    handlers.GetPostingConfig = () => config({ freePostAvailable: false, defaultDurationDays: 30 });
    renderAt('/post-job/');
    const form = await screen.findByTestId('post-form');
    expect(within(form).getByRole('radio', { name: 'Monthly US$13 a month' })).toHaveAttribute(
      'aria-checked',
      'true'
    );
    expect(within(form).getByRole('radio', { name: '14 days US$7' })).toBeInTheDocument();
    expect(
      within(form).queryByRole('radio', { name: /^7 days/ }),
      '7 days is the free post only'
    ).toBeNull();
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(/^Post a job$/);
  });

  it('waits for the payment after the checkout, then says the post is up', async () => {
    let n = 0;
    handlers.GetPostPayment = () =>
      ++n < 3
        ? { status: 'pending', productId: 'post_14d', postId: 'p2' }
        : { status: 'paid', productId: 'post_14d', postId: 'p2' };
    renderAt('/post-job/?payment=pay_1');
    const box = await screen.findByTestId('payment-return');
    // Taken out of the address bar: a reload does not ask again.
    expect(window.location.search).toBe('');
    expect(box).toHaveTextContent('Waiting for your payment…');
    await waitFor(() => expect(box).toHaveAttribute('data-status', 'paid'));
    expect(box).toHaveTextContent('Paid — your post is up');
    expect(calls.filter((c) => c.method === 'GetPostPayment')[0]!.body).toEqual({
      payment_id: 'pay_1',
    });
    fireEvent.click(within(box).getByRole('button', { name: 'OK' }));
    expect(screen.queryByTestId('payment-return')).toBeNull();
  });

  it('says posts bought on their own are ready to use', async () => {
    handlers.GetPostPayment = () => ({ status: 'paid', productId: 'post_90d' });
    renderAt('/post-job/?payment=pay_8');
    const one = await screen.findByTestId('payment-return');
    await waitFor(() => expect(one).toHaveTextContent('Your paid post is ready to use'));
  });

  it('says a pack is ready to use', async () => {
    handlers.GetPostPayment = () => ({ status: 'paid', productId: 'post_14d_x5' });
    renderAt('/post-job/?payment=pay_9');
    const box = await screen.findByTestId('payment-return');
    await waitFor(() => expect(box).toHaveTextContent('Your 5 posts are ready to use'));
  });

  it('offers to pay again for the post when the payment failed', async () => {
    handlers.GetPostPayment = () => ({ status: 'failed', productId: 'post_30d', postId: 'p2' });
    handlers.RenewMyPost = () => ({ post: { id: 'p2' }, payment: checkout('pay_2', 'post_30d') });
    renderAt('/post-job/?payment=pay_1');
    const box = await screen.findByTestId('payment-return');
    await waitFor(() => expect(box).toHaveTextContent('The payment did not go through'));
    fireEvent.click(within(box).getByRole('button', { name: 'Try paying again' }));
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_2'));
    // The same length as the payment that failed.
    expect(calls.find((c) => c.method === 'RenewMyPost')!.body).toEqual({
      id: 'p2',
      duration_days: 30,
      currency: 'USD',
    });
  });

  it('stops asking after a while and lets the poster check again', async () => {
    paymentPoll.forMs = 150;
    handlers.GetPostPayment = () => ({ status: 'pending', productId: 'post_14d', postId: 'p2' });
    renderAt('/post-job/?payment=pay_1');
    const box = await screen.findByTestId('payment-return');
    await waitFor(() => expect(box).toHaveTextContent(/taking longer than usual/));
    const asked = calls.filter((c) => c.method === 'GetPostPayment').length;
    fireEvent.click(within(box).getByRole('button', { name: 'Check again' }));
    await waitFor(() =>
      expect(calls.filter((c) => c.method === 'GetPostPayment').length).toBeGreaterThan(asked)
    );
  });

  it('opens "add days" for the post a reminder links to, priced, and pays for it', async () => {
    const now = Date.now();
    handlers.GetPostingConfig = () => config({ credits: [{ days: 14, count: 1 }] });
    handlers.ListMyPosts = () => ({
      posts: [
        {
          id: 'p1',
          occupation: 'Cook',
          status: 'open',
          renewable: true,
          expiresAt: new Date(now + DAY).toISOString(),
        },
        {
          id: 'p2',
          occupation: 'Watchman',
          status: 'open',
          renewable: true,
          expiresAt: new Date(now + 5 * DAY).toISOString(),
        },
      ],
    });
    handlers.RenewMyPost = () => ({ post: { id: 'p1' }, payment: checkout('pay_3', 'post_30d') });
    renderAt('/post-job/?extend=p1');
    const panel = await screen.findByTestId('renew-panel');
    const row = panel.closest('li')!;
    expect(row).toHaveAttribute('data-post-id', 'p1');
    expect(screen.getAllByTestId('renew-panel')).toHaveLength(1);
    // More days are never free; a paid post of that length is used first.
    expect(within(panel).queryByRole('radio', { name: /^7 days/ })).toBeNull();
    expect(
      within(panel).getByRole('radio', { name: '14 days Uses 1 of your paid posts' })
    ).toBeInTheDocument();
    fireEvent.click(within(panel).getByRole('radio', { name: 'Monthly US$13 a month' }));
    fireEvent.click(within(panel).getByRole('button', { name: 'Pay US$13' }));
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_3'));
    expect(calls.find((c) => c.method === 'RenewMyPost')!.body).toEqual({
      id: 'p1',
      duration_days: 30,
      currency: 'USD',
    });
  });

  it('adds days with a paid post the poster has, without a checkout', async () => {
    handlers.GetPostingConfig = () => config({ credits: [{ days: 14, count: 1 }] });
    handlers.ListMyPosts = () => ({
      posts: [{ id: 'p1', occupation: 'Cook', status: 'expired', renewable: true }],
    });
    handlers.RenewMyPost = () => ({ post: { id: 'p1', status: 'open' } });
    renderAt('/post-job/');
    const row = (await screen.findByTestId('my-posts')).querySelector('li')!;
    fireEvent.click(within(row).getByRole('button', { name: 'Add days' }));
    fireEvent.click(within(row).getByRole('radio', { name: /^14 days/ }));
    fireEvent.click(within(row).getByRole('button', { name: 'Add days' }));
    await waitFor(() => expect(calls.some((c) => c.method === 'RenewMyPost')).toBe(true));
    expect(go).not.toHaveBeenCalled();
  });

  it('tells the poster when an earlier lost request added other days', async () => {
    handlers.GetPostingConfig = () =>
      config({
        credits: [
          { days: 14, count: 1 },
          { days: 30, count: 1 },
        ],
      });
    handlers.ListMyPosts = () => ({
      posts: [{ id: 'p1', occupation: 'Cook', status: 'expired', renewable: true }],
    });
    let n = 0;
    handlers.RenewMyPost = () => {
      if (++n === 1) throw new TypeError('Failed to fetch');
      return { post: { id: 'p1', status: 'open' } };
    };
    renderAt('/post-job/');
    const row = (await screen.findByTestId('my-posts')).querySelector('li')!;
    fireEvent.click(within(row).getByRole('button', { name: 'Add days' }));
    fireEvent.click(within(row).getByRole('radio', { name: /^14 days/ }));
    fireEvent.click(within(row).getByRole('button', { name: 'Add days' }));
    await waitFor(() => expect(n).toBe(1));
    const monthly = within(row).getByRole('radio', { name: /^Monthly/ });
    await waitFor(() => expect(monthly).toBeEnabled());
    fireEvent.click(monthly);
    fireEvent.click(within(row).getByRole('button', { name: 'Add days' }));
    expect(
      await screen.findByText(
        'Your earlier request went through: 14 days were added, not 30. To add more, choose again.'
      )
    ).toBeInTheDocument();
    const sent = calls.filter((c) => c.method === 'RenewMyPost').map((c) => c.body);
    expect(sent).toEqual([
      { id: 'p1', duration_days: 14, currency: 'USD' },
      { id: 'p1', duration_days: 14, currency: 'USD' },
    ]);
  });

  it('shows a post waiting for payment, refunded posts and the free badge', async () => {
    handlers.ListMyPosts = () => ({
      posts: [
        { id: 'p1', occupation: 'Cook', status: 'awaiting_payment', renewable: true },
        { id: 'p2', occupation: 'Watchman', status: 'refunded' },
        { id: 'p3', occupation: 'House help', status: 'open', free: true },
      ],
    });
    renderAt('/post-job/');
    const list = await screen.findByTestId('my-posts');
    const [unpaid, refunded, free] = Array.from(list.querySelectorAll('li'));
    expect(within(unpaid!).getByTestId('post-state')).toHaveTextContent('Waiting for payment');
    expect(unpaid).toHaveTextContent('People cannot see this job yet');
    expect(within(unpaid!).queryByRole('button', { name: 'Edit' })).toBeNull();
    fireEvent.click(within(unpaid!).getByRole('button', { name: 'Pay now' }));
    // While the free post is unused, a waiting post can still be it (7 days).
    expect(within(unpaid!).getByRole('button', { name: 'Put the job up' })).toBeInTheDocument();
    expect(within(unpaid!).getByTestId('renew-panel')).toHaveTextContent('Free');
    expect(within(refunded!).getByTestId('post-state')).toHaveTextContent('Refunded — taken down');
    expect(within(refunded!).queryByRole('button', { name: /Add days|Pay now/ })).toBeNull();
    expect(within(free!).getByTestId('post-free')).toHaveTextContent('Free post');
    expect(within(unpaid!).queryByTestId('post-free')).toBeNull();
  });

  it('charges a waiting post once the free post is used', async () => {
    handlers.GetPostingConfig = () => config({ freePostAvailable: false, defaultDurationDays: 30 });
    handlers.ListMyPosts = () => ({
      posts: [{ id: 'p1', occupation: 'Cook', status: 'awaiting_payment', renewable: true }],
    });
    renderAt('/post-job/');
    const list = await screen.findByTestId('my-posts');
    const unpaid = list.querySelector('li')!;
    fireEvent.click(within(unpaid).getByRole('button', { name: 'Pay now' }));
    expect(within(unpaid).getByRole('button', { name: 'Pay US$13' })).toBeInTheDocument();
  });

  it('sells several jobs with the post in one payment and lists the paid posts left', async () => {
    handlers.GetPostingConfig = () =>
      config({ freePostAvailable: false, credits: [{ days: 7, count: 2 }] });
    handlers.CreatePost = () => ({
      post: { id: 'p4', status: 'awaiting_payment', pendingPaymentId: 'pay_4' },
      payment: checkout('pay_4', 'post_30d_x3'),
    });
    renderAt('/post-job/');
    expect(await screen.findByTestId('post-credits')).toHaveTextContent(
      'Posts you have paid for: 2 of 7 days'
    );
    const form = await fillForm();
    fireEvent.click(within(form).getByRole('radio', { name: /^Monthly/ }));
    const more = () =>
      within(within(form).getByTestId('stepper-jobs')).getByRole('button', { name: /^More/ });
    fireEvent.click(more());
    fireEvent.click(more());
    expect(within(form).getByTestId('post-total')).toHaveTextContent('3 jobs × 1 month');
    expect(within(form).getByTestId('post-total')).toHaveTextContent('US$39');
    fireEvent.click(within(form).getByRole('button', { name: 'Post the job and pay US$39' }));
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_4'));
    const sent = calls.filter((c) => c.method === 'CreatePost');
    expect(sent, 'one payment for all three').toHaveLength(1);
    expect(sent[0]!.body).toMatchObject({ duration_days: 30, posts: 3 });
  });
});

describe('PostJob: paid posting not available yet', () => {
  const paidOff = (over: Record<string, unknown> = {}) => config({ paidAvailable: false, ...over });

  it('offers only the free post: no longer lengths, no packs', async () => {
    handlers.GetPostingConfig = () => paidOff();
    handlers.CreatePost = () => ({ post: { id: 'p1', occupation: 'Cook', free: true } });
    renderAt('/post-job/');
    const form = await fillForm();
    const runs = within(form).getAllByRole('radio', { name: /^\d+ days/ });
    expect(runs).toHaveLength(1);
    expect(runs[0]).toHaveAccessibleName(/^7 days/);
    expect(within(form).queryByTestId('stepper-jobs')).toBeNull();
    fireEvent.click(within(form).getByRole('button', { name: /Post the job/ }));
    await waitFor(() => expect(calls.some((c) => c.method === 'CreatePost')).toBe(true));
    expect(calls.find((c) => c.method === 'CreatePost')!.body).toMatchObject({
      duration_days: 7,
    });
  });

  it('treats a config without the field (an older backend) as paid posting off', async () => {
    const older: Record<string, unknown> = config();
    delete older.paidAvailable;
    handlers.GetPostingConfig = () => older;
    renderAt('/post-job/');
    const form = await screen.findByTestId('post-form');
    expect(within(form).queryByRole('radio', { name: /^30 days/ })).toBeNull();
    expect(within(form).queryByTestId('stepper-jobs')).toBeNull();
  });

  it('says so up front once the free post is used, instead of showing the form', async () => {
    handlers.GetPostingConfig = () => paidOff({ freePostAvailable: false });
    renderAt('/post-job/');
    expect(await screen.findByTestId('paid-off')).toHaveTextContent(
      'paid posts are not available yet'
    );
    expect(screen.queryByTestId('post-form')).toBeNull();
    expect(screen.queryByText('Pay once for each post. No monthly fee.')).toBeNull();
  });

  it('still lets a poster use a paid post they already have', async () => {
    handlers.GetPostingConfig = () =>
      paidOff({ freePostAvailable: false, credits: [{ days: 14, count: 1 }] });
    renderAt('/post-job/');
    const form = await screen.findByTestId('post-form');
    const runs = within(form).getAllByRole('radio', { name: /^\d+ days/ });
    expect(runs).toHaveLength(1);
    expect(runs[0]).toHaveAccessibleName(/^14 days/);
    expect(runs[0]).toHaveAttribute('aria-checked', 'true');
  });

  it('offers no adding days or paying for posts', async () => {
    handlers.GetPostingConfig = () => paidOff({ freePostAvailable: false });
    handlers.ListMyPosts = () => ({
      posts: [
        { id: 'p1', occupation: 'Cook', status: 'expired', renewable: true },
        { id: 'p2', occupation: 'Watchman', status: 'awaiting_payment', renewable: true },
      ],
    });
    renderAt('/post-job/?extend=p1');
    const list = await screen.findByTestId('my-posts');
    expect(within(list).queryByRole('button', { name: /Add days|Pay now/ })).toBeNull();
    expect(within(list).queryByTestId('renew-panel')).toBeNull();
  });
});

describe('PostJob: local prices', () => {
  // GetPostingConfig for a Kenyan caller: KES prices (int64 amountMinor as
  // a string, as protojson writes it) and card in USD offered.
  const KES: Record<string, [string, string]> = {
    post_14d: ['91200', 'KES 912'],
    post_30d: ['169300', 'KES 1,693'],
    post_60d: ['338600', 'KES 3,386'],
    post_90d: ['507900', 'KES 5,079'],
  };
  const kenya = (over: Record<string, unknown> = {}) =>
    config({
      currency: 'KES',
      usdCard: true,
      rate: { currency: 'KES', micros: 130230000, id: 'r1' },
      prices: PRICES.map((p) => ({
        ...p,
        amountMinor: KES[p.productId]![0],
        currency: 'KES',
        display: KES[p.productId]![1],
      })),
      ...over,
    });

  it('shows a Kenyan poster KES prices and posts at the local price', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    handlers.CreatePost = () => ({
      post: { id: 'p5', status: 'awaiting_payment', pendingPaymentId: 'pay_5' },
      payment: checkout('pay_5'),
    });
    renderAt('/post-job/');
    const form = await fillForm();
    expect(within(form).getByRole('radio', { name: '14 days KES 912' })).toBeInTheDocument();
    fireEvent.click(within(form).getByRole('radio', { name: '14 days KES 912' }));
    const pay = within(form).getByRole('button', { name: 'Post the job and pay KES 912' });
    expect(pay).toBeInTheDocument();
    fireEvent.click(pay);
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_5'));
    const body = calls.find((c) => c.method === 'CreatePost')!.body;
    expect(body).toMatchObject({ duration_days: 14 });
    expect(body).not.toHaveProperty('currency');
  });

  it('pays for a new post by card in US dollars instead: two ways to pay, the total in each', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    handlers.CreatePost = () => ({
      post: { id: 'p6', status: 'awaiting_payment', pendingPaymentId: 'pay_6' },
      payment: checkout('pay_6'),
    });
    renderAt('/post-job/');
    const form = await fillForm();
    fireEvent.click(within(form).getByRole('radio', { name: '14 days KES 912' }));
    fireEvent.click(
      within(form).getByRole('button', {
        name: 'More: How many jobs',
      })
    );
    expect(within(form).getAllByRole('button', { name: /\bpay\b/i })).toHaveLength(2);
    expect(
      within(form).getByRole('button', { name: 'Post the job and pay KES 1,823' })
    ).toBeInTheDocument();
    fireEvent.click(
      within(form).getByRole('button', { name: 'Pay by card in US dollars (US$14)' })
    );
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_6'));
    expect(calls.find((c) => c.method === 'CreatePost')!.body).toMatchObject({
      duration_days: 14,
      posts: 2,
      currency: 'USD',
    });
  });

  it('offers no second way to pay in US dollars, for the free post, or where card is not offered', async () => {
    const card = () => screen.queryByTestId('pay-card-usd');
    handlers.GetPostingConfig = () => kenya();
    const free = renderAt('/post-job/');
    await fillForm();
    expect(card()).toBeNull();
    free.unmount();

    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false, usdCard: false });
    const local = renderAt('/post-job/');
    await fillForm();
    expect(card()).toBeNull();
    local.unmount();

    handlers.GetPostingConfig = () => config({ freePostAvailable: false, usdCard: true });
    renderAt('/post-job/');
    await fillForm();
    expect(card()).toBeNull();
  });

  it('offers the card again, beside the local price, when a payment failed', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    handlers.GetPostPayment = () => ({ status: 'failed', productId: 'post_30d_x2', postId: 'p2' });
    handlers.RenewMyPost = () => ({ post: { id: 'p2' }, payment: checkout('pay_c') });
    renderAt('/post-job/?payment=pay_1');
    const box = await screen.findByTestId('payment-return');
    const card = await within(box).findByRole('button', {
      name: 'Pay by card in US dollars (US$26)',
    });
    expect(within(box).getAllByRole('button', { name: /pay/i })).toHaveLength(2);
    fireEvent.click(card);
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_c'));
    expect(calls.find((c) => c.method === 'RenewMyPost')!.body).toEqual({
      id: 'p2',
      duration_days: 30,
      posts: 2,
      currency: 'USD',
    });
  });

  it('the other pay button works after a lost answer, on the same post', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    let n = 0;
    handlers.CreatePost = () => {
      if (++n === 1) throw new TypeError('Failed to fetch');
      return { post: { id: 'p7', status: 'awaiting_payment' }, payment: checkout('pay_lost') };
    };
    handlers.RenewMyPost = () => ({ post: { id: 'p7' }, payment: checkout('pay_card') });
    renderAt('/post-job/');
    const form = await fillForm();
    fireEvent.click(within(form).getByRole('radio', { name: '14 days KES 912' }));
    fireEvent.click(within(form).getByRole('button', { name: 'Post the job and pay KES 912' }));
    await waitFor(() => expect(n).toBe(1));
    const card = within(form).getByTestId('pay-card-usd');
    await waitFor(() => expect(card).toBeEnabled());
    fireEvent.click(card);
    await waitFor(() => expect(go).toHaveBeenCalledExactlyOnceWith('https://pay.test/pay_card'));
    const creates = calls.filter((c) => c.method === 'CreatePost');
    expect(creates[1]!.body).toEqual(creates[0]!.body);
    expect(calls.find((c) => c.method === 'RenewMyPost')!.body).toMatchObject({
      id: 'p7',
      currency: 'USD',
    });
  });

  it('after a reload a lost job is filled in again and sent under the same key', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    let n = 0;
    handlers.CreatePost = () => {
      if (++n === 1) throw new TypeError('Failed to fetch');
      return { post: { id: 'p7', status: 'awaiting_payment' }, payment: checkout('pay_again') };
    };
    const page = renderAt('/post-job/');
    const form = await fillForm();
    fireEvent.click(within(form).getByRole('radio', { name: '14 days KES 912' }));
    fireEvent.click(within(form).getByRole('button', { name: 'Post the job and pay KES 912' }));
    await waitFor(() => expect(n).toBe(1));
    page.unmount();

    renderAt('/post-job/');
    expect(await screen.findByTestId('resend-note')).toHaveTextContent('not be posted twice');
    const again = screen.getByTestId('post-form');
    fireEvent.click(within(again).getByRole('button', { name: 'Post the job and pay KES 912' }));
    await waitFor(() => expect(go).toHaveBeenCalledExactlyOnceWith('https://pay.test/pay_again'));
    const creates = calls.filter((c) => c.method === 'CreatePost');
    expect(creates).toHaveLength(2);
    expect(creates[1]).toEqual(creates[0]);
    expect(creates[0]!.key).toBeTruthy();
  });

  it('shows the job the poster already has: continue it, or post a separate one', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    const have = {
      id: 'p5',
      occupation: 'Cook',
      town: 'Kisumo',
      country: 'KE',
      description: 'Cook lunch and dinner for a family of five.',
      status: 'awaiting_payment',
    };
    handlers.CreatePost = (b) => {
      if (b.check_similar) {
        throw new Error('API 409: {"code":"already_exists","message":"ats: similar_post: p5"}');
      }
      return { post: { id: 'p6', status: 'awaiting_payment' }, payment: checkout('pay_sep') };
    };
    handlers.GetMyPost = () => ({ post: have });
    handlers.UpdateMyPost = () => ({ post: { ...have, town: 'Kisumu' } });
    handlers.RenewMyPost = () => ({ post: have, payment: checkout('pay_go') });
    renderAt('/post-job/');
    const form = await fillForm();
    fireEvent.click(within(form).getByRole('radio', { name: '14 days KES 912' }));
    fireEvent.click(within(form).getByRole('button', { name: 'Post the job and pay KES 912' }));
    const notice = await screen.findByTestId('existing-post');
    expect(notice).toHaveTextContent('Cook, Kisumo. Waiting for payment.');
    fireEvent.click(within(notice).getByRole('button', { name: 'Continue with that one' }));
    await waitFor(() => expect(go).toHaveBeenCalledExactlyOnceWith('https://pay.test/pay_go'));
    expect(calls.find((c) => c.method === 'UpdateMyPost')!.body).toMatchObject({
      id: 'p5',
      post: { town: 'Kisumu' },
    });
    expect(calls.find((c) => c.method === 'RenewMyPost')!.body).toEqual({
      id: 'p5',
      duration_days: 14,
      rate_id: 'r1',
    });
    expect(calls.filter((c) => c.method === 'CreatePost')).toHaveLength(1);
  });

  it('says what went wrong next to the button that was pressed', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    const have = { id: 'p5', occupation: 'Cook', town: 'Kisumu', status: 'awaiting_payment' };
    handlers.CreatePost = (b) => {
      if (b.check_similar) {
        throw new Error('API 409: {"code":"already_exists","message":"ats: similar_post: p5"}');
      }
      throw new Error('API 503: {"code":"unavailable","message":"down"}');
    };
    handlers.GetMyPost = () => ({ post: have });
    handlers.UpdateMyPost = () => ({ post: have });
    handlers.RenewMyPost = () => {
      throw new Error('API 412: {"code":"failed_precondition","message":"not now"}');
    };
    renderAt('/post-job/');
    const form = await fillForm();
    const submit = within(form).getByRole('button', { name: /^Post the job/ });
    fireEvent.click(submit);
    const notice = await screen.findByTestId('existing-post');
    expect(within(notice).queryByTestId('existing-error')).toBeNull();

    for (const name of ['Continue with that one', 'Post a separate job']) {
      fireEvent.click(within(notice).getByRole('button', { name }));
      await waitFor(() =>
        expect(within(notice).getByTestId('existing-error')).not.toBeEmptyDOMElement()
      );
      expect(screen.queryByTestId('post-form-error')).toBeNull();
      await waitFor(() =>
        expect(within(notice).getByRole('button', { name: 'Post a separate job' })).toBeEnabled()
      );
    }
    expect(go).not.toHaveBeenCalled();

    // The form's own button still answers next to itself.
    handlers.CreatePost = () => {
      throw new Error('API 503: {"code":"unavailable","message":"down"}');
    };
    fireEvent.click(submit);
    expect(await screen.findByTestId('post-form-error')).toBeInTheDocument();
    expect(within(notice).queryByTestId('existing-error')).toBeNull();
  });

  it('a job already up can be edited with the new text, or posted separately', async () => {
    const have = { id: 'p5', occupation: 'Cook', town: 'Kisumu', country: 'KE', status: 'open' };
    handlers.CreatePost = (b) => {
      if (b.check_similar) {
        throw new Error('API 409: {"code":"already_exists","message":"ats: similar_post: p5"}');
      }
      return { post: { id: 'p6', occupation: 'Cook' } };
    };
    handlers.GetMyPost = () => ({ post: have });
    renderAt('/post-job/');
    fireEvent.click(within(await fillForm()).getByRole('button', { name: 'Post the job' }));
    let notice = await screen.findByTestId('existing-post');
    fireEvent.click(within(notice).getByRole('button', { name: 'Edit that one' }));
    expect(await screen.findByRole('heading', { level: 1 })).toHaveTextContent(
      'Change your job post'
    );
    expect(screen.getByLabelText('Describe the job')).toHaveValue(
      'Cook lunch and dinner for a family of five.'
    );
    expect(calls.some((c) => c.method === 'RenewMyPost')).toBe(false);
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }));

    fireEvent.click(within(await fillForm()).getByRole('button', { name: 'Post the job' }));
    notice = await screen.findByTestId('existing-post');
    fireEvent.click(within(notice).getByRole('button', { name: 'Post a separate job' }));
    expect(await screen.findByTestId('post-done')).toBeInTheDocument();
    const last = calls.filter((c) => c.method === 'CreatePost').at(-1)!;
    expect(last.body).not.toHaveProperty('check_similar');
  });

  it('asks before opening a checkout for another price than the one shown', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    handlers.CreatePost = () => ({
      post: { id: 'p8', status: 'awaiting_payment' },
      payment: { ...checkout('pay_8'), amountMinor: '105000', currency: 'KES' },
    });
    renderAt('/post-job/');
    const form = await fillForm();
    fireEvent.click(within(form).getByRole('radio', { name: '14 days KES 912' }));
    fireEvent.click(within(form).getByRole('button', { name: 'Post the job and pay KES 912' }));
    const box = await screen.findByTestId('repriced');
    expect(box).toHaveTextContent('The price is KES 1,050');
    expect(box).toHaveTextContent('This page showed KES 912');
    expect(go).not.toHaveBeenCalled();
    fireEvent.click(within(box).getByRole('button', { name: 'Pay KES 1,050' }));
    expect(go).toHaveBeenCalledWith('https://pay.test/pay_8');
  });

  it('after "Not now" the same job goes on with the post it made', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    const payment = (id: string) => ({ ...checkout(id), amountMinor: '105000', currency: 'KES' });
    handlers.CreatePost = () => ({
      post: { id: 'p8', status: 'awaiting_payment' },
      payment: payment('pay_8'),
    });
    handlers.GetMyPost = () => ({ post: { id: 'p8', status: 'awaiting_payment' } });
    handlers.RenewMyPost = () => ({ post: { id: 'p8' }, payment: payment('pay_9') });
    renderAt('/post-job/');
    const send = async () => {
      const form = await fillForm();
      fireEvent.click(within(form).getByRole('radio', { name: '14 days KES 912' }));
      fireEvent.click(within(form).getByRole('button', { name: 'Post the job and pay KES 912' }));
      return screen.findByTestId('repriced');
    };
    fireEvent.click(within(await send()).getByRole('button', { name: 'Not now' }));
    fireEvent.click(within(await send()).getByRole('button', { name: 'Pay KES 1,050' }));
    expect(go).toHaveBeenCalledExactlyOnceWith('https://pay.test/pay_9');
    expect(calls.filter((c) => c.method === 'CreatePost')).toHaveLength(1);
    expect(calls.find((c) => c.method === 'RenewMyPost')!.body).toMatchObject({ id: 'p8' });
  });

  it('opens the checkout when the amount is the one shown', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    handlers.CreatePost = (body) => ({
      post: { id: 'p9', status: 'awaiting_payment' },
      payment: {
        ...checkout('pay_9'),
        ...(body.currency
          ? { amountMinor: '700', currency: 'USD' }
          : { amountMinor: '91200', currency: 'KES' }),
      },
    });
    for (const name of ['Post the job and pay KES 912', 'Pay by card in US dollars (US$7)']) {
      const view = renderAt('/post-job/');
      const form = await fillForm();
      fireEvent.click(within(form).getByRole('radio', { name: '14 days KES 912' }));
      fireEvent.click(within(form).getByRole('button', { name }));
      await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_9'));
      go.mockClear();
      view.unmount();
      sessionStorage.clear(); // each is a first post
    }
  });

  it('renews a post at the local price from the renew panel', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false, defaultDurationDays: 30 });
    handlers.ListMyPosts = () => ({
      posts: [{ id: 'p1', occupation: 'Cook', status: 'awaiting_payment', renewable: true }],
    });
    handlers.RenewMyPost = () => ({ post: { id: 'p1' }, payment: checkout('pay_7', 'post_30d') });
    renderAt('/post-job/');
    const list = await screen.findByTestId('my-posts');
    const row = list.querySelector('li')!;
    fireEvent.click(within(row).getByRole('button', { name: 'Pay now' }));
    const pay = within(row).getByRole('button', { name: 'Pay KES 1,693' });
    expect(pay).toBeInTheDocument();
    fireEvent.click(pay);
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_7'));
    expect(calls.find((c) => c.method === 'RenewMyPost')!.body).toEqual({
      id: 'p1',
      duration_days: 30,
      rate_id: 'r1',
    });
  });

  it.each([
    ['retries an unpaid post', 'awaiting_payment', 'Pay now'],
    ['adds days to a live post', 'open', 'Add days'],
  ])('%s by card in US dollars', async (_, status, open) => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false, defaultDurationDays: 30 });
    handlers.ListMyPosts = () => ({
      posts: [{ id: 'p1', occupation: 'Cook', status, renewable: true }],
    });
    handlers.RenewMyPost = () => ({ post: { id: 'p1' }, payment: checkout('pay_8', 'post_30d') });
    renderAt('/post-job/');
    const row = (await screen.findByTestId('my-posts')).querySelector('li')!;
    fireEvent.click(within(row).getByRole('button', { name: open }));
    fireEvent.click(within(row).getByRole('button', { name: 'Pay by card in US dollars (US$13)' }));
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_8'));
    expect(calls.find((c) => c.method === 'RenewMyPost')!.body).toEqual({
      id: 'p1',
      duration_days: 30,
      currency: 'USD',
    });
  });

  it('closes an unpaid post', async () => {
    handlers.ListMyPosts = () => ({
      posts: [{ id: 'p1', occupation: 'Cook', status: 'awaiting_payment', renewable: true }],
    });
    handlers.CloseMyPost = () => ({ post: { id: 'p1', status: 'closed' } });
    renderAt('/post-job/');
    const row = (await screen.findByTestId('my-posts')).querySelector('li')!;
    fireEvent.click(within(row).getByRole('button', { name: 'Close' }));
    expect(row).toHaveTextContent('You have not paid for it');
    fireEvent.click(within(row).getByRole('button', { name: 'Yes, close it' }));
    await waitFor(() =>
      expect(calls.find((c) => c.method === 'CloseMyPost')!.body).toEqual({ id: 'p1' })
    );
  });
});
