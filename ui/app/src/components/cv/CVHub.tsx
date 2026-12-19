import { useEffect, useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { fetchMeCV, fetchProfileFields } from '@/api/profile';
import { QUERY_KEYS } from '@/constants/queryKeys';
import { isInformalSeeker } from '@/utils/occupation';
import { CVDetailsTab } from './CVDetailsTab';
import { CVPreferencesTab } from './CVPreferencesTab';
import { CVExportTab } from './CVExportTab';
import { CVWorkTab } from './CVWorkTab';
import { usePortfolio } from '@/hooks/usePortfolio';
import { formatMoney } from '@/utils/money';
import { ATS_REPORT_USD_CENTS } from '@/utils/plans';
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
 *
 * A seeker in informal work without a CV is not pushed to make one: "My
 * work" (photos of their work) comes first and opens by default, and the
 * CV tab is marked optional.
 */
export function CVHub() {
  const [tab, setTab] = useState<CVTab | null>(null);
  const profile = useQuery({
    queryKey: QUERY_KEYS.PROFILE_FIELDS,
    queryFn: fetchProfileFields,
    staleTime: 60_000,
  });
  const cv = useQuery({ queryKey: QUERY_KEYS.ME_CV, queryFn: fetchMeCV, staleTime: 60_000 });
  const workFirst =
    profile.isSuccess && cv.isSuccess && !cv.data?.present && isInformalSeeker(profile.data ?? {});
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
  const work = { id: 'work' as const, label: t('portfolio.tab'), hint: t('portfolio.tabHint') };
  const details = workFirst ? { ...TABS[0]!, label: 'CV (optional)' } : TABS[0]!;
  const tabs = !showWork
    ? [details, ...TABS.slice(1)]
    : workFirst
      ? [work, details, ...TABS.slice(1)]
      : [details, work, ...TABS.slice(1)];
  // The effect that sets showWork runs a render late; answered is current.
  const chosen: CVTab = tab ?? (workFirst && (showWork || answered) ? 'work' : 'details');
  const current = chosen === 'work' && !(showWork || answered) ? 'details' : chosen;
  // Until we know which section opens first, open none: never flash the CV
  // details (and their fetches) before switching to "My work".
  const deciding =
    tab === null && (profile.isPending || cv.isPending || (workFirst && !answered && !notDeployed));

  return (
    <div className="space-y-6">
      <div>
        <h2 className="text-lg font-semibold text-main">
          {workFirst ? 'Your work and preferences' : 'Your CV'}
        </h2>
        <p className="mt-1 text-sm text-secondary">
          {workFirst
            ? showWork
              ? 'Show employers your work with photos, and tell us the jobs you want. A CV is optional.'
              : 'Tell us the jobs you want. A CV is optional.'
            : `Maintain a living profile for matching: edit sections like LinkedIn, order an ATS report (${formatMoney(ATS_REPORT_USD_CENTS, 'USD')}) scored against your matched jobs (emailed to you), set match preferences, and export polished applications.`}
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
            aria-pressed={!deciding && current === tb.id}
            className={`min-h-[44px] shrink-0 border-b-2 px-3 text-sm font-medium transition-colors sm:px-4 ${
              !deciding && current === tb.id
                ? 'border-brand text-brand-ink'
                : 'border-transparent text-secondary hover:border-muted hover:text-main'
            }`}
            title={tb.hint}
          >
            {tb.label}
          </button>
        ))}
      </nav>

      {deciding ? (
        <p className="text-sm text-secondary" role="status">
          Loading…
        </p>
      ) : (
        <>
          {current === 'details' && <CVDetailsTab />}
          {current === 'work' && <CVWorkTab />}
          {current === 'preferences' && <CVPreferencesTab />}
          {current === 'export' && <CVExportTab />}
        </>
      )}
    </div>
  );
}
