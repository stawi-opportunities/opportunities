import type { Invoice } from '@/api/billing';
import type { StringKey } from '@/i18n/strings';
import { formatMoney } from '@/utils/money';

/** A receipt's own charge ("KES 1,300", "US$10"); amount is in major units. */
const amountText = (inv: Invoice) => formatMoney(Math.round(inv.amount * 100), inv.currency);

const STATUS_LABEL: Record<string, StringKey> = {
  paid: 'dash.statusActive',
  pending: 'dash.paymentWaiting',
  failed: 'dash.statusPastDue',
};

const STATUS_BG: Record<string, string> = {
  paid: 'bg-success-soft text-success-ink',
  pending: 'bg-warning-soft text-warning-ink',
  failed: 'bg-danger-soft text-danger-ink',
};

export function InvoiceHistory({
  invoices,
  t,
}: {
  invoices: Invoice[];
  t: (k: StringKey, fallback?: string) => string;
}) {
  if (!invoices.length) {
    return (
      <div className="rounded-lg border border-muted bg-surface-muted p-6 text-center text-sm text-secondary">
        {t('invoice.empty')}
      </div>
    );
  }

  return (
    <>
      {/* Desktop table */}
      <div className="hidden sm:block overflow-x-auto">
        <table className="w-full text-left text-sm">
          <thead>
            <tr className="border-b border-muted text-xs font-medium uppercase tracking-wide text-secondary">
              <th className="pb-2 pr-4">{t('invoice.date')}</th>
              <th className="pb-2 pr-4">{t('invoice.amount')}</th>
              <th className="pb-2 pr-4">{t('invoice.status')}</th>
              <th className="pb-2" />
            </tr>
          </thead>
          <tbody>
            {invoices.map((inv) => (
              <tr key={inv.id} className="border-b border-muted">
                <td className="py-2.5 pr-4 text-main">{new Date(inv.date).toLocaleDateString()}</td>
                <td className="py-2.5 pr-4 font-medium text-main">{amountText(inv)}</td>
                <td className="py-2.5 pr-4">
                  <span
                    className={`inline-flex items-center rounded-full px-2 py-0.5 text-xs font-medium ${STATUS_BG[inv.status] ?? 'bg-surface-muted text-secondary'}`}
                  >
                    {t(STATUS_LABEL[inv.status] ?? 'common.loading')}
                  </span>
                </td>
                <td className="py-2.5">
                  {inv.pdf_url ? (
                    <a
                      href={inv.pdf_url}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="text-sm font-medium text-brand-ink hover:text-brand-ink"
                    >
                      {t('invoice.download')}
                    </a>
                  ) : null}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {/* Mobile cards */}
      <div className="space-y-3 sm:hidden">
        {invoices.map((inv) => (
          <div key={inv.id} className="rounded-lg border border-muted bg-surface p-4">
            <div className="flex items-center justify-between">
              <span className="text-sm text-main">{new Date(inv.date).toLocaleDateString()}</span>
              <span
                className={`inline-flex items-center rounded-full px-2 py-0.5 text-xs font-medium ${STATUS_BG[inv.status] ?? 'bg-surface-muted text-secondary'}`}
              >
                {t(STATUS_LABEL[inv.status] ?? 'common.loading')}
              </span>
            </div>
            <div className="mt-2 flex items-center justify-between">
              <span className="font-medium text-main">{amountText(inv)}</span>
              {inv.pdf_url ? (
                <a
                  href={inv.pdf_url}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="text-sm font-medium text-brand-ink hover:text-brand-ink"
                >
                  {t('invoice.download')}
                </a>
              ) : null}
            </div>
          </div>
        ))}
      </div>
    </>
  );
}
