import { useEffect, useMemo, useState } from 'react';
import { authRuntime } from '@/auth/runtime';
import { OnboardingRouter } from '@/onboarding/router';
import { useCandidateProfile } from '@/hooks/useCandidateProfile';
import { Icon } from '@/components/ui/Icon';
import { getTypeMeta } from '@/constants/opportunityTypes';
import { usePreferenceChatOptional } from '@/components/preference-chat';
import { Panel } from './Panel';

// Per-kind onboarding tabs — each entry maps a kind id to the flow id
// the OnboardingRouter dispatches to. Matches the registry kinds
// (job, scholarship, tender, deal, funding) wired in Phase 1.3.
const PREFERENCE_KINDS: ReadonlyArray<{ kind: string; flow: string; label: string }> = [
  { kind: 'job', flow: 'job-onboarding-v1', label: 'Jobs' },
  { kind: 'scholarship', flow: 'scholarship-onboarding-v1', label: 'Scholarships' },
  { kind: 'tender', flow: 'tender-onboarding-v1', label: 'Tenders' },
  { kind: 'deal', flow: 'deal-onboarding-v1', label: 'Deals' },
  { kind: 'funding', flow: 'funding-onboarding-v1', label: 'Funding' },
];

export function PreferencesPanel() {
  const [active, setActive] = useState<string>(PREFERENCE_KINDS[0]!.kind);
  const [status, setStatus] = useState<'idle' | 'saving' | 'saved' | 'error'>('idle');
  const [errMsg, setErrMsg] = useState<string | null>(null);
  const [enabledKinds, setEnabledKinds] = useState<string[] | null>(null);
  const preferenceChat = usePreferenceChatOptional();

  const profileQ = useCandidateProfile();

  const pills = useMemo(() => {
    const result: { label: string }[] = [];
    const profile = profileQ.data;
    if (profile) {
      const countries = profile.preferred_countries
        ? profile.preferred_countries.split(',').filter(Boolean)
        : [];
      const languages = profile.languages ? profile.languages.split(';').filter(Boolean) : [];
      countries.forEach((c: string) => result.push({ label: c.trim() }));
      languages.forEach((l: string) => result.push({ label: l.trim() }));
    }
    return result;
  }, [profileQ.data]);

  useEffect(() => {
    let cancelled = false;
    // Gateway mounts matching under /matching/* (bare /candidates/* is no_route).
    authRuntime()
      .fetch<{ enabled_kinds?: string[] }>('/matching/candidates/match-kinds')
      .then((data) => {
        if (cancelled) return;
        setEnabledKinds(data.enabled_kinds ?? ['job', 'scholarship']);
      })
      .catch(() => {
        if (cancelled) return;
        setEnabledKinds(['job', 'scholarship']);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const visibleKinds =
    enabledKinds === null
      ? PREFERENCE_KINDS
      : PREFERENCE_KINDS.filter((k) => enabledKinds.includes(k.kind));

  // If the active tab got filtered out (e.g. flag flip while mounted),
  // snap back to the first visible kind.
  useEffect(() => {
    if (visibleKinds.length === 0) return;
    if (!visibleKinds.some((k) => k.kind === active)) {
      setActive(visibleKinds[0]!.kind);
    }
  }, [visibleKinds, active]);

  const activeEntry =
    visibleKinds.find((k) => k.kind === active) ?? visibleKinds[0] ?? PREFERENCE_KINDS[0]!;

  async function persist(kind: string, prefs: unknown) {
    setStatus('saving');
    setErrMsg(null);
    try {
      // Posts the polymorphic PreferencesUpdatedV1 envelope (Phase 7.6)
      // with just the active kind populated. The matching service merges
      // server-side; we only carry the slice the user just edited.
      await authRuntime().fetch('/matching/candidates/preferences', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ opt_ins: { [kind]: prefs } }),
      });
      setStatus('saved');
    } catch (e) {
      setStatus('error');
      setErrMsg(e instanceof Error ? e.message : "Couldn't save preferences");
    }
  }

  return (
    <Panel title="Kinds & filters" id="match-preferences">
      <p className="text-sm text-secondary">
        Opt into opportunity kinds and filters we should match. We'll only run matchers for kinds
        you've configured.
      </p>

      {preferenceChat && (
        <div className="mt-4 rounded-xl border border-muted bg-surface-muted p-4">
          <p className="text-sm font-medium text-main">Prefer to describe it?</p>
          <p className="mt-1 text-xs text-secondary">
            Chat in plain language to tweak role, region, languages, and more — same assistant as
            onboarding.
          </p>
          <button
            type="button"
            onClick={() => preferenceChat.openRefine()}
            className="mt-3 inline-flex items-center rounded-lg bg-brand px-3.5 py-2 text-sm font-medium text-white shadow-sm hover:bg-brand-deep"
          >
            Open preference chat
          </button>
        </div>
      )}

      {pills.length > 0 && (
        <div className="mt-3 flex flex-wrap gap-1.5">
          {pills.map((pill, i) => (
            <span
              key={i}
              className="inline-flex items-center gap-1 rounded-full bg-surface-muted px-2.5 py-0.5 text-xs text-main"
            >
              {pill.label}
            </span>
          ))}
        </div>
      )}

      <nav
        className="mt-4 flex flex-wrap gap-1 border-b border-muted"
        role="tablist"
        aria-label="Opportunity kinds"
      >
        {visibleKinds.map(({ kind, label }) => {
          const on = active === kind;
          const meta = getTypeMeta(kind);
          return (
            <button
              key={kind}
              type="button"
              role="tab"
              aria-selected={on}
              className={`inline-flex items-center gap-1.5 px-4 py-2 text-sm font-medium transition-colors ${
                on
                  ? 'border-b-2 border-brand text-main'
                  : 'border-b-2 border-transparent text-secondary hover:text-main'
              }`}
              onClick={() => {
                setActive(kind);
                setStatus('idle');
                setErrMsg(null);
              }}
            >
              {meta && <Icon name={meta.iconName} size={14} />}
              {label}
            </button>
          );
        })}
      </nav>
      <div className="mt-6">
        <OnboardingRouter
          flowId={activeEntry.flow}
          onSubmit={(prefs) => void persist(activeEntry.kind, prefs)}
        />
      </div>
      {status === 'saving' && <p className="mt-3 text-sm text-secondary">Saving…</p>}
      {status === 'saved' && <p className="mt-3 text-sm text-success-ink">Preferences saved.</p>}
      {status === 'error' && (
        <p className="mt-3 text-sm text-danger-ink" role="alert">
          {errMsg ?? "Couldn't save preferences."}
        </p>
      )}
    </Panel>
  );
}
