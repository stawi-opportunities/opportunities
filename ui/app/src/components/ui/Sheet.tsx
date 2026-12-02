import { useEffect, useId, useRef, type ReactNode } from 'react';
import clsx from 'clsx';
import { useFocusTrap } from '@/hooks/useFocusTrap';

interface SheetProps {
  open: boolean;
  onClose: () => void;
  title: string;
  children: ReactNode;
  /** Sticky footer (e.g. "Show 120 jobs"). */
  footer?: ReactNode;
  /** Phone: always a bottom sheet. From md: a panel on this side. */
  side?: 'right' | 'bottom';
  className?: string;
}

/**
 * Modal sheet: slides up from the bottom on phones, a side panel from md.
 * Focus is trapped and returned on close, Escape and the scrim close it,
 * and the page behind does not scroll.
 */
export function Sheet({
  open,
  onClose,
  title,
  children,
  footer,
  side = 'right',
  className,
}: SheetProps) {
  const panelRef = useRef<HTMLDivElement | null>(null);
  const titleId = useId();
  useFocusTrap(panelRef, open, onClose);

  useEffect(() => {
    if (!open) return;
    const prev = document.body.style.overflow;
    document.body.style.overflow = 'hidden';
    return () => {
      document.body.style.overflow = prev;
    };
  }, [open]);

  if (!open) return null;

  return (
    <div className="fixed inset-0 z-50" role="presentation">
      <div
        className="absolute inset-0 bg-black/40 animate-fade-in"
        aria-hidden="true"
        onClick={onClose}
      />
      <div
        ref={panelRef}
        role="dialog"
        aria-modal="true"
        aria-labelledby={titleId}
        className={clsx(
          'absolute inset-x-0 bottom-0 flex max-h-[88vh] flex-col rounded-t-2xl bg-surface shadow-lift animate-slide-up',
          side === 'right' &&
            'md:inset-y-0 md:left-auto md:right-0 md:max-h-none md:w-[26rem] md:rounded-l-2xl md:rounded-tr-none',
          side === 'bottom' && 'md:mx-auto md:max-w-2xl',
          className
        )}
      >
        <div className="flex shrink-0 items-center justify-between gap-4 border-b border-muted px-5 py-3">
          <h2 id={titleId} className="text-lg font-bold">
            {title}
          </h2>
          <button type="button" onClick={onClose} className="nav-icon -mr-2" aria-label="Close">
            <svg
              className="h-5 w-5"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="2"
              strokeLinecap="round"
              aria-hidden="true"
            >
              <path d="M6 6l12 12M18 6 6 18" />
            </svg>
          </button>
        </div>
        <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">{children}</div>
        {footer && (
          <div className="shrink-0 border-t border-muted px-5 py-3 pb-[calc(0.75rem+env(safe-area-inset-bottom))]">
            {footer}
          </div>
        )}
      </div>
    </div>
  );
}
