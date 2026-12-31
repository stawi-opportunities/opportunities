import { useEffect, useId, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  fetchPreferences,
  updatePreferences,
  type MePreferences,
  type PreferencesUpdate,
} from '@/api/preferences';
import { Panel } from '@/components/dashboard/Panel';
import { QUERY_KEYS } from '@/constants/queryKeys';
import { useToast } from '@/hooks/useToast';
import { fill } from '@/i18n/fill';
import type { StringKey } from '@/i18n/strings';

/**
 * Settings → Job search: how many jobs the seeker may actively pursue.
 * Discovery sends at most one pending recommendation at a time regardless of
 * this limit; reaching the active-job limit pauses new automated offers.
 */
export function SettingsJobSearch({ t }: { t: (k: StringKey, fallback?: string) => string }) {
  const { push } = useToast();
  const queryClient = useQueryClient();
  const inputId = useId();
  const hintId = useId();
  const errorId = useId();

  const query = useQuery({
    queryKey: QUERY_KEYS.ME_PREFERENCES,
    queryFn: fetchPreferences,
    staleTime: 60_000,
  });

  const [value, setValue] = useState('1');
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    if (!query.data || loaded) return;
    setValue(String(query.data.active_job_limit));
    setLoaded(true);
  }, [query.data, loaded]);

  const mutation = useMutation({
    mutationFn: (update: PreferencesUpdate) => updatePreferences(update),
    onSuccess: (saved: MePreferences) => {
      queryClient.setQueryData(QUERY_KEYS.ME_PREFERENCES, saved);
      setValue(String(saved.active_job_limit));
      push(t('settings.jobSearchSaved', 'Job search preferences saved.'), 'success');
    },
    onError: () =>
      push(
        t(
          'settings.jobSearchFailed',
          'Could not save your job search preferences. Please try again.'
        ),
        'error'
      ),
  });

  if (query.isLoading) {
    return (
      <Panel title={t('settings.jobSearch', 'Job search')}>
        <p className="text-sm text-secondary">{t('common.loading', 'Loading…')}</p>
      </Panel>
    );
  }
  if (query.isError || !query.data) {
    return (
      <Panel title={t('settings.jobSearch', 'Job search')}>
        <div role="alert" className="flex flex-wrap items-center gap-3 text-sm text-danger-ink">
          <span>
            {t('settings.jobSearchLoadError', 'We could not load your job search settings.')}
          </span>
          <button
            type="button"
            onClick={() => void query.refetch()}
            className="min-h-[44px] rounded-md border border-muted-strong px-3 py-1.5 text-sm font-medium text-main hover:bg-surface-hover"
          >
            {t('cta.tryAgain', 'Try again')}
          </button>
        </div>
      </Panel>
    );
  }

  const prefs = query.data;
  const maxLimit = Math.max(1, prefs.max_active_job_limit);
  const parsed = Number(value);
  const valid = Number.isInteger(parsed) && parsed >= 1 && parsed <= maxLimit;
  const rangeError = valid
    ? ''
    : fill(t('settings.activeJobLimitRange', 'Choose a whole number from 1 to {max}.'), {
        max: maxLimit,
      });
  const used = prefs.active_jobs_in_use;
  const atLimit = used >= prefs.active_job_limit;
  const overLimit = used > prefs.active_job_limit;

  function save() {
    if (!valid) return;
    mutation.mutate({ active_job_limit: parsed });
  }

  return (
    <Panel
      title={t('settings.jobSearch', 'Job search')}
      description={t(
        'settings.jobSearchDescription',
        'How many jobs you actively pursue, and when we suggest a new one.'
      )}
    >
      <div className="space-y-5">
        <div>
          <label htmlFor={inputId} className="text-sm font-medium text-main">
            {t('settings.activeJobLimit', 'Active jobs at a time')}
          </label>
          <input
            id={inputId}
            type="number"
            inputMode="numeric"
            min={1}
            max={maxLimit}
            step={1}
            value={value}
            onChange={(e) => setValue(e.target.value)}
            aria-describedby={rangeError ? `${hintId} ${errorId}` : hintId}
            aria-invalid={!valid}
            className="mt-1 block w-32 rounded-md border border-muted bg-surface px-3 py-2 text-sm text-main"
          />
          <p id={hintId} className="mt-2 text-xs text-secondary">
            {parsed === 1
              ? t(
                  'settings.activeJobLimitHintOne',
                  'You can actively pursue 1 job at a time. Raise this when you want to apply to more roles in parallel. We send one job recommendation at a time and pause new ones while it waits for your decision or your active jobs fill the limit.'
                )
              : fill(
                  t(
                    'settings.activeJobLimitHint',
                    'You can actively pursue up to {limit} jobs at a time. We send one job recommendation at a time and pause new ones while it waits for your decision or your active jobs fill the limit.'
                  ),
                  { limit: Number.isFinite(parsed) ? parsed : maxLimit }
                )}
          </p>
          {rangeError && (
            <p id={errorId} role="alert" className="mt-1 text-xs text-danger-ink">
              {rangeError}
            </p>
          )}
        </div>

        <div className="rounded-md border border-muted bg-surface-muted px-3 py-2">
          <p className="text-sm text-main" data-testid="active-jobs-usage">
            {fill(t('settings.activeJobsUsage', 'Active job slots in use: {used} of {limit}.'), {
              used,
              limit: prefs.active_job_limit,
            })}
          </p>
          {overLimit ? (
            <p className="mt-1 text-xs text-secondary">
              {t(
                'settings.activeJobsOverLimit',
                'You have more active jobs than your new limit. We keep every existing job; new recommendations pause until you finish or remove enough of them, or raise the limit.'
              )}
            </p>
          ) : atLimit ? (
            <p className="mt-1 text-xs text-secondary">
              {t(
                'settings.activeJobsAtLimit',
                'Your active jobs are at the limit. New job recommendations are paused until a job finishes or is removed, or you raise the limit.'
              )}
            </p>
          ) : null}
          <p className="mt-1 text-xs text-secondary">
            {t(
              'settings.activeJobLimitSavingNote',
              'Changing this never deletes jobs you saved or applied to.'
            )}
          </p>
        </div>

        <div className="pt-2">
          <button
            type="button"
            onClick={save}
            disabled={mutation.isPending || !valid}
            className="min-h-[44px] rounded-md bg-brand px-4 py-2 text-sm font-medium text-white shadow-sm hover:bg-brand-deep disabled:opacity-50"
          >
            {mutation.isPending
              ? t('common.loading', 'Saving…')
              : t('settings.saveJobSearch', 'Save job search settings')}
          </button>
        </div>
      </div>
    </Panel>
  );
}
