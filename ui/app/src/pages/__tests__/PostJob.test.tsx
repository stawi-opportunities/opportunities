import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import PostJob, { paymentNav, paymentPoll } from '../PostJob';
import { DRAFT_KEY } from '@/postjob/draft';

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
const calls: { method: string; body: Record<string, unknown> }[] = [];
vi.mock('@/auth/runtime', () => ({
  authRuntime: () => ({
    fetch: async (path: string, init?: { body?: string }) => {
      if (path.startsWith('/opportunities/posts/status')) return { posts: [] };
      const method = path.split('/').pop()!;
      const body = JSON.parse(init?.body ?? '{}') as Record<string, unknown>;
      calls.push({ method, body });
      const h = handlers[method];
      if (!h) throw new Error(`API 501: {"code":"unimplemented","message":"${method}"}`);
      return h(body);
    },
  }),
}));

const PRICES = [
  { productId: 'post_7d', days: 7, posts: 1, usdCents: 500 },
  { productId: 'post_14d', days: 14, posts: 1, usdCents: 800 },
  { productId: 'post_30d', days: 30, posts: 1, usdCents: 1200 },
  { productId: 'post_14d_x5', days: 14, posts: 5, usdCents: 3400, discountPercent: 15 },
  { productId: 'post_30d_x10', days: 30, posts: 10, usdCents: 9000, discountPercent: 25 },
];

function config(over: Record<string, unknown> = {}) {
  return {
    enabled: true,
    durationDays: [7, 14, 30],
    defaultDurationDays: 7,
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
  usdCents: 800,
  days: 14,
  posts: 1,
});

let go: ReturnType<typeof vi.fn>;

function renderAt(url: string) {
  window.history.replaceState(null, '', url);
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <PostJob />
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
    fireEvent.click(within(form).getByRole('radio', { name: '14 days US$8' }));
    fireEvent.click(within(form).getByRole('button', { name: 'Post the job and pay US$8' }));
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_1'));
    expect(calls.find((c) => c.method === 'CreatePost')!.body).toMatchObject({
      duration_days: 14,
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
    fireEvent.click(within(form).getByRole('radio', { name: /^30 days/ }));
    fireEvent.click(within(form).getByRole('button', { name: /Post the job and pay/ }));
    expect(await screen.findByTestId('post-form-error')).toHaveTextContent(
      'Paid posts are not available yet. Your first post is free.'
    );
  });

  it('shows "Post a job" and prices 7 days once the free post is used', async () => {
    handlers.GetPostingConfig = () => config({ freePostAvailable: false });
    renderAt('/post-job/');
    expect(await screen.findByRole('radio', { name: '7 days US$5' })).toBeInTheDocument();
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
    expect(within(panel).getByRole('radio', { name: '7 days US$5' })).toBeInTheDocument();
    expect(
      within(panel).getByRole('radio', { name: '14 days Uses 1 of your paid posts' })
    ).toBeInTheDocument();
    fireEvent.click(within(panel).getByRole('radio', { name: '30 days US$12' }));
    fireEvent.click(within(panel).getByRole('button', { name: 'Pay US$12' }));
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_3'));
    expect(calls.find((c) => c.method === 'RenewMyPost')!.body).toEqual({
      id: 'p1',
      duration_days: 30,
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
    handlers.GetPostingConfig = () => config({ freePostAvailable: false });
    handlers.ListMyPosts = () => ({
      posts: [{ id: 'p1', occupation: 'Cook', status: 'awaiting_payment', renewable: true }],
    });
    renderAt('/post-job/');
    const list = await screen.findByTestId('my-posts');
    const unpaid = list.querySelector('li')!;
    fireEvent.click(within(unpaid).getByRole('button', { name: 'Pay now' }));
    expect(within(unpaid).getByRole('button', { name: 'Pay US$5' })).toBeInTheDocument();
  });

  it('sells packs from the server prices and lists the paid posts left', async () => {
    handlers.GetPostingConfig = () => config({ credits: [{ days: 30, count: 3 }] });
    handlers.BuyPostPack = () => ({ payment: checkout('pay_4', 'post_14d_x5') });
    renderAt('/post-job/');
    const packs = await screen.findByTestId('post-packs');
    expect(within(packs).getByTestId('post-credits')).toHaveTextContent(
      'Posts you have paid for: 3 of 30 days'
    );
    const items = packs.querySelectorAll('[data-product]');
    expect(Array.from(items).map((i) => i.getAttribute('data-product'))).toEqual([
      'post_14d_x5',
      'post_30d_x10',
    ]);
    expect(items[0]).toHaveTextContent('5 posts of 14 days');
    expect(items[0]).toHaveTextContent('Save 15%');
    fireEvent.click(within(packs).getByRole('button', { name: 'Buy for US$34' }));
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_4'));
    expect(calls.find((c) => c.method === 'BuyPostPack')!.body).toEqual({
      product_id: 'post_14d_x5',
    });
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
    expect(screen.queryByTestId('post-packs')).toBeNull();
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
    expect(screen.queryByTestId('post-packs')).toBeNull();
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
    post_7d: ['65000', 'KES 650'],
    post_14d: ['105000', 'KES 1,050'],
    post_30d: ['155000', 'KES 1,550'],
    post_14d_x5: ['445000', 'KES 4,450'],
    post_30d_x10: ['1165000', 'KES 11,650'],
  };
  const kenya = (over: Record<string, unknown> = {}) =>
    config({
      currency: 'KES',
      usdCard: true,
      prices: PRICES.map((p) => ({
        ...p,
        amountMinor: KES[p.productId]![0],
        currency: 'KES',
        display: KES[p.productId]![1],
      })),
      ...over,
    });

  it('shows a Kenyan poster KES prices and posts with card in USD on request', async () => {
    handlers.GetPostingConfig = () => kenya();
    handlers.CreatePost = () => ({
      post: { id: 'p5', status: 'awaiting_payment', pendingPaymentId: 'pay_5' },
      payment: checkout('pay_5'),
    });
    renderAt('/post-job/');
    const form = await fillForm();
    expect(within(form).getByRole('radio', { name: '14 days KES 1,050' })).toBeInTheDocument();
    fireEvent.click(within(form).getByRole('radio', { name: '14 days KES 1,050' }));
    expect(
      within(form).getByRole('button', { name: 'Post the job and pay KES 1,050' })
    ).toBeInTheDocument();
    fireEvent.click(
      within(form).getByRole('button', { name: 'Pay by card in USD instead (US$8)' })
    );
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_5'));
    expect(calls.find((c) => c.method === 'CreatePost')!.body).toMatchObject({
      duration_days: 14,
      currency: 'USD',
    });
  });

  it('charges the local price by default (no currency sent)', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    handlers.BuyPostPack = () => ({ payment: checkout('pay_6', 'post_14d_x5') });
    renderAt('/post-job/');
    const packs = await screen.findByTestId('post-packs');
    fireEvent.click(within(packs).getByRole('button', { name: 'Buy for KES 4,450' }));
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_6'));
    expect(calls.find((c) => c.method === 'BuyPostPack')!.body).toEqual({
      product_id: 'post_14d_x5',
    });
  });

  it('renews a post by card in USD from the renew panel', async () => {
    handlers.GetPostingConfig = () => kenya({ freePostAvailable: false });
    handlers.ListMyPosts = () => ({
      posts: [{ id: 'p1', occupation: 'Cook', status: 'awaiting_payment', renewable: true }],
    });
    handlers.RenewMyPost = () => ({ post: { id: 'p1' }, payment: checkout('pay_7', 'post_7d') });
    renderAt('/post-job/');
    const list = await screen.findByTestId('my-posts');
    const row = list.querySelector('li')!;
    fireEvent.click(within(row).getByRole('button', { name: 'Pay now' }));
    expect(within(row).getByRole('button', { name: 'Pay KES 650' })).toBeInTheDocument();
    fireEvent.click(within(row).getByRole('button', { name: 'Pay by card in USD instead (US$5)' }));
    await waitFor(() => expect(go).toHaveBeenCalledWith('https://pay.test/pay_7'));
    expect(calls.find((c) => c.method === 'RenewMyPost')!.body).toEqual({
      id: 'p1',
      duration_days: 7,
      currency: 'USD',
    });
  });

  it('offers no USD option where the local price takes cards (Nigeria) or is USD', async () => {
    handlers.GetPostingConfig = () => kenya({ currency: 'NGN', usdCard: false });
    renderAt('/post-job/');
    await screen.findByTestId('post-packs');
    expect(screen.queryByTestId('pay-usd-card')).toBeNull();
  });
});
