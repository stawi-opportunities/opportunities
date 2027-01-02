import { Panel } from '@/components/dashboard/Panel';
import { Button } from '@/components/ui/Button';
import type { StringKey } from '@/i18n/strings';
import { BRAND } from '@design/brand';
import { WhatsAppButton, whatsappGroupUrl } from '@/components/whatsapp/WhatsAppJoin';
import { SettingsEmployerDiscovery } from './SettingsEmployerDiscovery';

export function SettingsAccount({
  t,
  onOpenPrivacy,
}: {
  t: (k: StringKey, fallback?: string) => string;
  onOpenPrivacy?: () => void;
}) {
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

      <Panel title={t('settings.sectionPrivacy', 'Privacy & data')}>
        <p className="text-sm text-secondary">
          See connected mailboxes and access grants, download a copy of your data, or delete your
          account. All of these controls live in one place under Privacy &amp; data.
        </p>
        {onOpenPrivacy && (
          <div className="mt-4">
            <Button variant="secondary" onClick={onOpenPrivacy}>
              Open Privacy &amp; data
            </Button>
          </div>
        )}
      </Panel>
    </div>
  );
}
