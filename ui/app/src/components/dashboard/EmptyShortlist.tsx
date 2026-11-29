import { useEffect, useState } from 'react';
import {
  fetchMatchesEmptyState,
  widenMatches,
  type MatchesEmptyState,
  type MatchWidening,
} from '@/api/candidates';
import { Button } from '@/components/ui/Button';
import { useToast } from '@/hooks/useToast';

/** The promise of the empty shortlist, honest about the free-tier alert delay. */
export function emptyShortlistPromise(alerts: MatchesEmptyState['alerts'] | undefined): string {
  if (!alerts || !alerts.email) {
    return 'New jobs arrive every day. Turn on email under Settings to hear when one fits.';
  }
  return alerts.delay_hours > 0
    ? "New jobs arrive every day. We'll email you when one fits."
    : "New jobs arrive every day. We'll email you as soon as one fits.";
}

/**
 * Shown when no role fits the CV yet: what happens next, and the server's
 * widening suggestions — each offered only when it would add matches above
 * the quality floor. One tap saves the preference and re-matches.
 */
export function EmptyShortlist({ onWidened }: { onWidened: () => void }) {
  const { push: toast } = useToast();
  const [state, setState] = useState<MatchesEmptyState | null>(null);
  const [busy, setBusy] = useState<string | null>(null);

  useEffect(() => {
    let live = true;
    fetchMatchesEmptyState()
      .then((s) => live && setState(s))
      .catch(() => live && setState(null));
    return () => {
      live = false;
    };
  }, []);

  const apply = async (w: MatchWidening) => {
    setBusy(w.kind);
    try {
      await widenMatches(w.kind);
      toast(`Updated your preferences: ${w.label.toLowerCase()}.`, 'success');
      setState((s) =>
        s ? { ...s, suggestions: s.suggestions.filter((x) => x.kind !== w.kind) } : s
      );
      onWidened();
    } catch {
      toast('Could not update your preferences. Try again in a moment.', 'error');
    } finally {
      setBusy(null);
    }
  };

  // Matches exist (e.g. right after a widening): the feed shows them.
  if (state && !state.empty) return null;

  return (
    <div data-testid="empty-shortlist">
      <p className="text-sm leading-relaxed text-main">
        We haven&apos;t found a role that fits your CV yet.
      </p>
      <p className="mt-1 text-sm leading-relaxed text-secondary">
        {emptyShortlistPromise(state?.alerts)}
      </p>
      {state && state.suggestions.length > 0 && (
        <div className="mt-4">
          <p className="text-sm font-medium text-main">Want to see more roles?</p>
          <div className="mt-2 flex flex-wrap gap-2">
            {state.suggestions.map((w) => (
              <Button
                key={w.kind}
                type="button"
                variant="secondary"
                size="sm"
                disabled={busy !== null}
                onClick={() => void apply(w)}
              >
                {busy === w.kind
                  ? 'Updating…'
                  : `${w.label} (${w.count} ${w.count === 1 ? 'role' : 'roles'})`}
              </Button>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
