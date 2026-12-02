import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from 'react';
import { createPortal } from 'react-dom';
import { useToastStore, type Toast } from '@/stores/toastStore';

// Only the first ToastProvider to commit a layout effect renders the
// visible container. Remaining providers on the same page are
// transparent pass-throughs. This prevents duplicate toast stacks
// when multiple React islands share a page (each wrapped in
// AppProviders) while keeping the zustand store accessible from
// every island via useToast().
let _containerOwner: symbol | null = null;

const VARIANT_CLASSES: Record<Toast['variant'], string> = {
  success: 'border-brand/30 bg-success-soft text-success-ink',
  error: 'border-danger/30   bg-danger-soft   text-danger-ink',
  warning: 'border-warning/30 bg-warning-soft text-warning-ink',
  info: 'border-info/30  bg-info-soft  text-info-ink',
};

const ICON: Record<Toast['variant'], string> = {
  success: '✓',
  error: '✕',
  warning: '⚠',
  info: 'ℹ',
};

const AUTO_DISMISS_MS = 4_000;
// A toast with an action (Undo) stays long enough to reach it.
const ACTION_DISMISS_MS = 8_000;

function ToastItem({ toast, onDismiss }: { toast: Toast; onDismiss: (id: string) => void }) {
  const [exiting, setExiting] = useState(false);
  const duration = toast.durationMs ?? (toast.action ? ACTION_DISMISS_MS : AUTO_DISMISS_MS);
  // The countdown pauses while the pointer is over the toast or focus is
  // inside it, so an Undo being reached for never disappears under the
  // pointer or the keyboard (WCAG 2.2.1 timing adjustable).
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const paused = hovered || focused;
  const remaining = useRef(duration);
  const startedAt = useRef(0);

  useEffect(() => {
    if (paused) return;
    startedAt.current = Date.now();
    const timer = setTimeout(() => {
      setExiting(true);
      setTimeout(() => onDismiss(toast.id), 200);
    }, remaining.current);
    return () => {
      clearTimeout(timer);
      remaining.current = Math.max(0, remaining.current - (Date.now() - startedAt.current));
    };
  }, [toast.id, onDismiss, paused]);

  return (
    <div
      data-testid="toast"
      data-paused={paused || undefined}
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      onFocus={() => setFocused(true)}
      onBlur={(e) => {
        if (!e.currentTarget.contains(e.relatedTarget as Node | null)) setFocused(false);
      }}
      onKeyDown={(e) => {
        if (e.key === 'Escape') onDismiss(toast.id);
      }}
      className={`flex items-start gap-3 rounded-lg border p-4 shadow-md transition-all duration-200 ${
        exiting ? 'translate-x-full opacity-0' : 'translate-x-0 opacity-100'
      } ${VARIANT_CLASSES[toast.variant]}`}
    >
      <span className="mt-0.5 shrink-0 text-sm font-bold" aria-hidden="true">
        {ICON[toast.variant]}
      </span>
      <p className="flex-1 text-sm">{toast.message}</p>
      {toast.action && (
        <button
          type="button"
          onClick={() => {
            toast.action?.onAction();
            onDismiss(toast.id);
          }}
          className="-my-1 min-h-[36px] shrink-0 rounded-full px-3 text-sm font-semibold underline underline-offset-[3px] hover:decoration-2 focus:outline-none focus:ring-2 focus:ring-current"
        >
          {toast.action.label}
        </button>
      )}
      <button
        type="button"
        onClick={() => onDismiss(toast.id)}
        aria-label="Dismiss notification"
        className="shrink-0 rounded p-0.5 opacity-60 hover:opacity-100 focus:outline-none focus:ring-2 focus:ring-current"
      >
        <svg
          className="h-4 w-4"
          fill="none"
          stroke="currentColor"
          viewBox="0 0 24 24"
          aria-hidden="true"
        >
          <path
            strokeLinecap="round"
            strokeLinejoin="round"
            strokeWidth="2"
            d="M6 18L18 6M6 6l12 12"
          />
        </svg>
      </button>
    </div>
  );
}

/**
 * Ordinary toasts go in a polite live region (role=status) that is always
 * in the page, empty when there is nothing to say: a region must exist
 * before content is added for screen readers to announce it. An error toast
 * is its own role=alert element outside that region (an alert is announced
 * when it is inserted), so each toast is announced exactly once.
 */
function ToastStack() {
  const toasts = useToastStore((s) => s.toasts);
  const dismiss = useToastStore((s) => s.dismiss);
  const errors = toasts.filter((t) => t.variant === 'error');
  const others = toasts.filter((t) => t.variant !== 'error');

  return (
    <section
      aria-label="Notifications"
      className="pointer-events-none fixed bottom-[calc(5rem+env(safe-area-inset-bottom))] left-4 right-4 z-[9999] flex flex-col gap-2 sm:bottom-4 sm:left-auto sm:w-full sm:max-w-sm"
    >
      {errors.map((t) => (
        <div key={t.id} role="alert" className="pointer-events-auto">
          <ToastItem toast={t} onDismiss={dismiss} />
        </div>
      ))}
      <div role="status" aria-live="polite" className="flex flex-col gap-2 empty:hidden">
        {others.map((t) => (
          <div key={t.id} className="pointer-events-auto">
            <ToastItem toast={t} onDismiss={dismiss} />
          </div>
        ))}
      </div>
    </section>
  );
}

export function ToastProvider({ children }: { children: ReactNode }) {
  const myToken = useRef(Symbol());
  const [isOwner, setIsOwner] = useState(false);

  useLayoutEffect(() => {
    if (_containerOwner === null) {
      _containerOwner = myToken.current;
      setIsOwner(true);
    }
    return () => {
      if (_containerOwner === myToken.current) {
        _containerOwner = null;
      }
    };
  }, []);

  return (
    <>
      {children}
      {isOwner && typeof document !== 'undefined'
        ? createPortal(<ToastStack />, document.body)
        : null}
    </>
  );
}
