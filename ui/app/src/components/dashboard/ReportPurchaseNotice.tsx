import { useEffect, useState } from 'react';
import { pollCheckoutStatus } from '@/api/billing';

const FAST_MS = 2_000;
const FAST_WINDOW_MS = 60_000;
const SLOW_MS = 15_000;
const GIVE_UP_MS = 10 * 60_000;

/**
 * The purchase id of a CV report the visitor has just paid for, read from the
 * address the checkout returned to (/dashboard/?session=…&status=completed
 * #cv?ats_report=<id>), else null. The session is billing's reference; the
 * status endpoint knows the purchase id.
 */
export function reportPurchaseRef(
  search = window.location.search,
  hash = window.location.hash
): string | null {
  const params = new URLSearchParams(search);
  if ((params.get('status') ?? '').toLowerCase() !== 'completed') return null;
  return new URLSearchParams(hash.split('?')[1] ?? '').get('ats_report') || null;
}

const TEXT = {
  confirming: 'We are confirming your payment. This usually takes less than a minute.',
  paid: 'We received your payment. Your CV report is on its way to your email. It usually arrives within a few minutes.',
  slow: 'Your payment is still being confirmed. You do not need to pay again. We will email your CV report as soon as it is confirmed.',
  failed: 'Your payment did not go through. You can order your CV report again below.',
} as const;

/** After buying a CV report: how the payment went and what comes next. Never about plans. */
export function ReportPurchaseNotice() {
  const [ref] = useState(() => reportPurchaseRef());
  const [state, setState] = useState<keyof typeof TEXT>('confirming');

  useEffect(() => {
    if (!ref) return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const start = Date.now();
    const tick = async () => {
      try {
        const { status } = await pollCheckoutStatus(ref);
        if (cancelled) return;
        if (status === 'paid' || status === 'failed') {
          setState(status);
          // A reload is an ordinary visit to the CV page.
          window.history.replaceState(window.history.state, '', `${window.location.pathname}#cv`);
          return;
        }
      } catch {
        if (cancelled) return;
      }
      const waited = Date.now() - start;
      if (waited >= FAST_WINDOW_MS) setState('slow');
      if (waited < GIVE_UP_MS) {
        timer = setTimeout(() => void tick(), waited < FAST_WINDOW_MS ? FAST_MS : SLOW_MS);
      }
    };
    void tick();
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [ref]);

  if (!ref) return null;
  return (
    <p
      className={`${state === 'failed' ? 'callout-warn' : 'callout'} mt-4`}
      role="status"
      data-testid="report-purchase"
      data-state={state}
    >
      {TEXT[state]}
    </p>
  );
}
