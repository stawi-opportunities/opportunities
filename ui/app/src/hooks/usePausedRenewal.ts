import { useState } from 'react';
import { renewPausedPlan } from '@/api/billing';
import type { StringKey } from '@/i18n/strings';
import { stashPendingPrompt } from '@/utils/checkout';

export type PausedRenewalState =
  | { kind: 'idle' }
  | { kind: 'starting' }
  /** The plan is back (or being confirmed); the subscription is refetched. */
  | { kind: 'done'; message: StringKey }
  /** Nothing was charged: say why (a waiting phone request, not ready yet, plan ended, an error). */
  | { kind: 'error'; message: StringKey };

/** Maps a POST /billing/renew refusal to what the payer reads. */
export function renewErrorMessage(err: unknown): StringKey {
  const msg = err instanceof Error ? err.message : String(err);
  if (/payment_in_progress/i.test(msg)) return 'dash.renewInProgress';
  if (/no_outstanding_invoice/i.test(msg)) return 'dash.renewNotReady';
  if (/plan_ended/i.test(msg)) return 'dash.renewEnded';
  return 'dash.renewFailed';
}

/**
 * Renews a paused monthly plan: POST /billing/renew, then the pay page of
 * the outstanding renewal (its prompt id is stashed so the dashboard
 * confirms the payment on return, like a checkout). When billing already
 * has the payment the plan is back at once and `onChanged` refetches the
 * subscription.
 */
export function usePausedRenewal(onChanged?: () => void): {
  state: PausedRenewalState;
  renew: () => Promise<void>;
} {
  const [state, setState] = useState<PausedRenewalState>({ kind: 'idle' });

  const renew = async () => {
    setState({ kind: 'starting' });
    try {
      const res = await renewPausedPlan();
      const payURL = (res.redirect_url || '').trim();
      if (res.status === 'redirect' && payURL) {
        stashPendingPrompt(res.prompt_id);
        window.location.assign(payURL);
        return;
      }
      setState({
        kind: 'done',
        message: res.status === 'active' ? 'dash.renewDone' : 'dash.renewConfirming',
      });
      onChanged?.();
    } catch (e) {
      const message = renewErrorMessage(e);
      setState({ kind: 'error', message });
      // Nothing to renew any more (renewed elsewhere, or ended): show the truth.
      if (message === 'dash.renewEnded' || /not_paused/i.test(String(e))) onChanged?.();
    }
  };

  return { state, renew };
}
