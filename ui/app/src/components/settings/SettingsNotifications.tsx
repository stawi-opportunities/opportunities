import { useState, useCallback, useEffect } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  fetchNotificationPrefs,
  updateNotificationPrefs,
  type NotificationPrefs,
} from '@/api/profile';
import { Panel } from '@/components/dashboard/Panel';
import { useToast } from '@/hooks/useToast';
import { SwitchRow } from '@/components/ui/Switch';
import type { StringKey } from '@/i18n/strings';

type DigestCadence = 'twice_daily' | 'daily' | 'weekly' | 'off';

const DIGEST_VALUES: DigestCadence[] = ['twice_daily', 'daily', 'weekly', 'off'];

export function SettingsNotifications({ t }: { t: (k: StringKey, fallback?: string) => string }) {
  const { push } = useToast();
  const queryClient = useQueryClient();

  const [digest, setDigest] = useState<DigestCadence>('weekly');
  const [matchAlerts, setMatchAlerts] = useState(false);
  // Sent only once the seeker flips it: the server shows the setting in
  // effect (on for subscribers), and saving the other settings must not turn
  // that default into a choice.
  const [alertsTouched, setAlertsTouched] = useState(false);
  const [weeklySummary, setWeeklySummary] = useState(true);
  const [marketing, setMarketing] = useState(false);
  const [whatsapp, setWhatsapp] = useState(true);
  const [sms, setSms] = useState(true);
  // A choice is saved only once the seeker has made one (here or before):
  // saving the email settings must not turn the defaults into a choice.
  const [channelsChosen, setChannelsChosen] = useState(false);
  const [loaded, setLoaded] = useState(false);

  const prefsQuery = useQuery({
    queryKey: ['me', 'notifications'],
    queryFn: fetchNotificationPrefs,
    staleTime: 60_000,
  });

  useEffect(() => {
    if (!prefsQuery.data || loaded) return;
    const d = prefsQuery.data;
    if (DIGEST_VALUES.includes(d.email_digest as DigestCadence)) {
      setDigest(d.email_digest as DigestCadence);
    }
    setMatchAlerts(!!d.match_alerts);
    setWeeklySummary(!!d.weekly_summary);
    setMarketing(!!d.marketing_emails);
    setWhatsapp(d.whatsapp ?? true);
    setSms(d.sms ?? true);
    setChannelsChosen(!!d.channels_chosen);
    setLoaded(true);
  }, [prefsQuery.data, loaded]);

  const mutation = useMutation({
    mutationFn: (prefs: NotificationPrefs) => updateNotificationPrefs(prefs),
    onSuccess: (saved, sent) => {
      // The server's answer is the truth (it reports the channel choice
      // even when this save did not send one); keep the cache in step so
      // coming back to the tab shows it.
      const fields: Partial<NotificationPrefs> & { ok?: boolean } = { ...saved };
      delete fields.ok;
      const next: NotificationPrefs = { ...sent, ...fields };
      queryClient.setQueryData(['me', 'notifications'], next);
      if (typeof next.whatsapp === 'boolean') setWhatsapp(next.whatsapp);
      if (typeof next.sms === 'boolean') setSms(next.sms);
      if (typeof next.channels_chosen === 'boolean') setChannelsChosen(next.channels_chosen);
      push(t('settings.notificationsSaved'), 'success');
    },
    onError: () => push(t('settings.notificationsFailed'), 'error'),
  });

  const handleSave = useCallback(() => {
    mutation.mutate({
      email_digest: digest,
      weekly_summary: weeklySummary,
      marketing_emails: marketing,
      ...(alertsTouched ? { match_alerts: matchAlerts } : {}),
      ...(channelsChosen ? { whatsapp, sms } : {}),
    });
  }, [
    digest,
    matchAlerts,
    alertsTouched,
    weeklySummary,
    marketing,
    channelsChosen,
    whatsapp,
    sms,
    mutation,
  ]);

  const chooseMatchAlerts = (on: boolean) => {
    setMatchAlerts(on);
    setAlertsTouched(true);
  };

  const chooseWhatsapp = (on: boolean) => {
    setWhatsapp(on);
    setChannelsChosen(true);
  };
  const chooseSms = (on: boolean) => {
    setSms(on);
    setChannelsChosen(true);
  };

  const DIGEST_OPTIONS: { value: DigestCadence; labelKey: StringKey }[] = [
    { value: 'twice_daily', labelKey: 'settings.twiceDaily' },
    { value: 'daily', labelKey: 'settings.daily' },
    { value: 'weekly', labelKey: 'settings.weekly' },
    { value: 'off', labelKey: 'settings.off' },
  ];

  return (
    <Panel title={t('settings.notifications')}>
      <div className="space-y-5">
        <fieldset>
          <legend className="text-sm font-medium text-main">{t('settings.emailDigest')}</legend>
          <p className="mt-1 text-xs text-secondary">{t('settings.emailDigestHint')}</p>
          <div className="mt-2 flex flex-wrap gap-4">
            {DIGEST_OPTIONS.map((opt) => (
              <label key={opt.value} className="flex items-center gap-2 text-sm text-main">
                <input
                  type="radio"
                  name="digest"
                  value={opt.value}
                  checked={digest === opt.value}
                  onChange={() => setDigest(opt.value)}
                  className="text-brand-ink focus:ring-focus"
                />
                {t(opt.labelKey)}
              </label>
            ))}
          </div>
        </fieldset>

        <SwitchRow
          label={t('settings.matchAlerts')}
          hint={t('settings.matchAlertsHint')}
          checked={matchAlerts}
          onChange={chooseMatchAlerts}
        />
        <SwitchRow
          label={t('settings.weeklySummary')}
          hint={t('settings.weeklySummaryHint')}
          checked={weeklySummary}
          onChange={setWeeklySummary}
        />
        <SwitchRow
          label={t('settings.marketingEmails')}
          hint={t('settings.marketingEmailsHint')}
          checked={marketing}
          onChange={setMarketing}
        />

        <fieldset className="space-y-3 rounded-lg border border-muted p-4">
          <legend className="px-1 text-sm font-semibold text-main">
            {t('settings.phoneMessages')}
          </legend>
          <p className="text-xs text-secondary">{t('settings.phoneMessagesHint')}</p>
          <SwitchRow
            label={t('settings.whatsapp')}
            hint={t('settings.whatsappHint')}
            checked={whatsapp}
            onChange={chooseWhatsapp}
            disabled={!loaded}
          />
          <SwitchRow
            label={t('settings.sms')}
            hint={t('settings.smsHint')}
            checked={sms}
            onChange={chooseSms}
            disabled={!loaded}
          />
          {!channelsChosen && (
            <p className="text-xs text-secondary">{t('settings.phoneNotChosen')}</p>
          )}
          <div role="status">
            {channelsChosen && !whatsapp && !sms && (
              <p className="rounded-md bg-surface-muted px-3 py-2 text-xs text-main">
                {t('settings.phoneEmailOnly')}
              </p>
            )}
          </div>
        </fieldset>

        <div className="pt-2">
          <button
            type="button"
            onClick={handleSave}
            disabled={mutation.isPending || !loaded}
            className="min-h-[44px] rounded-md bg-brand px-4 py-2 text-sm font-medium text-white shadow-sm hover:bg-brand-deep disabled:opacity-50"
          >
            {mutation.isPending ? t('common.loading') : t('settings.saveNotifications')}
          </button>
        </div>
      </div>
    </Panel>
  );
}
