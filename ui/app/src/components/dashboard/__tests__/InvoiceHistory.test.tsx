import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { InvoiceHistory } from '../InvoiceHistory';

describe('InvoiceHistory', () => {
  it('shows each receipt in its own currency, whole amounts without decimals', () => {
    render(
      <InvoiceHistory
        invoices={[
          { id: 'a', date: '2026-12-01T10:00:00Z', amount: 1300, currency: 'KES', status: 'paid' },
          { id: 'b', date: '2026-11-01T10:00:00Z', amount: 10, currency: 'USD', status: 'paid' },
          {
            id: 'c',
            date: '2026-10-01T10:00:00Z',
            amount: 37000,
            currency: 'UGX',
            status: 'failed',
          },
          {
            id: 'd',
            date: '2026-09-01T10:00:00Z',
            amount: 2.5,
            currency: 'USD',
            status: 'pending',
          },
        ]}
        t={(k) => k}
      />
    );
    // Desktop table and mobile cards both render in the DOM.
    expect(screen.getAllByText('KES 1,300')).toHaveLength(2);
    expect(screen.getAllByText('US$10')).toHaveLength(2);
    expect(screen.getAllByText('UGX 37,000')).toHaveLength(2);
    expect(screen.getAllByText('US$2.50')).toHaveLength(2);
  });
});
