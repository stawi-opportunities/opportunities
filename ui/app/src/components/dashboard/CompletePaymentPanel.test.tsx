import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as billing from '@/api/billing';
import * as checkout from '@/utils/checkout';
import { CompletePaymentPanel } from './CompletePaymentPanel';

// Billing and hosted checkout are external services: the boundaries are stubbed.
vi.mock('@/api/billing', () => ({ renewPausedPlan: vi.fn() }));
vi.mock('@/utils/checkout', () => ({
  startCheckoutAndNavigate: vi.fn(),
  stashPendingPrompt: vi.fn(),
}));
const renewPausedPlan = billing.renewPausedPlan as ReturnType<typeof vi.fn>;

describe('CompletePaymentPanel', () => {
  it('offers plans calmly to a free user, with no warning', () => {
    render(<CompletePaymentPanel plan={null} status="none" />);
    expect(screen.getByText("You're on the free plan")).toBeInTheDocument();
    expect(screen.queryByText(/action needed/i)).toBeNull();
    expect(screen.getByRole('link', { name: 'Choose a plan' })).toHaveAttribute(
      'href',
      '/onboarding/?plan=starter'
    );
  });

  it.each(['paused', 'past_due'])(
    'a %s plan is renewed, never sent to a second checkout',
    async (status) => {
      renewPausedPlan.mockRejectedValueOnce(new Error('409 no_outstanding_invoice'));
      render(
        <QueryClientProvider client={new QueryClient()}>
          <CompletePaymentPanel plan="starter" status={status} />
        </QueryClientProvider>
      );
      expect(screen.getByText('Your plan is paused')).toBeInTheDocument();
      expect(screen.queryByText(/^Pay /)).toBeNull();
      fireEvent.click(screen.getByTestId('renew-paused'));
      expect(await screen.findByRole('alert')).toHaveTextContent(
        'Your renewal is not ready to pay yet.'
      );
      expect(renewPausedPlan).toHaveBeenCalled();
      expect(checkout.startCheckoutAndNavigate).not.toHaveBeenCalled();
    }
  );
});
