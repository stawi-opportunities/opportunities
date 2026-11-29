import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { InvoiceHistory } from '../InvoiceHistory';

describe('InvoiceHistory', () => {
  it('shows whole amounts without decimals in their currency', () => {
    render(
      <InvoiceHistory
        invoices={[
          { id: 'a', date: '2026-11-29', amount: 37000, currency: 'UGX', status: 'paid' },
          { id: 'b', date: '2026-11-28', amount: 2.5, currency: 'USD', status: 'paid' },
        ]}
        t={(k, fallback) => fallback ?? k}
      />
    );
    expect(screen.getAllByText('UGX 37,000').length).toBeGreaterThan(0);
    expect(screen.queryByText(/37000\.00/)).toBeNull();
    expect(screen.getAllByText('$2.50').length).toBeGreaterThan(0);
  });
});
