// The Stawi CV WhatsApp group: updates and quick help for signed-in users.
// One link in ui/data/brand.json (whatsappGroupUrl); empty hides all of it.
// Never rendered for signed-out visitors, and never on server-rendered pages.
import { useEffect, useState } from 'react';
import { BRAND } from '@design/brand';
import { useAuth } from '@/providers/AuthProvider';
import { authRuntime } from '@/auth/runtime';
import { trackWhatsAppJoin, type WhatsAppPlacement } from '@/analytics/posthog';

/** The invite link, only when it is a real WhatsApp https link. */
export function whatsappGroupUrl(raw: string = BRAND.whatsappGroupUrl): string {
  try {
    const u = new URL((raw ?? '').trim());
    return u.protocol === 'https:' && /(^|\.)whatsapp\.com$/.test(u.hostname) ? u.href : '';
  } catch {
    return '';
  }
}

export const DISMISS_DAYS = 30;
const DAY = 24 * 60 * 60 * 1000;
const dismissKey = (user: string) => `stawi.whatsapp.dismissed:${user}`;

/** True while a dismissal for this user is under 30 days old. */
export function isDismissed(user: string, now = Date.now()): boolean {
  try {
    const at = Number(localStorage.getItem(dismissKey(user)));
    return Number.isFinite(at) && at > 0 && now - at < DISMISS_DAYS * DAY;
  } catch {
    return false;
  }
}

export function dismiss(user: string, now = Date.now()): void {
  try {
    localStorage.setItem(dismissKey(user), String(now));
  } catch {
    /* storage blocked: it simply shows again next visit */
  }
}

/** The signed-in user's id (token sub), or null while unknown / signed out. */
function useUserId(): string | null {
  const { hasSession } = useAuth();
  const [id, setId] = useState<string | null>(null);
  useEffect(() => {
    if (!hasSession) {
      setId(null);
      return;
    }
    let live = true;
    authRuntime()
      .getClaims()
      .then(
        (c) => live && setId(String(c.sub ?? '') || 'me'),
        () => live && setId('me')
      );
    return () => {
      live = false;
    };
  }, [hasSession]);
  return id;
}

function WhatsAppGlyph({ className = 'h-5 w-5' }: { className?: string }) {
  return (
    <svg
      viewBox="0 0 24 24"
      aria-hidden="true"
      focusable="false"
      className={className}
      fill="currentColor"
    >
      <path d="M12 2a10 10 0 0 0-8.6 15.1L2 22l5-1.3A10 10 0 1 0 12 2Zm0 18.2a8.2 8.2 0 0 1-4.2-1.2l-.3-.2-3 .8.8-2.9-.2-.3A8.2 8.2 0 1 1 12 20.2Zm4.5-6.1c-.2-.1-1.5-.7-1.7-.8-.2-.1-.4-.1-.6.1l-.8 1c-.1.2-.3.2-.5.1a6.7 6.7 0 0 1-3.3-2.9c-.2-.4.3-.4.8-1.3.1-.2 0-.3 0-.4l-.8-1.8c-.2-.5-.4-.4-.6-.4h-.5a1 1 0 0 0-.7.3 3 3 0 0 0-.9 2.2 5.2 5.2 0 0 0 1.1 2.7 11.8 11.8 0 0 0 4.5 4c1.7.7 2.3.8 3.2.6a2.7 2.7 0 0 0 1.8-1.2 2.2 2.2 0 0 0 .1-1.3c0-.1-.2-.2-.4-.3Z" />
    </svg>
  );
}

/** Green "Join on WhatsApp" link button with a text label. */
export function WhatsAppButton({
  placement,
  label = 'Join on WhatsApp',
  className = '',
}: {
  placement: WhatsAppPlacement;
  label?: string;
  className?: string;
}) {
  const href = whatsappGroupUrl();
  if (!href) return null;
  return (
    <a
      href={href}
      target="_blank"
      rel="noopener noreferrer"
      className={`btn-primary inline-flex items-center gap-2 ${className}`}
      onClick={() => trackWhatsAppJoin(placement)}
      data-testid={`whatsapp-${placement}`}
    >
      <WhatsAppGlyph />
      {label}
    </a>
  );
}

/** Dashboard card under the matches: dismissible, hidden for 30 days per user. */
export function WhatsAppCard() {
  const userId = useUserId();
  const [hidden, setHidden] = useState(true);
  useEffect(() => {
    setHidden(!userId || isDismissed(userId));
  }, [userId]);
  if (!whatsappGroupUrl() || !userId || hidden) return null;
  return (
    <section
      className="mt-8 flex flex-col gap-4 rounded-leaf bg-brand-soft p-5 sm:flex-row sm:items-center sm:justify-between"
      aria-labelledby="whatsapp-card-h"
      data-testid="whatsapp-card"
    >
      <div className="min-w-0">
        <h2 id="whatsapp-card-h" className="text-lg font-bold text-brand-ink">
          Join our WhatsApp group
        </h2>
        <p className="mt-1 text-sm text-main">Get new-job updates and quick help.</p>
      </div>
      <div className="flex shrink-0 flex-wrap items-center gap-2">
        <WhatsAppButton placement="dashboard_card" />
        <button
          type="button"
          className="btn-ghost btn-sm"
          onClick={() => {
            dismiss(userId);
            setHidden(true);
          }}
        >
          Not now
        </button>
      </div>
    </section>
  );
}

/** One line and the button, signed-in only (onboarding's optional next step). */
export function WhatsAppInvite({
  placement,
  text,
}: {
  placement: WhatsAppPlacement;
  text: string;
}) {
  const { hasSession } = useAuth();
  if (!hasSession || !whatsappGroupUrl()) return null;
  return (
    <div
      className="flex flex-col items-center gap-3 text-center"
      data-testid={`whatsapp-invite-${placement}`}
    >
      <p className="text-sm text-secondary">{text}</p>
      <WhatsAppButton placement={placement} />
    </div>
  );
}
