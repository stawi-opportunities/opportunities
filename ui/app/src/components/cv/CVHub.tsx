import { useEffect, useState } from 'react';
import { CVDetailsTab } from './CVDetailsTab';
import { CVPreferencesTab } from './CVPreferencesTab';
import { CVExportTab } from './CVExportTab';
import { CVWorkTab } from './CVWorkTab';
import { usePortfolio } from '@/hooks/usePortfolio';
import { useI18n } from '@/i18n/I18nProvider';

type CVTab = 'details' | 'work' | 'preferences' | 'export';

const TABS: { id: CVTab; label: string; hint: string }[] = [
  { id: 'details', label: 'Details', hint: 'Edit CV, upload, ATS improve' },
  { id: 'preferences', label: 'Preferences', hint: 'Matching criteria' },
  { id: 'export', label: 'Export', hint: 'HTML / PDF templates' },
];

/**
 * CV hub — Details (structured CV + ATS assist + upload), Preferences, Export.
 * ATS score / rewrites live on Details (not a separate tab).
 */
export function CVHub() {
  const [tab, setTab] = useState<CVTab>('details');
  const { t } = useI18n();
  const portfolio = usePortfolio();
  // "My work" shows once the backend answers; a 404 (not deployed) keeps it
  // hidden, any other failure shows the tab with a retry inside. A retry
  // puts the query back to pending, which must not hide the tab again.
  const [showWork, setShowWork] = useState(false);
  const notDeployed = portfolio.isSuccess && portfolio.data === null;
  const answered = portfolio.isError || (portfolio.isSuccess && portfolio.data !== null);
  useEffect(() => {
    if (notDeployed) setShowWork(false);
    else if (answered) setShowWork(true);
  }, [notDeployed, answered]);
  const tabs = showWork
    ? [
        TABS[0]!,
        { id: 'work' as const, label: t('portfolio.tab'), hint: t('portfolio.tabHint') },
        ...TABS.slice(1),
      ]
    : TABS;
  const current = tab === 'work' && !showWork ? 'details' : tab;

  return (
    <div className="space-y-6">
      <div>
        <h2 className="text-lg font-semibold text-main">Your CV</h2>
        <p className="mt-1 text-sm text-secondary">
          Maintain a living profile for matching: edit sections like LinkedIn, order a $2 ATS report
          scored against your matched jobs (emailed to you), set match preferences, and export
          polished applications.
        </p>
      </div>

      <nav
        className="-mb-px flex gap-1 overflow-x-auto overscroll-x-contain border-b border-muted pb-px [-ms-overflow-style:none] [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
        aria-label="CV sections"
      >
        {tabs.map((tb) => (
          <button
            key={tb.id}
            type="button"
            onClick={() => setTab(tb.id)}
            className={`min-h-[44px] shrink-0 border-b-2 px-3 text-sm font-medium transition-colors sm:px-4 ${
              current === tb.id
                ? 'border-brand text-brand-ink'
                : 'border-transparent text-secondary hover:border-muted hover:text-main'
            }`}
            title={tb.hint}
          >
            {tb.label}
          </button>
        ))}
      </nav>

      {current === 'details' && <CVDetailsTab />}
      {current === 'work' && <CVWorkTab />}
      {current === 'preferences' && <CVPreferencesTab />}
      {current === 'export' && <CVExportTab />}
    </div>
  );
}
