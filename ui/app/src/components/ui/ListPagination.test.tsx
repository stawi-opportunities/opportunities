import { describe, it, expect, vi } from 'vitest';
import { render, screen, fireEvent } from '@testing-library/react';
import { ListPagination } from './ListPagination';

describe('ListPagination (keyset cursors)', () => {
  it('renders crawlable Previous/Next links and the page count', () => {
    render(
      <ListPagination
        page={2}
        totalPages={9}
        prevHref="/jobs/"
        nextHref="/jobs/?cursor=c3&page=3"
        onPrev={vi.fn()}
        onNext={vi.fn()}
      />
    );
    expect(screen.getByRole('link', { name: 'Previous page' })).toHaveAttribute('href', '/jobs/');
    expect(screen.getByRole('link', { name: 'Next page' })).toHaveAttribute(
      'href',
      '/jobs/?cursor=c3&page=3'
    );
    expect(screen.getByTestId('page-of')).toHaveTextContent('Page 2 of 9');
  });

  it('handles plain clicks in place and leaves modified clicks to the browser', () => {
    const onNext = vi.fn();
    const onPrev = vi.fn();
    render(
      <ListPagination
        page={2}
        totalPages={3}
        prevHref="/a"
        nextHref="/b"
        onPrev={onPrev}
        onNext={onNext}
      />
    );
    fireEvent.click(screen.getByRole('link', { name: 'Next page' }));
    expect(onNext).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByRole('link', { name: 'Previous page' }), { ctrlKey: true });
    expect(onPrev).not.toHaveBeenCalled();
  });

  it('has no Previous on page 1, no Next on the last page, nothing for a single page', () => {
    const a = render(
      <ListPagination page={1} totalPages={3} nextHref="/b" onPrev={vi.fn()} onNext={vi.fn()} />
    );
    expect(a.queryByRole('link', { name: 'Previous page' })).toBeNull();
    a.unmount();
    const b = render(
      <ListPagination page={3} totalPages={3} prevHref="/a" onPrev={vi.fn()} onNext={vi.fn()} />
    );
    expect(b.queryByRole('link', { name: 'Next page' })).toBeNull();
    b.unmount();
    const c = render(<ListPagination page={1} totalPages={1} onPrev={vi.fn()} onNext={vi.fn()} />);
    expect(c.container).toBeEmptyDOMElement();
  });
});
