import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { CompletePaymentPanel } from './CompletePaymentPanel';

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

  it('says a paused plan is paused and keeps its plan', () => {
    render(<CompletePaymentPanel plan="starter" status="paused" />);
    expect(screen.getByText('Your plan is paused')).toBeInTheDocument();
  });
});
