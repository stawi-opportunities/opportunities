import { useState, useCallback } from 'react';
import { useMutation } from '@tanstack/react-query';
import { deleteAccount, requestDataExport } from '@/api/profile';
import { Panel } from '@/components/dashboard/Panel';
import { useToast } from '@/hooks/useToast';
import type { StringKey } from '@/i18n/strings';
import { BRAND } from '@design/brand';
import { WhatsAppButton, whatsappGroupUrl } from '@/components/whatsapp/WhatsAppJoin';
import { SettingsEmployerDiscovery } from './SettingsEmployerDiscovery';

export function SettingsAccount({ t }: { t: (k: StringKey, fallback?: string) => string }) {
  const { push } = useToast();
  const [showDeleteConfirm, setShowDeleteConfirm] = useState(false);
  const [deleteReason, setDeleteReason] = useState('');

  const dataExportMutation = useMutation({
    mutationFn: () => requestDataExport(),
    onSuccess: () => push(t('settings.dataExportRequested'), 'success'),
    onError: () => push('Failed to request data export.', 'error'),
  });

  const deleteMutation = useMutation({
    mutationFn: () => deleteAccount(deleteReason || undefined),
    onSuccess: () => {
      push(t('settings.accountDeleted'), 'success');
      setTimeout(() => {
        window.location.href = '/';
      }, 2000);
    },
    onError: () => push('Failed to delete account.', 'error'),
  });

  const handleDataExport = useCallback(() => {
    dataExportMutation.mutate();
  }, [dataExportMutation]);

  const handleDeleteAccount = useCallback(() => {
    deleteMutation.mutate();
  }, [deleteMutation]);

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

      <Panel title={t('settings.dataExport')}>
        <p className="text-sm text-secondary">{t('settings.dataExportHint')}</p>
        <button
          type="button"
          onClick={handleDataExport}
          disabled={dataExportMutation.isPending}
          className="mt-3 min-h-[44px] rounded-md border border-muted-strong px-3 py-1.5 text-sm font-medium text-main hover:bg-surface-hover disabled:opacity-50"
        >
          {dataExportMutation.isPending ? t('common.loading') : t('settings.dataExport')}
        </button>
      </Panel>

      <Panel title={t('settings.deleteAccount')}>
        {!showDeleteConfirm ? (
          <>
            <p className="text-sm text-secondary">{t('settings.deleteAccountWarning')}</p>
            <button
              type="button"
              onClick={() => setShowDeleteConfirm(true)}
              className="mt-3 min-h-[44px] rounded-md border border-danger/30 px-3 py-1.5 text-sm font-medium text-danger-ink hover:bg-danger-soft"
            >
              {t('settings.deleteAccount')}
            </button>
          </>
        ) : (
          <div className="space-y-4">
            <p className="text-sm font-medium text-danger-ink">{t('settings.deleteConfirm')}</p>
            <div>
              <label htmlFor="delete-reason" className="block text-sm text-secondary">
                {t('settings.deleteReason')}
              </label>
              <textarea
                id="delete-reason"
                rows={2}
                value={deleteReason}
                onChange={(e) => setDeleteReason(e.target.value)}
                className="mt-1 block w-full rounded-md border border-muted-strong px-3 py-2 text-sm shadow-sm focus:border-focus focus:outline-none focus:ring-1 focus:ring-focus"
              />
            </div>
            <div className="flex gap-3">
              <button
                type="button"
                onClick={handleDeleteAccount}
                disabled={deleteMutation.isPending}
                className="min-h-[44px] rounded-md bg-danger px-4 py-2 text-sm font-medium text-white shadow-sm hover:bg-danger disabled:opacity-50"
              >
                {deleteMutation.isPending ? t('common.loading') : t('settings.deleteAccount')}
              </button>
              <button
                type="button"
                onClick={() => {
                  setShowDeleteConfirm(false);
                  setDeleteReason('');
                }}
                disabled={deleteMutation.isPending}
                className="min-h-[44px] rounded-md border border-muted-strong px-4 py-2 text-sm font-medium text-main hover:bg-surface-hover"
              >
                Cancel
              </button>
            </div>
          </div>
        )}
      </Panel>
    </div>
  );
}
