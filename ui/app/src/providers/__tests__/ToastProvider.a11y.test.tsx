import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen } from '@testing-library/react';
import { ToastProvider } from '../ToastProvider';
import { useToastStore } from '@/stores/toastStore';

beforeEach(() => {
  vi.useFakeTimers();
  useToastStore.setState({ toasts: [] });
});
afterEach(() => {
  vi.useRealTimers();
});

function push(withAction = true) {
  const onAction = vi.fn();
  act(() => {
    useToastStore
      .getState()
      .push(
        'Hidden from your shortlist and emails.',
        'success',
        withAction ? { action: { label: 'Undo', onAction } } : {}
      );
  });
  return onAction;
}

describe('toast accessibility', () => {
  it('keeps a polite live region in the page before any toast is shown', () => {
    render(<ToastProvider>x</ToastProvider>);
    const region = screen.getByRole('status');
    expect(region).toHaveAttribute('aria-live', 'polite');
    expect(region).toBeEmptyDOMElement();
    push();
    expect(region).toHaveTextContent('Hidden from your shortlist and emails.');
    // The toast itself has no role: announced once, by the region.
    expect(screen.getByTestId('toast')).not.toHaveAttribute('role');
  });

  it('an error toast is a single alert outside the polite region', () => {
    render(<ToastProvider>x</ToastProvider>);
    expect(screen.queryByRole('alert')).toBeNull();
    act(() => {
      useToastStore.getState().push('Could not save your feedback. Try again.', 'error');
    });
    const alerts = screen.getAllByRole('alert');
    expect(alerts).toHaveLength(1);
    expect(alerts[0]).toHaveTextContent('Could not save your feedback.');
    expect(screen.getByRole('status')).toBeEmptyDOMElement();
  });

  it('pauses while hovered and while focus is inside, then resumes where it left off', () => {
    render(<ToastProvider>x</ToastProvider>);
    push();
    const toast = screen.getByTestId('toast');
    act(() => vi.advanceTimersByTime(7_000));
    fireEvent.mouseEnter(toast);
    act(() => vi.advanceTimersByTime(60_000));
    expect(screen.getByTestId('toast')).toBeInTheDocument();
    fireEvent.mouseLeave(toast);

    // Keyboard: the Undo button is a real, focusable button; focus pauses.
    const undo = screen.getByRole('button', { name: 'Undo' });
    act(() => undo.focus());
    act(() => vi.advanceTimersByTime(60_000));
    expect(screen.getByTestId('toast')).toHaveAttribute('data-paused', 'true');
    act(() => undo.blur());
    act(() => vi.advanceTimersByTime(900));
    expect(screen.getByTestId('toast')).toBeInTheDocument();
    act(() => vi.advanceTimersByTime(400));
    expect(screen.queryByTestId('toast')).toBeNull();
  });

  it('Undo runs its action from the keyboard and closes the toast; Escape closes it', () => {
    render(<ToastProvider>x</ToastProvider>);
    const onAction = push();
    const undo = screen.getByRole('button', { name: 'Undo' });
    act(() => undo.focus());
    fireEvent.click(undo);
    expect(onAction).toHaveBeenCalledTimes(1);
    expect(screen.queryByTestId('toast')).toBeNull();

    push(false);
    fireEvent.keyDown(screen.getByTestId('toast'), { key: 'Escape' });
    expect(screen.queryByTestId('toast')).toBeNull();
  });
});
