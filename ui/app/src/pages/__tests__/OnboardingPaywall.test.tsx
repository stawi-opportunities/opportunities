import { describe, it, expect, vi, beforeEach } from 'vitest';
import { act, render, screen, fireEvent, waitFor } from '@testing-library/react';
import Onboarding from '../Onboarding';
import * as checkout from '@/utils/checkout';
import * as profile from '@/api/profile';
import * as candidates from '@/api/candidates';
import { resetBillingPlansCache } from '@/utils/localPrice';

// Signed-in, unpaid user whose profile is complete and who came to buy
// (/onboarding/?plan=starter from the pricing page): the paywall phase.
vi.mock('@/providers/AuthProvider', () => ({
  useAuth: () => ({
    state: 'authenticated',
    hasSession: true,
    ready: true,
    login: vi.fn(),
    logout: vi.fn(),
    runtime: {},
  }),
}));

vi.mock('@/hooks/useUserContext', () => ({
  useUserContext: () => ({
    stage: 'onboarding_paywall',
    label: 'Choose a plan',
    summary: 'Your profile is ready — subscribe to unlock matching.',
    homePath: '/onboarding/',
    dashboardAllowed: true,
    onboardingAllowed: true,
    entitled: false,
    subscriptionStatus: 'none',
    readiness: null,
    resolving: false,
  }),
}));

// Checkout is an external payment provider: the boundary is stubbed.
vi.mock('@/utils/checkout', () => ({ startCheckoutAndNavigate: vi.fn() }));
vi.mock('@/api/profile', () => ({
  fetchMeCV: vi.fn(),
  submitOnboarding: vi.fn(),
  fetchProfileFields: vi.fn(async () => null),
}));
// Prices come from the billing API, which follows the caller's country: a
// test must not read them over the network (the live answer differs by
// machine). Unanswered, the paywall shows the static US$ prices and checks
// out with no currency.
vi.mock('@/api/billing', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/billing')>()),
  fetchBillingPlans: vi.fn(async () => {
    throw new Error('billing plans not served in tests');
  }),
}));
vi.mock('@/api/candidates', () => ({
  fetchOnboardingDraft: vi.fn(),
  saveOnboardingDraft: vi.fn(),
}));

const startCheckout = checkout.startCheckoutAndNavigate as ReturnType<typeof vi.fn>;
const submit = profile.submitOnboarding as ReturnType<typeof vi.fn>;
const fetchCV = profile.fetchMeCV as ReturnType<typeof vi.fn>;
const fetchDraft = candidates.fetchOnboardingDraft as ReturnType<typeof vi.fn>;
const saveDraft = candidates.saveOnboardingDraft as ReturnType<typeof vi.fn>;

beforeEach(() => {
  vi.clearAllMocks();
  resetBillingPlansCache();
  window.history.replaceState({}, '', '/onboarding/?plan=starter');
  fetchDraft.mockResolvedValue({
    step: 2,
    fields: { target_job_title: 'Registered nurse', country: 'KE' },
    messages: [],
  });
  fetchCV.mockResolvedValue({ present: true, placement_ready: true });
  saveDraft.mockResolvedValue(undefined);
  submit.mockResolvedValue({ id: 'c1', profile_id: 'p1' });
  startCheckout.mockResolvedValue({});
});

async function paywall() {
  render(<Onboarding />);
  return screen.findByTestId('plan-comparison');
}

const confirm = (plan = 'starter') => screen.getByTestId(`subscribe-${plan}`);

describe('onboarding paywall', () => {
  it('shows exactly the two plans, free as a line; nothing is paid or saved until a tap', async () => {
    await paywall();
    const shown = Array.from(
      document.querySelectorAll('[data-options="subscription"] [data-plan]')
    ).map((e) => e.getAttribute('data-plan'));
    expect(shown, 'never a third option (owner, 2026-12-19)').toEqual(['starter', 'managed']);
    expect(document.querySelectorAll('[data-plan]')).toHaveLength(2);
    expect(screen.getByTestId('plan-free')).toHaveTextContent('Without a plan:');
    expect(confirm()).toHaveAccessibleName('Subscribe to Starter: US$11 a month');
    expect(confirm('managed')).toHaveAccessibleName('Subscribe to Managed: US$97 a month');
    await act(async () => {
      await new Promise((r) => setTimeout(r, 0));
    });
    expect(startCheckout).not.toHaveBeenCalled();
    expect(submit).not.toHaveBeenCalled();
  });

  it('checkout starts from Subscribe, for the offered plan, after the profile saves', async () => {
    await paywall();
    fireEvent.click(confirm());
    await waitFor(() => expect(startCheckout).toHaveBeenCalledTimes(1));
    expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'starter' });
    expect(submit).toHaveBeenCalledWith(expect.objectContaining({ plan: 'starter' }));
    expect(submit.mock.invocationCallOrder[0]).toBeLessThan(
      startCheckout.mock.invocationCallOrder[0]!
    );
  });

  it('Managed checks out Managed, whatever the draft or the link chose', async () => {
    fetchDraft.mockResolvedValue({
      step: 2,
      fields: { target_job_title: 'Registered nurse', country: 'KE', plan: 'starter' },
      messages: [],
    });
    await paywall();
    fireEvent.click(confirm('managed'));
    await waitFor(() => expect(startCheckout).toHaveBeenCalledWith({ plan_id: 'managed' }));
    expect(submit).toHaveBeenCalledWith(expect.objectContaining({ plan: 'managed' }));
  });

  it('a failed profile save is shown and checkout is not opened', async () => {
    submit.mockRejectedValue(new Error('HTTP 503'));
    await paywall();
    fireEvent.click(confirm());
    expect(await screen.findByRole('alert')).toHaveTextContent(
      "We couldn't save your profile (HTTP 503)."
    );
    expect(startCheckout).not.toHaveBeenCalled();
    expect(confirm()).not.toBeDisabled();
  });

  it('a failed checkout is shown with a not-charged note and can be retried', async () => {
    startCheckout.mockRejectedValueOnce(new Error('gateway timeout'));
    await paywall();
    fireEvent.click(confirm());
    expect(await screen.findByRole('alert')).toHaveTextContent(
      "We couldn't start checkout (gateway timeout). Check your phone or your dashboard before trying again."
    );
    fireEvent.click(confirm());
    await waitFor(() => expect(startCheckout).toHaveBeenCalledTimes(2));
  });

  it('a payment already under way is never called not charged', async () => {
    startCheckout.mockRejectedValueOnce(new Error('409 payment_in_progress'));
    await paywall();
    fireEvent.click(confirm());
    const alert = await screen.findByRole('alert');
    expect(alert).toHaveTextContent(/approve or decline it there/);
    expect(alert).not.toHaveTextContent(/not been charged/);
  });

  it('a failed draft autosave does not block payment', async () => {
    saveDraft.mockRejectedValue(new Error('draft down'));
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => undefined);
    await paywall();
    fireEvent.click(confirm());
    await waitFor(() => expect(startCheckout).toHaveBeenCalledTimes(1));
    expect(warn).toHaveBeenCalled();
    warn.mockRestore();
  });

  it('a failed load is shown instead of spinning forever', async () => {
    fetchDraft.mockRejectedValue(new Error('HTTP 500'));
    render(<Onboarding />);
    expect(await screen.findByRole('alert')).toHaveTextContent(
      "We couldn't load your saved answers (HTTP 500)."
    );
  });
});
