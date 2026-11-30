import { useEffect, useState } from 'react';
import { fetchLocationNudge, resetLocationNudge } from '@/api/matchFeedback';
import { useMatchFeedbackStore } from '@/stores/matchFeedbackStore';
import { useToast } from '@/hooks/useToast';
import { countryName } from '@/utils/countryName';

function names(countries: string[]): string {
  const n = countries.map(countryName);
  return n.length <= 1 ? (n[0] ?? '') : `${n.slice(0, -1).join(', ')} and ${n[n.length - 1]}`;
}

/**
 * "Fewer on-site roles in Germany" — the location nudge the seeker's
 * "wrong location" answers set — with a Reset. Reads the nudge itself
 * unless `countries` is given (the empty state already has it); renders
 * nothing while the endpoint is not deployed or the nudge is empty.
 */
export function LocationNudgeNotice({
  countries: given,
  onReset,
}: {
  countries?: string[];
  /** Called after a reset (the shortlist was matched again). */
  onReset?: () => void;
}) {
  const stored = useMatchFeedbackStore((s) => s.avoidCountries);
  const setStored = useMatchFeedbackStore((s) => s.setAvoidCountries);
  const { push: toast } = useToast();
  const [busy, setBusy] = useState(false);

  useEffect(() => {
    if (given) {
      setStored(given);
      return;
    }
    let live = true;
    void fetchLocationNudge().then((n) => {
      if (live && n.available) setStored(n.countries);
    });
    return () => {
      live = false;
    };
  }, [given, setStored]);

  const countries = stored ?? given ?? [];
  if (countries.length === 0) return null;

  async function reset() {
    setBusy(true);
    try {
      await resetLocationNudge();
      setStored([]);
      toast(`On-site roles in ${names(countries)} will show again.`, 'success');
      onReset?.();
    } catch {
      toast('Could not reset this. Try again in a moment.', 'error');
    } finally {
      setBusy(false);
    }
  }

  return (
    <div
      data-testid="location-nudge"
      className="flex flex-col gap-2 rounded-xl border border-muted bg-surface px-4 py-3 sm:flex-row sm:items-center sm:justify-between sm:px-5"
    >
      {/* Only the sentence is a live region; the Reset button sits outside it. */}
      <p role="status" className="text-sm text-main">
        <span className="font-semibold">Fewer on-site roles in {names(countries)}</span>
        <span className="text-secondary"> — from your “wrong location” answers.</span>
      </p>
      <button
        type="button"
        className="btn-secondary btn-sm shrink-0"
        disabled={busy}
        aria-busy={busy || undefined}
        aria-label={`Reset: show on-site roles in ${names(countries)} again`}
        onClick={() => void reset()}
      >
        {busy ? 'Resetting…' : 'Reset'}
      </button>
    </div>
  );
}
