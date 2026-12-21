// The one-time WhatsApp step after a payment: the user joins or skips, and the
// choice is remembered per user so the step never shows again.

export type WhatsAppDecision = 'joined' | 'skipped';

const PREFIX = 'stawi.whatsapp.decided';
const keyFor = (user: string) => `${PREFIX}:${user}`;

export const POST_PAYMENT_STEP = '/welcome/whatsapp/';

export function decisionFor(user: string): WhatsAppDecision | null {
  try {
    const raw = localStorage.getItem(keyFor(user));
    return raw === 'joined' || raw === 'skipped' ? raw : null;
  } catch {
    return null;
  }
}

export function recordDecision(user: string, decision: WhatsAppDecision): void {
  try {
    localStorage.setItem(keyFor(user), decision);
  } catch {
    // Storage blocked: the step may show again, never worse.
  }
}

/** Where to go after paying: the one-time step, or straight on when decided. */
export function afterPaymentPath(user: string | null): string {
  if (!user || decisionFor(user)) return '/dashboard/';
  return POST_PAYMENT_STEP;
}
