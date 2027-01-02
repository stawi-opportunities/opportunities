import { useEffect, useMemo, useState, type KeyboardEvent, type ReactNode } from 'react';
import type { StringKey } from '@/i18n/strings';
import { SettingsNotifications } from './SettingsNotifications';
import { SettingsAccount } from './SettingsAccount';
import { SettingsPreferences } from './SettingsPreferences';
import { SettingsEmail } from './SettingsEmail';
import { SettingsJobSearch } from './SettingsJobSearch';
import { SettingsPrivacy } from './SettingsPrivacy';

export type SettingsTab =
  | 'notifications'
  | 'email'
  | 'privacy'
  | 'jobSearch'
  | 'payments'
  | 'account'
  | 'subscription';

const TABS: { id: SettingsTab; key: StringKey }[] = [
  { id: 'notifications', key: 'settings.sectionNotifications' },
  { id: 'email', key: 'settings.sectionEmail' },
  { id: 'privacy', key: 'settings.sectionPrivacy' },
  { id: 'jobSearch', key: 'settings.sectionJobSearch' },
  { id: 'payments', key: 'settings.sectionPayments' },
  { id: 'account', key: 'settings.sectionAccount' },
  { id: 'subscription', key: 'settings.sectionSubscription' },
];

export function SettingsPage({
  t,
  subscriptionPanel,
  initialTab,
}: {
  t: (k: StringKey, fallback?: string) => string;
  /** Slim billing / complete-payment content for the Subscription tab. */
  subscriptionPanel?: ReactNode;
  initialTab?: SettingsTab;
}) {
  const [active, setActive] = useState<SettingsTab>(initialTab ?? 'notifications');

  useEffect(() => {
    if (initialTab) setActive(initialTab);
  }, [initialTab]);

  const section = useMemo(() => {
    switch (active) {
      case 'notifications':
        return <SettingsNotifications t={t} />;
      case 'email':
        return <SettingsEmail />;
      case 'privacy':
        return <SettingsPrivacy t={t} onManageEmail={() => setActive('email')} />;
      case 'jobSearch':
        return <SettingsJobSearch t={t} />;
      case 'payments':
        return <SettingsPreferences />;
      case 'account':
        return <SettingsAccount t={t} onOpenPrivacy={() => setActive('privacy')} />;
      case 'subscription':
        return subscriptionPanel ?? null;
    }
  }, [active, t, subscriptionPanel]);

  function onKeyDown(e: KeyboardEvent<HTMLDivElement>) {
    const i = TABS.findIndex((x) => x.id === active);
    const step = e.key === 'ArrowRight' ? 1 : e.key === 'ArrowLeft' ? -1 : 0;
    if (!step) return;
    e.preventDefault();
    const next = TABS[(i + step + TABS.length) % TABS.length]!.id;
    setActive(next);
    document.getElementById(`settings-tab-${next}`)?.focus();
  }

  return (
    <div className="ds-stack">
      <div>
        <h2 className="text-2xl font-bold">Settings</h2>
        <p className="mt-1 text-secondary">
          Notifications, connected email, privacy and data, job search, payments, language, account
          and plan.
        </p>
      </div>
      <div
        role="tablist"
        aria-label="Settings sections"
        onKeyDown={onKeyDown}
        className="flex gap-2 overflow-x-auto [scrollbar-width:none]"
      >
        {TABS.map((tab) => {
          const selected = active === tab.id;
          return (
            <button
              key={tab.id}
              id={`settings-tab-${tab.id}`}
              type="button"
              role="tab"
              aria-selected={selected}
              aria-controls="settings-panel"
              tabIndex={selected ? 0 : -1}
              onClick={() => setActive(tab.id)}
              className={`chip shrink-0 ${selected ? 'border-brand bg-brand text-brand-on hover:border-brand' : ''}`}
            >
              {t(tab.key)}
            </button>
          );
        })}
      </div>
      <div id="settings-panel" role="tabpanel" aria-labelledby={`settings-tab-${active}`}>
        {section}
      </div>
    </div>
  );
}
