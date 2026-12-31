import { useRef, useState } from 'react';
import { useMutation } from '@tanstack/react-query';
import { apiProblem, deleteAccount, exportMyData } from '@/api/profile';
import { Panel } from '@/components/dashboard/Panel';
import { Button } from '@/components/ui/Button';
import type { StringKey } from '@/i18n/strings';
import { BRAND } from '@design/brand';
import { WhatsAppButton, whatsappGroupUrl } from '@/components/whatsapp/WhatsAppJoin';
import { SettingsEmployerDiscovery } from './SettingsEmployerDiscovery';
import { useAuth } from '@/providers/AuthProvider';

/** What a delete removes, in the words the seeker uses. */
const REMOVED = [
  'Your profile, CV and what we read from it',
  'Your job preferences and alert settings',
  'Your job matches, saved jobs and match feedback',
  'Your tracked applications, notes, reminders, generated follow-up/offer drafts, interview details, interview prep briefs and offer details',
  'Your connected mailbox credentials, mailbox access, and application updates detected from email',
  'Your work photos, past work and links',
  'Your name, message and CV on every job you applied to here. The employer only sees "Applicant deleted their account".',
];

/** What a delete keeps. */
const KEPT = [
  'Your sign-in account. You also use it for other apps, so it stays.',
  'Payment records the law asks us to keep, with your name taken off them.',
  'Our internal logs of which jobs we showed you and how your applications moved. They hold an id number, not your name, phone or CV.',
  'Phone numbers and emails from your CV, which the contacts service keeps.',
];

function exportFileName(data: Record<string, unknown>): string {
  const at = typeof data.exported_at === 'string' ? data.exported_at.slice(0, 10) : '';
  const day = /^\d{4}-\d{2}-\d{2}$/.test(at) ? at : new Date().toISOString().slice(0, 10);
  return `stawi-cv-my-data-${day}.json`;
}

function saveFile(name: string, data: unknown) {
  const blob = new Blob([JSON.stringify(data, null, 2)], { type: 'application/json' });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = name;
  a.rel = 'noopener';
  document.body.appendChild(a);
  a.click();
  a.remove();
  // Give the browser a moment to start the download before freeing it.
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}

type DeleteError = { message: string; planLink: boolean };

function deleteErrorOf(err: unknown): DeleteError {
  const p = apiProblem(err);
  if (p.status === 409 && p.title === 'plan_renews') {
    return {
      message:
        p.detail ||
        'Your plan still renews every month. Cancel it first, then delete your account.',
      planLink: true,
    };
  }
  if (p.status === 409 && p.detail) return { message: p.detail, planLink: false };
  if (p.status === 503 && p.detail) return { message: p.detail, planLink: false };
  if (p.status === 401) {
    return { message: 'You are signed out. Sign in again, then try once more.', planLink: false };
  }
  return {
    message: 'We could not delete your account just now. Check your connection and try again.',
    planLink: false,
  };
}

export function SettingsAccount({ t }: { t: (k: StringKey, fallback?: string) => string }) {
  const { logout } = useAuth();
  const [confirming, setConfirming] = useState(false);
  const [savedAs, setSavedAs] = useState('');
  const openDeleteRef = useRef<HTMLButtonElement>(null);
  const confirmRef = useRef<HTMLHeadingElement>(null);

  const exportMutation = useMutation({
    mutationFn: exportMyData,
    onMutate: () => setSavedAs(''),
    onSuccess: (data) => {
      const name = exportFileName(data);
      saveFile(name, data);
      setSavedAs(name);
    },
  });

  const deleteMutation = useMutation({
    mutationFn: deleteAccount,
    onSuccess: async () => {
      // Sign-out leaves for the sign-in service, which sends the browser
      // home. If it does not navigate (or fails), go home anyway.
      const home = () => window.location.assign('/');
      try {
        await logout();
        window.setTimeout(home, 5_000);
      } catch {
        home();
      }
    },
  });

  const deleteError = deleteMutation.isError ? deleteErrorOf(deleteMutation.error) : null;

  function openConfirm() {
    deleteMutation.reset();
    setConfirming(true);
    requestAnimationFrame(() => confirmRef.current?.focus());
  }

  function closeConfirm() {
    setConfirming(false);
    deleteMutation.reset();
    requestAnimationFrame(() => openDeleteRef.current?.focus());
  }

  return (
    <div className="space-y-6">
      <Panel title="Help and support">
        <p className="text-sm text-secondary">
          Questions about your matches, your CV or your plan? We usually answer the same day.
        </p>
        <div className="mt-4 flex flex-wrap items-center gap-3">
          {whatsappGroupUrl() && (
            <WhatsAppButton placement="settings_help" label="Chat with us on WhatsApp" />
          )}
          <a className="btn-secondary" href={`mailto:${BRAND.supportEmail}`}>
            Email {BRAND.supportEmail}
          </a>
        </div>
      </Panel>

      <SettingsEmployerDiscovery />

      <Panel title={t('settings.dataExport', 'Your data')}>
        <p className="text-sm text-secondary">
          Get a copy of everything we keep about you for finding jobs: your profile, preferences, CV
          details, saved jobs, applications, notes, reminders, generated follow-up/offer drafts,
          interview details and prep briefs, offer details, your application timeline, matches and
          work photos, every job you applied to here with the message the employer received, and
          your connected-mailbox metadata and email application updates (never your mailbox password
          or full emails). It downloads as one file you can keep.
        </p>
        <div className="mt-4 flex flex-col gap-3 sm:flex-row sm:items-center">
          <Button
            variant="secondary"
            onClick={() => exportMutation.mutate()}
            loading={exportMutation.isPending}
            className="w-full sm:w-auto"
          >
            Download my data
          </Button>
        </div>
        {savedAs && (
          <p role="status" className="mt-3 text-sm text-main">
            Your file is downloading: <span className="font-semibold break-all">{savedAs}</span>
          </p>
        )}
        {exportMutation.isError && (
          <p role="alert" className="callout-danger mt-3">
            We could not download your data just now. Check your connection and try again.
          </p>
        )}
      </Panel>

      <Panel title={t('settings.deleteAccount', 'Delete account')}>
        {deleteMutation.isSuccess ? (
          <p role="status" className="text-sm font-medium text-main">
            Your account is deleted. Signing you out…
          </p>
        ) : !confirming ? (
          <>
            <p className="text-sm text-secondary">
              Remove your profile, CV, matches, saved jobs, applications and work photos from Stawi
              CV. You can download your data first.
            </p>
            <button
              type="button"
              ref={openDeleteRef}
              onClick={openConfirm}
              className="btn-secondary mt-4 w-full border-danger/40 text-danger-ink hover:border-danger sm:w-auto"
            >
              Delete my account
            </button>
          </>
        ) : (
          <section aria-labelledby="delete-confirm-title" className="space-y-4">
            <h4
              id="delete-confirm-title"
              ref={confirmRef}
              tabIndex={-1}
              className="text-lg font-bold text-danger-ink focus:outline-none"
            >
              Delete your account?
            </h4>
            <div>
              <p className="text-sm font-semibold text-main">We will remove:</p>
              <ul className="mt-2 list-disc space-y-1 pl-5 text-sm text-main">
                {REMOVED.map((line) => (
                  <li key={line}>{line}</li>
                ))}
              </ul>
            </div>
            <div>
              <p className="text-sm font-semibold text-main">We will keep:</p>
              <ul className="mt-2 list-disc space-y-1 pl-5 text-sm text-secondary">
                {KEPT.map((line) => (
                  <li key={line}>{line}</li>
                ))}
              </ul>
            </div>
            <p className="callout-danger">
              This cannot be undone. Any days left on a pass are lost and are not paid back.
            </p>
            {deleteError && (
              <div role="alert" className="callout-danger">
                <p>{deleteError.message}</p>
                {deleteError.planLink && (
                  <a className="link mt-2 inline-flex min-h-[44px] items-center" href="#billing">
                    Go to your plan
                  </a>
                )}
              </div>
            )}
            <div className="flex flex-col-reverse gap-3 sm:flex-row">
              <Button
                variant="secondary"
                onClick={closeConfirm}
                disabled={deleteMutation.isPending}
                className="w-full sm:w-auto"
              >
                Keep my account
              </Button>
              <Button
                variant="danger"
                onClick={() => deleteMutation.mutate()}
                loading={deleteMutation.isPending}
                className="w-full sm:w-auto"
              >
                Yes, delete everything
              </Button>
            </div>
          </section>
        )}
      </Panel>
    </div>
  );
}
