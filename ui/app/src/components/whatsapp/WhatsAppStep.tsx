// The one-time step after a payment: join the Stawi WhatsApp group or skip.
// The decision is stored per user, so the step is never shown again.
import { useEffect, useState } from 'react';
import { authRuntime } from '@/auth/runtime';
import { trackWhatsAppJoin } from '@/analytics/posthog';
import { whatsappGroupUrl } from '@/components/whatsapp/WhatsAppJoin';
import { decisionFor, recordDecision, type WhatsAppDecision } from '@/components/whatsapp/decision';

export default function WhatsAppStep() {
  const [user, setUser] = useState<string | null>(null);
  const [ready, setReady] = useState(false);
  const href = whatsappGroupUrl();

  useEffect(() => {
    let live = true;
    authRuntime()
      .getClaims()
      .then(
        (c) => live && setUser(String(c.sub ?? '') || 'me'),
        () => live && setUser('me')
      )
      .finally(() => live && setReady(true));
    return () => {
      live = false;
    };
  }, []);

  useEffect(() => {
    if (!ready) return;
    // Nothing to offer, or already decided: straight on.
    if (!href || (user && decisionFor(user))) window.location.replace('/dashboard/');
  }, [ready, user, href]);

  if (!ready || !href) {
    return <div className="container-page py-10" aria-busy="true" aria-label="Loading" />;
  }

  const decide = (decision: WhatsAppDecision) => {
    if (user) recordDecision(user, decision);
    window.location.replace('/dashboard/');
  };

  return (
    <div className="container-page py-10 sm:py-14">
      <div className="panel mx-auto max-w-xl text-center">
        <h1 className="text-2xl font-bold text-main">One last step</h1>
        <p className="mt-3 text-sm text-secondary">
          Your payment went through. Join our WhatsApp group for new-job updates and quick help -
          you can skip this and join later from the footer.
        </p>
        <div className="mt-8 flex flex-col items-center justify-center gap-3 sm:flex-row">
          <a
            href={href}
            target="_blank"
            rel="noopener noreferrer"
            className="btn-primary"
            data-testid="whatsapp-step-join"
            onClick={() => {
              trackWhatsAppJoin('post_payment');
              decide('joined');
            }}
          >
            Join the group
          </a>
          <button
            type="button"
            className="btn-ghost"
            data-testid="whatsapp-step-skip"
            onClick={() => decide('skipped')}
          >
            Skip for now
          </button>
        </div>
      </div>
    </div>
  );
}
