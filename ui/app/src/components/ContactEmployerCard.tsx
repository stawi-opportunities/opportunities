import { useEffect, useState, type ReactNode } from 'react';
import { revealContact, type Contact, type RevealResult } from '@/api/posts';
import { pingApply } from '@/api/views';
import { startLoginReturningTo } from '@/auth/startLogin';
import { OPEN_FLAG_EVENT } from '@/components/FlagModal';
import { useAuth } from '@/providers/AuthProvider';
import { postCopy as c } from '@/postjob/copy';
import { prettyPhone } from '@/postjob/form';
import { posterLine } from '@/utils/postListing';
import type { OpportunitySnapshot } from '@/types/snapshot';

type Reveal = { kind: 'idle' } | { kind: 'loading' } | RevealResult;

/**
 * "Contact the employer" for a listing someone posted on Stawi. The number
 * is never in the page: a signed-in seeker asks for it (logged and limited
 * per day by the api) and only then sees tel: / WhatsApp buttons. The
 * signed-out markup matches functions/_lib/job-page.ts contactCardHtml, so
 * the server-rendered card does not move when the island takes over.
 */
export function ContactEmployerCard({
  snap,
  expired,
}: {
  snap: OpportunitySnapshot;
  expired: boolean;
}) {
  const { hasSession, ready, login, state } = useAuth();
  const signedIn = hasSession && state !== 'unauthenticated';
  const [reveal, setReveal] = useState<Reveal>({ kind: 'idle' });
  const returnTo = `/jobs/${encodeURIComponent(snap.slug)}/#contact`;

  // Back from sign-in (…/#contact): bring the card into view.
  useEffect(() => {
    if (signedIn && window.location.hash === '#contact') {
      document.getElementById('contact')?.scrollIntoView({ block: 'center' });
    }
  }, [signedIn]);

  async function show() {
    setReveal({ kind: 'loading' });
    const r = await revealContact(snap.slug);
    if (r.kind === 'ok') pingApply(snap.slug);
    setReveal(r);
  }

  const signIn = () => void startLoginReturningTo(login, returnTo);

  let body: ReactNode;
  if (expired || reveal.kind === 'unavailable') {
    body = <p className="mt-3 text-main">{c('contact.gone')}</p>;
  } else if (!signedIn || reveal.kind === 'signin') {
    body = (
      <>
        <p className="mt-3 text-main">{c('contact.signinLead')}</p>
        <a
          href={`/login/?next=${encodeURIComponent(returnTo)}`}
          className="btn-primary btn-block btn-lg mt-4 h-auto whitespace-normal py-3 text-center leading-snug"
          rel="nofollow"
          data-testid="contact-signin"
          onClick={(e) => {
            if (!ready && !hasSession) return;
            e.preventDefault();
            signIn();
          }}
        >
          {c('contact.signin')}
        </a>
      </>
    );
  } else if (reveal.kind === 'ok') {
    body = <Revealed contact={reveal.contact} />;
  } else {
    body = (
      <>
        {reveal.kind === 'limit' && (
          <p className="callout-warn mt-3" role="alert" data-testid="contact-limit">
            {c('contact.limit')}
          </p>
        )}
        {reveal.kind === 'error' && (
          <p className="callout-danger mt-3" role="alert">
            {c('contact.error')}
          </p>
        )}
        {reveal.kind !== 'limit' && (
          <button
            type="button"
            className="btn-primary btn-block btn-lg mt-4"
            onClick={() => void show()}
            disabled={reveal.kind === 'loading'}
            aria-busy={reveal.kind === 'loading' || undefined}
            data-testid="contact-show"
          >
            {reveal.kind === 'loading' ? c('contact.showing') : c('contact.show')}
          </button>
        )}
      </>
    );
  }

  return (
    <section
      id="contact"
      aria-labelledby="contact-heading"
      className="mt-8 scroll-mt-28 rounded-leaf bg-surface-muted p-5 sm:p-6"
      data-testid="contact-card"
    >
      <h2 id="contact-heading" className="text-xl font-bold text-main">
        {c('contact.cardTitle')}
      </h2>
      <p className="mt-1 text-sm text-secondary">{posterLine(snap)}</p>
      <div aria-live="polite">{body}</div>
      <p className="mt-4 text-sm text-secondary">
        {c('contact.safety')}
        <a
          href="#report"
          className="link"
          onClick={(e) => {
            e.preventDefault();
            window.dispatchEvent(new Event(OPEN_FLAG_EVENT));
          }}
        >
          {c('contact.report')}
        </a>
        .
      </p>
    </section>
  );
}

function Revealed({ contact }: { contact: Contact }) {
  const phone = prettyPhone(contact.phone);
  return (
    // ph-no-capture: PostHog neither autocaptures (text, tel:/wa.me href) nor
    // records in session replay anything in here; the number stays private.
    <div className="ph-no-capture mt-3 flex flex-col gap-3" data-testid="contact-revealed">
      <p className="text-2xl font-bold tracking-wide text-main">{phone}</p>
      <div className="flex flex-col gap-2 sm:flex-row">
        {contact.telUrl && (
          <a href={contact.telUrl} className="btn-primary btn-lg flex-1" data-testid="contact-call">
            {c('contact.callBtn', { phone })}
          </a>
        )}
        {contact.whatsappUrl && (
          <a
            href={contact.whatsappUrl}
            className="btn-secondary btn-lg flex-1"
            target="_blank"
            rel="noopener noreferrer"
            data-testid="contact-whatsapp"
          >
            {c('contact.waBtn')}
          </a>
        )}
      </div>
      <p className="text-sm text-secondary">{c('contact.mention')}</p>
    </div>
  );
}
