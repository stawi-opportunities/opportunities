import { useId, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  fetchHireStoryConsent,
  grantHireStoryConsent,
  withdrawHireStoryConsent,
  type HireStoryConsentState,
  type HireStoryDisplayMode,
  type HireStoryEligibleOutcome,
} from '@/api/hireStories';
import { Panel } from '@/components/dashboard/Panel';
import { Button } from '@/components/ui/Button';
import { useToast } from '@/hooks/useToast';

const QUERY_KEY = ['me', 'hire-story-consent'] as const;

const MODE_LABELS: Record<HireStoryDisplayMode, string> = {
  anonymous: 'Hide my name (anonymous)',
  initials: 'Show my initials',
  first_name: 'Show my first name',
};

const FIELD_LABELS: Record<string, string> = {
  job_title: 'Job title',
  employer: 'Employer',
};

function formatDate(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  if (Number.isNaN(d.getTime())) return '';
  return d.toLocaleDateString('en-GB', { day: 'numeric', month: 'short', year: 'numeric' });
}

function fieldsSummary(fields: string[]): string {
  if (fields.length === 0) return 'no job title or employer';
  return fields.map((f) => FIELD_LABELS[f] ?? f).join(' and ');
}

function activeConsent(outcome: HireStoryEligibleOutcome) {
  const consent = outcome.consent;
  if (!consent || consent.withdrawn_at) return null;
  return consent;
}

function OutcomeCard({
  outcome,
  state,
  pending,
  onGrant,
  onWithdraw,
}: {
  outcome: HireStoryEligibleOutcome;
  state: HireStoryConsentState;
  pending: boolean;
  onGrant: (
    applicationID: string,
    input: {
      consent_version: string;
      display_mode: HireStoryDisplayMode;
      allowed_fields: string[];
    }
  ) => void;
  onWithdraw: (applicationID: string) => void;
}) {
  const id = useId();
  const [displayMode, setDisplayMode] = useState<HireStoryDisplayMode>('anonymous');
  const [fields, setFields] = useState<string[]>(['job_title']);
  const [agreed, setAgreed] = useState(false);
  const active = activeConsent(outcome);
  const withdrawn = outcome.consent?.withdrawn_at ? outcome.consent : null;

  function toggleField(field: string) {
    setFields((prev) =>
      prev.includes(field) ? prev.filter((f) => f !== field) : [...prev, field]
    );
  }

  return (
    <li
      className="rounded-lg border border-muted p-4"
      data-testid={`hire-story-outcome-${outcome.application_id}`}
    >
      <div className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0">
          <p className="font-semibold text-main">{outcome.job_title}</p>
          {outcome.employer && <p className="text-sm text-secondary">{outcome.employer}</p>}
          <p className="mt-1 text-xs text-secondary">Hired · verified by Stawi Hire</p>
        </div>
        {active && <span className="tag shrink-0">Consent active</span>}
      </div>

      {active ? (
        <div className="mt-4 space-y-3">
          <p
            className="text-sm text-main"
            data-testid={`hire-story-consent-active-${outcome.application_id}`}
          >
            Consent given {formatDate(active.consent_at)} (version {active.version}). You chose:{' '}
            {MODE_LABELS[active.display_mode]}; shown: {fieldsSummary(active.allowed_fields)}.
          </p>
          <div className="flex flex-wrap items-center gap-3">
            <Button
              variant="secondary"
              onClick={() => onWithdraw(outcome.application_id)}
              loading={pending}
              className="w-full sm:w-auto"
            >
              Withdraw consent
            </Button>
          </div>
          <p className="text-xs text-secondary">
            Withdrawing removes any published story at once. The consent record stays for our audit
            trail with the withdrawal time.
          </p>
        </div>
      ) : (
        <div className="mt-4 space-y-4">
          {withdrawn && (
            <p
              role="status"
              className="text-sm text-main"
              data-testid={`hire-story-withdrawn-${outcome.application_id}`}
            >
              Consent withdrawn {formatDate(withdrawn.withdrawn_at)}. Any published story has been
              removed.
            </p>
          )}

          <fieldset>
            <legend className="text-sm font-medium text-main">Name shown in your story</legend>
            <div className="mt-2 space-y-2">
              {state.display_modes.map((mode) => (
                <label
                  key={mode}
                  className="flex min-h-[44px] items-center gap-2 text-sm text-main"
                >
                  <input
                    type="radio"
                    name={`${id}-mode`}
                    value={mode}
                    checked={displayMode === mode}
                    onChange={() => setDisplayMode(mode)}
                  />
                  {MODE_LABELS[mode] ?? mode}
                </label>
              ))}
            </div>
          </fieldset>

          <fieldset>
            <legend className="text-sm font-medium text-main">What we may show</legend>
            <div className="mt-2 space-y-2">
              {state.allowed_fields.map((field) => (
                <label
                  key={field}
                  className="flex min-h-[44px] items-center gap-2 text-sm text-main"
                >
                  <input
                    type="checkbox"
                    checked={fields.includes(field)}
                    onChange={() => toggleField(field)}
                  />
                  {FIELD_LABELS[field] ?? field}
                </label>
              ))}
            </div>
            <p className="mt-1 text-xs text-secondary">
              These are the only details a published story may show besides the fact that you were
              hired.
            </p>
          </fieldset>

          <div className="rounded-md bg-surface-muted px-3 py-3">
            <p className="text-xs font-medium text-main">Consent statement</p>
            <p className="mt-1 text-sm text-secondary" data-testid="hire-story-consent-text">
              {state.consent_text}
            </p>
          </div>

          <label className="flex items-start gap-2 text-sm text-main">
            <input
              type="checkbox"
              className="mt-1"
              checked={agreed}
              onChange={(e) => setAgreed(e.target.checked)}
            />
            <span>I have read and agree to the consent statement above.</span>
          </label>

          <Button
            onClick={() =>
              onGrant(outcome.application_id, {
                consent_version: state.consent_version,
                display_mode: displayMode,
                allowed_fields: fields,
              })
            }
            disabled={!agreed}
            loading={pending}
            className="w-full sm:w-auto"
          >
            Give consent
          </Button>
        </div>
      )}
    </li>
  );
}

/**
 * Privacy & data: the seeker's explicit, withdrawable consent for a short,
 * factual hire story on verified hired outcomes only.
 */
export function SettingsHireStories() {
  const { push } = useToast();
  const qc = useQueryClient();
  const query = useQuery({
    queryKey: QUERY_KEY,
    queryFn: fetchHireStoryConsent,
    staleTime: 30_000,
  });

  const grantMutation = useMutation({
    mutationFn: ({
      applicationID,
      input,
    }: {
      applicationID: string;
      input: {
        consent_version: string;
        display_mode: HireStoryDisplayMode;
        allowed_fields: string[];
      };
    }) => grantHireStoryConsent(applicationID, input),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: QUERY_KEY });
      push('Consent saved. We will only publish the details you allowed.', 'success');
    },
    onError: () => push('We could not save your consent. Please try again.', 'error'),
  });

  const withdrawMutation = useMutation({
    mutationFn: (applicationID: string) => withdrawHireStoryConsent(applicationID),
    onSuccess: async () => {
      await qc.invalidateQueries({ queryKey: QUERY_KEY });
      push('Consent withdrawn. Any published story has been removed.', 'success');
    },
    onError: () => push('We could not withdraw your consent. Please try again.', 'error'),
  });

  const pendingApp =
    (grantMutation.isPending ? grantMutation.variables?.applicationID : undefined) ??
    (withdrawMutation.isPending ? withdrawMutation.variables : undefined);
  const pending = grantMutation.isPending || withdrawMutation.isPending;

  return (
    <Panel id="hire-stories" title="Hire stories">
      <p className="text-sm text-secondary">
        If you were hired through Stawi Hire, you can choose to share a short, factual hire story.
        We publish a story only with the written consent you give here. You choose whether your name
        is hidden, shown as initials, or shown as your first name, and whether your job title and
        employer are shown. We never publish your full name, contact details, CV, application
        message, or anything an employer wrote about you.
      </p>
      <p className="mt-2 text-sm text-secondary">
        <a className="link" href="/stories/">
          See published hire stories
        </a>
      </p>

      {query.isLoading && (
        <p className="mt-4 text-sm text-secondary">Loading your hire story consent…</p>
      )}
      {query.isError && (
        <div
          role="alert"
          className="mt-4 flex flex-wrap items-center gap-3 text-sm text-danger-ink"
        >
          <span>We could not load your hire story consent.</span>
          <button
            type="button"
            onClick={() => void query.refetch()}
            className="min-h-[44px] rounded-md border border-muted-strong px-3 py-1.5 text-sm font-medium text-main hover:bg-surface-hover"
          >
            Try again
          </button>
        </div>
      )}
      {query.data && query.data.outcomes.length === 0 && (
        <p
          role="status"
          className="mt-4 rounded-md border border-muted bg-surface-muted px-3 py-2 text-sm text-secondary"
        >
          You have no verified hire to share yet. Only a hired outcome verified by Stawi Hire can be
          shared here, and we never publish a story without your consent.
        </p>
      )}
      {query.data && query.data.outcomes.length > 0 && (
        <ul className="mt-4 space-y-4">
          {query.data.outcomes.map((outcome) => (
            <OutcomeCard
              key={outcome.application_id}
              outcome={outcome}
              state={query.data}
              pending={pending && pendingApp === outcome.application_id}
              onGrant={(applicationID, input) => grantMutation.mutate({ applicationID, input })}
              onWithdraw={(applicationID) => withdrawMutation.mutate(applicationID)}
            />
          ))}
        </ul>
      )}
    </Panel>
  );
}
