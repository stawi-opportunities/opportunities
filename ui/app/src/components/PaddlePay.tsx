import { useEffect, useRef, useState } from 'react';
import { getConfig } from '@/utils/config';
import {
  cancelTarget,
  loadPaddle,
  paddleEnvironment,
  successTarget,
  transactionIdFrom,
  type PaddleCheckoutSettings,
  type PaddleEvent,
  type PaddleEventData,
  type PaddleGlobal,
} from '@/utils/paddleCheckout';

/**
 * /pay/ — the Paddle payment link page. Paddle sends the payer here with
 * ?_ptxn=txn_…; Paddle.js opens the card checkout overlay for it. After
 * payment the payer goes on to the checkout session page, which shows the
 * outcome once Paddle's webhook has confirmed it.
 */

type Phase = 'loading' | 'open' | 'closed' | 'paid' | 'unavailable' | 'missing' | 'error';

const SETTINGS: PaddleCheckoutSettings = {
  displayMode: 'overlay',
  variant: 'one-page',
  allowLogout: false,
  theme: 'light',
  locale: 'en',
};

/** Let Paddle's own success screen show before leaving. */
const LEAVE_AFTER_MS = 1500;

export default function PaddlePay() {
  const [phase, setPhase] = useState<Phase>('loading');
  const [backHref, setBackHref] = useState('/dashboard/#billing');
  const paddleRef = useRef<PaddleGlobal | null>(null);
  const started = useRef(false);
  const transactionId =
    typeof window !== 'undefined' ? transactionIdFrom(window.location.search) : '';

  useEffect(() => {
    if (started.current) return;
    started.current = true;
    if (!transactionId) {
      setPhase('missing');
      return;
    }
    const { paddleClientToken, paddleEnvironment: env } = getConfig();
    if (!paddleClientToken) {
      setPhase('unavailable');
      return;
    }
    const origin = window.location.origin;
    let lastData: PaddleEventData | undefined;
    const onEvent = (event: PaddleEvent) => {
      if (event.data) lastData = event.data;
      switch (event.name) {
        case 'checkout.loaded':
          setPhase('open');
          setBackHref(cancelTarget(lastData, origin));
          break;
        case 'checkout.completed':
          setPhase('paid');
          window.setTimeout(
            () => window.location.assign(successTarget(lastData, origin)),
            LEAVE_AFTER_MS
          );
          break;
        case 'checkout.closed':
          setPhase((p) => (p === 'paid' ? p : 'closed'));
          setBackHref(cancelTarget(lastData, origin));
          break;
        case 'checkout.error':
          setPhase('error');
          break;
        default:
      }
    };
    loadPaddle()
      .then((paddle) => {
        paddleRef.current = paddle;
        paddle.Environment.set(paddleEnvironment(env));
        // With ?_ptxn= in the URL, Initialize opens the checkout itself.
        paddle.Initialize({
          token: paddleClientToken,
          eventCallback: onEvent,
          checkout: { settings: SETTINGS },
        });
      })
      .catch(() => setPhase('error'));
  }, [transactionId]);

  const reopen = () => {
    if (!paddleRef.current || !transactionId) return;
    setPhase('loading');
    paddleRef.current.Checkout.open({ transactionId, settings: SETTINGS });
  };

  return (
    <div className="flex min-h-[60vh] items-center justify-center px-4 py-12">
      <div className="well w-full max-w-md text-center" aria-live="polite">
        {phase === 'loading' || phase === 'open' ? (
          <>
            <h1 className="text-2xl">Secure card payment</h1>
            <p className="mt-2 text-secondary">
              {phase === 'loading'
                ? 'Opening the card checkout…'
                : 'Complete your payment in the secure Paddle checkout.'}
            </p>
          </>
        ) : null}
        {phase === 'paid' ? (
          <>
            <h1 className="text-2xl">Thank you</h1>
            <p className="mt-2 text-secondary">
              We are confirming your payment. You will be taken back in a moment.
            </p>
          </>
        ) : null}
        {phase === 'closed' ? (
          <>
            <h1 className="text-2xl">Payment not finished</h1>
            <p className="mt-2 text-secondary">
              You closed the checkout before paying. Nothing was charged.
            </p>
            <div className="mt-6 flex flex-col gap-3 sm:flex-row sm:justify-center">
              <button type="button" className="btn-primary min-h-11" onClick={reopen}>
                Pay with card
              </button>
              <a href={backHref} className="btn-secondary min-h-11">
                Go back
              </a>
            </div>
          </>
        ) : null}
        {phase === 'unavailable' || phase === 'error' ? (
          <>
            <h1 className="text-2xl">Card payments are unavailable right now</h1>
            <p className="mt-2 text-secondary">
              Nothing was charged. Please try again in a few minutes.
            </p>
            <div className="mt-6 flex flex-col gap-3 sm:flex-row sm:justify-center">
              {phase === 'error' ? (
                <button
                  type="button"
                  className="btn-primary min-h-11"
                  onClick={() => window.location.reload()}
                >
                  Try again
                </button>
              ) : null}
              <a href={backHref} className="btn-secondary min-h-11">
                Go back
              </a>
            </div>
          </>
        ) : null}
        {phase === 'missing' ? (
          <>
            <h1 className="text-2xl">No payment to open</h1>
            <p className="mt-2 text-secondary">
              This link does not name a payment. Start again from your dashboard.
            </p>
            <div className="mt-6">
              <a href="/dashboard/#billing" className="btn-primary min-h-11">
                Go to dashboard
              </a>
            </div>
          </>
        ) : null}
        <p className="mt-6 text-xs text-secondary">
          Payments are processed by Paddle, our reseller and Merchant of Record, which also handles
          receipts and refunds.
        </p>
      </div>
    </div>
  );
}
