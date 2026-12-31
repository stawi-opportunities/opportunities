import { useEffect, useState } from 'react';
import { fitJob, type JobFitResult } from '@/api/tools';
import { useAuth } from '@/providers/AuthProvider';
import { Button } from '@/components/ui/Button';
import { useToast } from '@/hooks/useToast';
import { MatchFeedbackControls } from '@/components/feedback/MatchFeedbackControls';
import { FitExplanationView } from '@/components/FitExplanationView';
import { useMatchFeedbackStore } from '@/stores/matchFeedbackStore';

/**
 * Job-page fitness checker. Uses stored CV + opportunity_id when available.
 */
export function JobFitPanel({
  opportunityId,
  title,
  description,
}: {
  opportunityId: string;
  title?: string;
  description?: string;
}) {
  const { hasSession, ready, login } = useAuth();
  const { push: toast } = useToast();
  const [fit, setFit] = useState<JobFitResult | null>(null);
  const [loading, setLoading] = useState(false);
  const loadFeedback = useMatchFeedbackStore((s) => s.load);
  const feedbackAvailable = useMatchFeedbackStore((s) => s.available === true);

  // The seeker's vote on this listing (both copies of the panel share it
  // through the store; the second finds it already loaded).
  useEffect(() => {
    if (!ready || !hasSession || !opportunityId) return;
    const st = useMatchFeedbackStore.getState();
    if (st.available === false || opportunityId in st.votes) return;
    void loadFeedback([opportunityId]);
  }, [ready, hasSession, opportunityId, loadFeedback]);

  if (!ready) return null;

  if (!hasSession) {
    return (
      <section className="mt-10 rounded-xl border border-muted p-5 lg:mt-0">
        <h2 className="text-lg font-bold">How well do you fit?</h2>
        <p className="mt-1 text-sm text-secondary">
          Sign in with your CV to get a score for this job and the skills you're missing.
        </p>
        <Button
          className="mt-3"
          size="sm"
          variant="secondary"
          type="button"
          onClick={() => void login()}
        >
          Sign in
        </Button>
      </section>
    );
  }

  async function run() {
    setLoading(true);
    setFit(null);
    try {
      const res = await fitJob({
        opportunity_id: opportunityId || undefined,
        title: title || undefined,
        // Fallback when id is missing but we have listing text.
        job_text: !opportunityId && description ? description : undefined,
      });
      setFit(res);
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      if (/cv|embedding|profile/i.test(msg)) {
        toast('Upload a CV under Dashboard → CV to check fit.', 'error');
      } else {
        toast('Could not score job fit. Try again.', 'error');
      }
    } finally {
      setLoading(false);
    }
  }

  return (
    <section className="mt-10 rounded-xl border border-muted p-5 lg:mt-0">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div>
          <h2 className="text-lg font-bold">How well do you fit?</h2>
          <p className="mt-1 text-sm text-secondary">
            A score for this job against your CV, with the skills we found and the gaps to check
            before applying.
          </p>
        </div>
        <Button
          type="button"
          variant="primary"
          size="sm"
          disabled={loading}
          onClick={() => void run()}
        >
          {loading ? 'Checking…' : fit ? 'Re-check fit' : 'Check fit'}
        </Button>
      </div>

      {feedbackAvailable && opportunityId && (
        <div className="mt-5 border-t border-muted pt-4">
          <p className="text-sm font-semibold text-main">Is this a good match for you?</p>
          <p className="mt-0.5 text-xs text-secondary">
            “Not for me” keeps it out of your shortlist and emails.
          </p>
          <MatchFeedbackControls
            opportunityId={opportunityId}
            source="listing"
            title={title}
            className="mt-3"
          />
        </div>
      )}

      {fit && (
        <div className="mt-5 space-y-3">
          <div className="flex flex-wrap items-end gap-3">
            <span className="text-4xl font-bold text-main">{fit.score}</span>
            <span className="pb-1 text-sm capitalize text-secondary">/ 100 · {fit.label} fit</span>
            {fit.method && (
              <span className="mb-1 rounded-full bg-surface-muted px-2 py-0.5 text-xs font-medium uppercase tracking-wide text-secondary">
                {fit.method.startsWith('vector') ? 'AI + keywords' : 'Keywords only'}
              </span>
            )}
          </div>
          {(fit.vector_score != null || fit.keyword_score != null) && (
            <div className="flex flex-wrap gap-3 text-xs text-secondary">
              {fit.vector_score != null && (
                <span>
                  Semantic: <strong className="text-main">{fit.vector_score}</strong>
                </span>
              )}
              {fit.keyword_score != null && (
                <span>
                  Keywords: <strong className="text-main">{fit.keyword_score}</strong>
                </span>
              )}
            </div>
          )}
          <FitExplanationView explanation={fit.fit_explanation} />
          {((fit.matched_keywords?.length ?? 0) > 0 || (fit.missing_keywords?.length ?? 0) > 0) && (
            <div className="grid gap-3 sm:grid-cols-2">
              {fit.matched_keywords && fit.matched_keywords.length > 0 && (
                <div className="rounded-lg border border-muted bg-surface-muted p-3">
                  <p className="text-xs font-semibold uppercase tracking-wide text-secondary">
                    Found in your CV
                  </p>
                  <div className="mt-2 flex flex-wrap gap-1.5" data-testid="fit-matched-keywords">
                    {fit.matched_keywords.map((k) => (
                      <span
                        key={k}
                        className="rounded-full bg-brand-soft px-2.5 py-0.5 text-xs text-brand-ink"
                      >
                        {k}
                      </span>
                    ))}
                  </div>
                </div>
              )}
              {fit.missing_keywords && fit.missing_keywords.length > 0 && (
                <div className="rounded-lg border border-warning/30 bg-warning-soft p-3">
                  <p className="text-xs font-semibold uppercase tracking-wide text-warning-ink">
                    Not found in your CV
                  </p>
                  <div className="mt-2 flex flex-wrap gap-1.5" data-testid="fit-missing-keywords">
                    {fit.missing_keywords.map((k) => (
                      <span
                        key={k}
                        className="rounded-full bg-surface px-2.5 py-0.5 text-xs text-warning-ink"
                      >
                        {k}
                      </span>
                    ))}
                  </div>
                  <p className="mt-2 text-xs text-warning-ink">
                    Check these before applying — only claim skills you genuinely have.
                  </p>
                </div>
              )}
            </div>
          )}
          {fit.signals.filter((s) => !s.startsWith('Shared keywords:')).length > 0 && (
            <ul className="list-disc space-y-1 pl-5 text-sm text-main">
              {fit.signals
                .filter((s) => !s.startsWith('Shared keywords:'))
                .map((s) => (
                  <li key={s}>{s}</li>
                ))}
            </ul>
          )}
          {fit.suggestions.length > 0 && (
            <div>
              <p className="text-xs font-semibold uppercase tracking-wide text-secondary">
                Suggestions
              </p>
              <ul className="mt-1 list-disc space-y-1 pl-5 text-sm text-main">
                {fit.suggestions.map((s) => (
                  <li key={s}>{s}</li>
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
