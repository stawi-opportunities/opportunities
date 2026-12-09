/**
 * Meta-style sticky side chat for opportunity detail pages.
 * Visible as a right rail on xl+; on smaller screens a FAB opens a slide-over.
 *
 * One shared conversation across all job listings (not per-job sessions).
 * The listing in view is ephemeral context: it is sent with a turn but never
 * stored. A job enters the history only when the seeker writes about it while
 * it is open, as a compact reference on that turn; browsing away without
 * writing leaves nothing behind.
 */

import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type ChangeEvent,
  type FormEvent,
  type KeyboardEvent,
} from 'react';
import {
  chatErrorMessage,
  fetchOnboardingDraft,
  sendMeChat,
  type OnboardingChatFields,
} from '@/api/candidates';
import { uploadCV } from '@/api/profile';
import type { OpportunitySnapshot } from '@/types/snapshot';
import { profileToChatFields } from '@/components/preference-chat/mapFields';
import {
  OpportunityChatCard,
  opportunityCardFromSnap,
  type OpportunityChatCardData,
} from '@/components/chat/OpportunityChatCard';
import { JobContextBar, JobRefLabel } from '@/components/chat/JobContextBar';
import {
  appendEngagedTurn,
  historyForApi,
  jobRefFromSnap,
  loadOpportunityChat,
  saveOpportunityChat,
  startsJobRun,
  type OpportunityChatMessage,
  type OpportunityChatStore,
} from '@/components/chat/opportunityChatStorage';
import { useCandidateProfile } from '@/hooks/useCandidateProfile';
import { useAuth } from '@/providers/AuthProvider';
import { displayUserContent } from '@/utils/chatDisplay';

function locationLine(snap: OpportunitySnapshot): string {
  const parts = [
    snap.anchor_location?.city,
    snap.anchor_location?.region,
    snap.anchor_location?.country,
  ].filter(Boolean);
  if (parts.length) return parts.join(', ');
  if (snap.remote) return 'Remote';
  return '';
}

function buildWelcome(snap: OpportunitySnapshot): string {
  const where = locationLine(snap);
  return (
    `You're viewing **${snap.title}**` +
    (snap.issuing_entity?.trim() ? ` at ${snap.issuing_entity.trim()}` : '') +
    (where ? ` (${where})` : '') +
    `. Ask anything about this opportunity, your fit, or how to tailor your search. ` +
    `Upload a resume for more personalized guidance.`
  ).replace(/\*\*/g, '');
}

function cvFilenameFromContent(content: string): string | null {
  const attached = content.match(/^Attached CV:\s*(.+)$/i);
  if (attached?.[1]) return attached[1].trim();
  if (/\.(pdf|docx?|txt|rtf)$/i.test(content) && content.length < 160 && !content.includes('\n')) {
    return content.trim();
  }
  return null;
}

async function readTextFile(file: File): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result ?? ''));
    reader.onerror = () => reject(reader.error ?? new Error('read failed'));
    reader.readAsText(file);
  });
}

function isPlainTextCV(file: File): boolean {
  const n = file.name.toLowerCase();
  return (
    n.endsWith('.txt') || n.endsWith('.md') || n.endsWith('.text') || file.type.startsWith('text/')
  );
}

function PetalMark() {
  return (
    <div className="relative flex h-8 w-8 items-center justify-center" aria-hidden>
      <svg width="28" height="28" viewBox="0 0 64 64" className="drop-shadow-sm">
        {[0, 45, 90, 135, 180, 225, 270, 315].map((deg) => (
          <ellipse
            key={deg}
            cx="32"
            cy="18"
            rx="7"
            ry="12"
            fill="url(#sidePetal)"
            transform={`rotate(${deg} 32 32)`}
            opacity="0.92"
          />
        ))}
        <defs>
          <linearGradient id="sidePetal" x1="0" y1="0" x2="1" y2="1">
            <stop offset="0%" style={{ stopColor: 'rgb(var(--sw-brand-tint))' }} />
            <stop offset="55%" style={{ stopColor: 'rgb(var(--sw-brand))' }} />
            <stop offset="100%" style={{ stopColor: 'rgb(var(--sw-brand-deep))' }} />
          </linearGradient>
        </defs>
      </svg>
    </div>
  );
}

function SendSpinner() {
  return (
    <svg className="h-9 w-9 animate-spin" viewBox="0 0 40 40" fill="none" aria-hidden>
      <circle cx="20" cy="20" r="14" className="stroke-brand-tint" strokeWidth="3" />
      <path
        d="M20 6a14 14 0 0 1 14 14"
        className="stroke-brand"
        strokeWidth="3"
        strokeLinecap="round"
      />
    </svg>
  );
}

export function OpportunitySideChat({ snap }: { snap: OpportunitySnapshot }) {
  const { state, hasSession, login } = useAuth();
  const profileQ = useCandidateProfile();
  const [messages, setMessages] = useState<OpportunityChatMessage[]>([]);
  const [fields, setFields] = useState<OnboardingChatFields>({});
  const [input, setInput] = useState('');
  const [sending, setSending] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [hydrated, setHydrated] = useState(false);
  const bottomRef = useRef<HTMLDivElement>(null);
  const fileRef = useRef<HTMLInputElement>(null);
  const inputRef = useRef<HTMLInputElement>(null);
  const storeRef = useRef<OpportunityChatStore>({
    messages: [],
    fields: {},
    jobs: [],
    updated_at: '',
  });

  const card: OpportunityChatCardData = opportunityCardFromSnap(snap);
  const jobInView = jobRefFromSnap(snap);

  // Restore the shared transcript once per listing. Viewing a listing adds
  // nothing to it: the job is shown as context above the composer instead.
  useEffect(() => {
    let cancelled = false;
    (async () => {
      const draft = await fetchOnboardingDraft();
      if (cancelled) return;
      const seeded = profileToChatFields(profileQ.data, draft.fields);
      const stored = loadOpportunityChat();
      const baseFields = { ...(stored?.fields ?? {}), ...seeded };
      storeRef.current = {
        messages: stored?.messages ?? [],
        fields: baseFields,
        jobs: stored?.jobs ?? [],
        updated_at: stored?.updated_at ?? '',
      };
      setFields(baseFields);
      setMessages(storeRef.current.messages);
      setHydrated(true);
    })();
    return () => {
      cancelled = true;
    };
    // Depend on snap identity + profile seed, not every field.
  }, [snap.id, snap.slug, profileQ.data]);

  function commit(next: OpportunityChatStore) {
    storeRef.current = next;
    setMessages(next.messages);
    setFields(next.fields);
    saveOpportunityChat(next);
  }

  useEffect(() => {
    bottomRef.current?.scrollIntoView?.({ behavior: 'smooth' });
  }, [messages, sending]);

  const runTurn = useCallback(
    async (opts: { message: string; cv_text?: string; cv_filename?: string; display?: string }) => {
      const raw = opts.message.trim();
      const hasCv = Boolean(opts.cv_text?.trim());
      if ((!raw && !hasCv) || sending || !hydrated) return;

      const display = displayUserContent(
        opts.display || raw || (opts.cv_filename ? `Attached CV: ${opts.cv_filename}` : '…')
      );
      const apiMessage = hasCv ? raw || `I've attached my CV (${opts.cv_filename}).` : raw;

      setSending(true);
      setError(null);
      const history = historyForApi(storeRef.current.messages);
      // Sending while a listing is open engages it; a CV upload does not.
      const job = hasCv ? undefined : jobInView;
      setMessages((prev) => [...prev, { role: 'user', content: display, ...(job ? { job } : {}) }]);
      setInput('');

      try {
        const res = await sendMeChat({
          message: apiMessage,
          history,
          draft: fields,
          cv_text: opts.cv_text,
          cv_filename: opts.cv_filename,
          context: 'opportunity',
          opportunity: {
            id: snap.id,
            slug: snap.slug,
            title: snap.title,
            issuing_entity: snap.issuing_entity,
            location: locationLine(snap),
            description:
              typeof snap.description === 'string' ? snap.description.slice(0, 4000) : '',
            kind: snap.kind,
            apply_url: snap.apply_url ?? undefined,
          },
        });
        commit(
          appendEngagedTurn(storeRef.current, {
            user: display,
            reply: res.reply,
            job,
            fields: res.fields,
          })
        );
      } catch (e) {
        const honest = chatErrorMessage(e);
        setError(honest);
        // A failed turn is shown but not kept: nothing was processed.
        setMessages((prev) => [...prev, { role: 'assistant' as const, content: honest }]);
      } finally {
        setSending(false);
        inputRef.current?.focus();
      }
    },
    [fields, sending, hydrated, snap, jobInView]
  );

  async function onPickCV(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setSending(true);
    setError(null);
    try {
      let text = '';
      if (isPlainTextCV(file)) {
        text = await readTextFile(file);
      } else {
        const up = await uploadCV(file);
        text = up.extracted_text ?? '';
        if (!text.trim()) throw new Error('Could not read that file. Try PDF, DOCX, or TXT.');
        if (up.placement_ready) {
          commit(
            appendEngagedTurn(storeRef.current, {
              user: `Attached CV: ${file.name}`,
              reply:
                'Your CV is processed and your profile is ready for matching. What would you like to know about this role?',
            })
          );
          setSending(false);
          return;
        }
      }
      if (text.trim().length < 40) throw new Error('That file looks empty.');
      await runTurn({
        message: `I've attached my CV (${file.name}) while reviewing ${snap.title}.`,
        cv_text: text.trim(),
        cv_filename: file.name,
        display: `Attached CV: ${file.name}`,
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : 'CV upload failed');
      setSending(false);
    }
  }

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    void runTurn({ message: input });
  }

  function onKeyDown(e: KeyboardEvent<HTMLInputElement>) {
    if (e.key === 'Enter') {
      e.preventDefault();
      void runTurn({ message: input });
    }
  }

  const needsAuth = !hasSession && state === 'unauthenticated';

  const panel = (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-col items-center gap-2 px-5 pb-3 pt-5">
        <PetalMark />
        <p className="max-w-[17.5rem] text-center text-xs leading-relaxed text-secondary">
          Ask what the job involves, whether you fit, or how to apply. Answers come from the listing
          and your profile.
        </p>
      </div>

      <div
        className="min-h-0 flex-1 space-y-4 overflow-y-auto bg-surface px-5 py-4"
        role="log"
        aria-live="polite"
        aria-label="Opportunity assistant"
      >
        {!hydrated && <p className="text-center text-sm text-secondary">Loading conversation…</p>}
        {hydrated && messages.length === 0 && (
          <div className="space-y-3">
            <div className="whitespace-pre-wrap text-sm leading-[1.65] text-main">
              {buildWelcome(snap)}
            </div>
            <OpportunityChatCard card={card} />
          </div>
        )}
        {messages.map((m, i) => {
          if (m.role === 'user') {
            const text = displayUserContent(m.content);
            const cvName = cvFilenameFromContent(text);
            return (
              <div key={`u-${i}`} className="flex flex-col items-end">
                {m.job && startsJobRun(messages, i) ? <JobRefLabel job={m.job} /> : null}
                <div
                  className={`max-w-[90%] rounded-xl bg-surface-muted px-3.5 py-2 text-sm leading-relaxed text-main ${
                    text.includes('\n') ? 'whitespace-pre-wrap' : ''
                  } ${cvName ? 'font-medium' : ''}`}
                >
                  {cvName ?? text}
                </div>
              </div>
            );
          }
          return (
            <div key={`a-${i}`} className="space-y-3">
              <div className="whitespace-pre-wrap text-sm leading-[1.65] text-main">
                {m.content}
              </div>
              {m.card ? <OpportunityChatCard card={m.card} /> : null}
            </div>
          );
        })}
        {sending && (
          <div className="flex items-center gap-2 text-sm text-secondary">
            <SendSpinner />
            <span className="sr-only">Thinking</span>
          </div>
        )}
        <div ref={bottomRef} />
      </div>

      <div className="shrink-0 border-t border-muted bg-surface-muted/50 px-4 pb-4 pt-3">
        {error && (
          <p className="mb-2 text-center text-xs text-danger-ink" role="alert">
            {error}
          </p>
        )}
        {!needsAuth && (
          <JobContextBar
            job={jobInView}
            disabled={sending || !hydrated}
            onAction={(message) => void runTurn({ message })}
          />
        )}
        {needsAuth ? (
          <button
            type="button"
            onClick={() => {
              void login();
            }}
            className="flex w-full items-center justify-center rounded-full border border-brand bg-brand px-4 py-2.5 text-sm font-medium text-white"
          >
            Chat
          </button>
        ) : (
          <form
            onSubmit={onSubmit}
            className="flex items-center gap-1.5 rounded-full border border-muted-strong bg-surface px-2 py-1.5 shadow-sm outline-none"
          >
            <input
              ref={fileRef}
              type="file"
              accept=".pdf,.doc,.docx,.txt,.rtf,.md,text/plain,application/pdf,application/msword"
              className="hidden"
              onChange={(e) => void onPickCV(e)}
            />
            <button
              type="button"
              onClick={() => fileRef.current?.click()}
              disabled={sending}
              className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full text-secondary hover:bg-surface-hover hover:text-brand-ink disabled:opacity-40"
              aria-label="Upload resume"
              title="Upload resume"
            >
              <svg width="18" height="18" viewBox="0 0 24 24" fill="none" aria-hidden>
                <path
                  d="M21.44 11.05l-8.49 8.49a5.25 5.25 0 01-7.42-7.42l9.19-9.19a3.5 3.5 0 014.95 4.95l-9.2 9.19a1.75 1.75 0 01-2.47-2.47l8.49-8.48"
                  stroke="currentColor"
                  strokeWidth="1.75"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                />
              </svg>
            </button>
            <input
              ref={inputRef}
              type="text"
              value={input}
              onChange={(e) => setInput(e.target.value)}
              onKeyDown={onKeyDown}
              placeholder="Ask a question…"
              disabled={sending}
              className="preference-chat-input min-w-0 flex-1 border-0 bg-transparent py-2 text-sm text-main placeholder:text-secondary shadow-none outline-none ring-0 focus:border-transparent focus:outline-none focus:ring-0 focus:shadow-none focus-visible:outline-none focus-visible:ring-0"
              aria-label="Ask a question about this opportunity"
            />
            {sending ? (
              <span className="flex h-9 w-9 items-center justify-center rounded-full bg-info-soft">
                <SendSpinner />
              </span>
            ) : (
              <button
                type="submit"
                disabled={!input.trim()}
                className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full bg-brand text-white disabled:bg-surface-hover disabled:text-secondary"
                aria-label="Send"
              >
                <svg width="16" height="16" viewBox="0 0 24 24" fill="none" aria-hidden>
                  <path
                    d="M12 19V5M5 12l7-7 7 7"
                    stroke="currentColor"
                    strokeWidth="2"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  />
                </svg>
              </button>
            )}
          </form>
        )}
      </div>
    </div>
  );

  // Rendered inside the job page's "Ask about this job" sheet.
  return panel;
}
