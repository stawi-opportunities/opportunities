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
import { resetBillingPlansCache } from '@/utils/localPrice';
import { paymentMethodsSentence } from '@/utils/paymentMethods';

/**
 * Settings → Payments & language: the currency checkout defaults to (only
 * the currencies offered where the visitor is) and the language messages
 * should use. Both are kept on the person's own profile.
 */
export function SettingsPreferences() {
  const { push } = useToast();
  const queryClient = useQueryClient();
  const currencyLegend = useId();
  const languageId = useId();
  const languageHint = useId();

  const query = useQuery({
    queryKey: QUERY_KEYS.ME_PREFERENCES,
    queryFn: fetchPreferences,
    staleTime: 60_000,
  });

  const [currency, setCurrency] = useState('');
  const [currencyTouched, setCurrencyTouched] = useState(false);
  const [language, setLanguage] = useState('');
  const [loaded, setLoaded] = useState(false);

  useEffect(() => {
    if (!query.data || loaded) return;
    setCurrency(query.data.preferred_currency);
    setLanguage(query.data.preferred_language);
    setLoaded(true);
  }, [query.data, loaded]);

  const mutation = useMutation({
    mutationFn: (update: PreferencesUpdate) => updatePreferences(update),
    onSuccess: (saved: MePreferences) => {
      queryClient.setQueryData(QUERY_KEYS.ME_PREFERENCES, saved);
      setCurrency(saved.preferred_currency);
      setCurrencyTouched(false);
      setLanguage(saved.preferred_language);
      // Prices shown elsewhere follow the preferred currency.
      resetBillingPlansCache();
      push('Payment and language preferences saved.', 'success');
    },
    onError: () => push('Could not save your preferences. Please try again.', 'error'),
  });

  if (query.isLoading) {
    return (
      <Panel title="Payments & language">
        <p className="text-sm text-secondary">Loading…</p>
      </Panel>
    );
  }
  if (query.isError || !query.data) {
    return (
      <Panel title="Payments & language">
        <p className="text-sm text-secondary" role="alert">
          We couldn&apos;t load your preferences. Please try again later.
        </p>
      </Panel>
    );
  }

  const prefs = query.data;
  const options = prefs.currency_options;
  const offered = options.some((o) => o.currency === currency);
  const only = options.length === 1 ? options[0] : undefined;

  function chooseCurrency(c: string) {
    setCurrency(c);
    setCurrencyTouched(true);
  }

  function save() {
    // An untouched currency is left as saved (it may be one set elsewhere
    // that is not offered here, which the server would refuse).
    const update: PreferencesUpdate = { preferred_language: language };
    if (currencyTouched) update.preferred_currency = currency;
    mutation.mutate(update);
  }

  return (
    <Panel
      title="Payments & language"
      description="How you pay and the language we write to you in."
    >
      <div className="space-y-5">
        {only ? (
          <div data-testid="currency-single">
            <p className="text-sm font-medium text-main">Currency</p>
            <p className="mt-1 text-sm text-secondary">
              Where you are, plans are charged in {only.currency} ({only.display} a month).{' '}
              {paymentMethodsSentence(only.methods)}
            </p>
          </div>
        ) : (
          <fieldset aria-describedby={`${currencyLegend}-hint`}>
            <legend id={currencyLegend} className="text-sm font-medium text-main">
              Currency
            </legend>
            <p id={`${currencyLegend}-hint`} className="mt-1 text-xs text-secondary">
              The currency checkout starts in. You can still choose the other one when you pay.
            </p>
            <div className="mt-2 flex flex-col gap-2">
              <label className="flex items-center gap-2 text-sm text-main">
                <input
                  type="radio"
                  name="preferred-currency"
                  value=""
                  checked={currency === ''}
                  onChange={() => chooseCurrency('')}
                  className="text-brand-ink focus:ring-focus"
                />
                No preference (local price)
              </label>
              {options.map((o) => (
                <label key={o.currency} className="flex items-center gap-2 text-sm text-main">
                  <input
                    type="radio"
                    name="preferred-currency"
                    value={o.currency}
                    checked={currency === o.currency}
                    onChange={() => chooseCurrency(o.currency)}
                    className="text-brand-ink focus:ring-focus"
                  />
                  {o.currency} ({o.display} a month) · {paymentMethodsSentence(o.methods)}
                </label>
              ))}
            </div>
          </fieldset>
        )}
        {currency !== '' && !offered && (
          <p className="text-xs text-secondary" data-testid="currency-elsewhere">
            Your saved currency, {currency}, is not offered where you are now, so prices here use
            the local currency.
          </p>
        )}

        <div>
          <label htmlFor={languageId} className="text-sm font-medium text-main">
            Language
          </label>
          <select
            id={languageId}
            value={language}
            onChange={(e) => setLanguage(e.target.value)}
            aria-describedby={languageHint}
            className="mt-1 block w-full max-w-xs rounded-md border border-muted bg-surface px-3 py-2 text-sm text-main"
          >
            <option value="">No preference</option>
            {prefs.language_options.map((l) => (
              <option key={l.code} value={l.code}>
                {l.name}
              </option>
            ))}
          </select>
          <p id={languageHint} className="mt-1 text-xs text-secondary">
            Our emails and messages are in English for now. We keep your choice and use it as
            messages in your language are added.
          </p>
        </div>

        <div className="pt-2">
          <button
            type="button"
            onClick={save}
            disabled={mutation.isPending}
            className="min-h-[44px] rounded-md bg-brand px-4 py-2 text-sm font-medium text-white shadow-sm hover:bg-brand-deep disabled:opacity-50"
          >
            {mutation.isPending ? 'Saving…' : 'Save preferences'}
          </button>
        </div>
      </div>
    </Panel>
  );
}
