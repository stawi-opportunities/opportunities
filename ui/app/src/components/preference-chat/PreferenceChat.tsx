/**
 * PreferenceChat — shared Meta-style preference / intake chat.
 *
 * Embeddable on onboarding, dashboard refine, and opportunity pages.
 * All turns go through POST /me/chat (sendMeChat).
 *
 * Intake (onboarding): proactive — seed an assistant opening that asks for
 * the next missing required field so the seeker never has to invent the agenda.
 * Refine / job listing: user may initiate (landing or soft welcome).
 *
 * Thread: progress header, right user pills, left assistant prose,
 *          slim sticky "Ask a question…" bar.
 */

import {
  useEffect,
  useRef,
  useState,
  type ChangeEvent,
  type FormEvent,
  type KeyboardEvent,
} from 'react';
import {
  chatErrorMessage,
  sendMeChat,
  type OnboardingChatFieldStatus,
  type OnboardingChatFields,
  type OnboardingChatMessage,
} from '@/api/candidates';
import { uploadCV } from '@/api/profile';
import { intakeOpeningReply, missingChatFields } from '@/onboarding/chatHeuristic';
import type { PlanId } from '@/utils/plans';
import { displayUserContent, filterPlacementMessages } from '@/utils/chatDisplay';
import { FIELD_LABELS } from './mapFields';

export type PreferenceChatMode = 'intake' | 'refine';

export interface PreferenceChatProps {
  mode?: PreferenceChatMode;
  initialFields?: OnboardingChatFields;
  initialMessages?: OnboardingChatMessage[];
  welcome?: string;
  userName?: string;
  className?: string;
  minHeightClass?: string;
  onFieldsChange?: (
    fields: OnboardingChatFields,
    meta: {
      ready: boolean;
      missing: string[];
      messages: OnboardingChatMessage[];
      field_status?: Record<string, OnboardingChatFieldStatus>;
    }
  ) => void;
  onComplete?: (
    fields: OnboardingChatFields,
    meta?: { messages: OnboardingChatMessage[] }
  ) => void | Promise<void>;
  persistDraft?: boolean;
  plan?: PlanId;
  /** CV already stored server-side — never re-require upload for capabilities. */
  cvOnFile?: boolean;
  showCompleteAction?: boolean;
  completeLabel?: string;
  compact?: boolean;
}

const REQUIRED_KEYS = [
  'target_job_title',
  'capabilities',
  'job_types',
  'salary_expectation',
  'preferred_countries',
  'experience_level',
] as const;

const STARTERS: Record<
  PreferenceChatMode,
  { label: string; text: string; icon: 'doc' | 'map' | 'brief' | 'pay' }[]
> = {
  intake: [
    {
      label: 'Describe the role I want',
      text: "I'm a senior software engineer looking for full-time remote roles. Salary USD 90k–120k. Opportunities from Kenya and Nigeria.",
      icon: 'brief',
    },
    {
      label: 'Jobs in my country',
      text: 'What full-time opportunities are available in my country? I am mid-level and prefer English posts.',
      icon: 'map',
    },
    {
      label: 'Help me find suitable roles',
      text: 'Help me find suitable roles that match my experience. I will attach my CV.',
      icon: 'doc',
    },
  ],
  refine: [
    { label: 'Change role', text: 'Update my target role to ', icon: 'brief' },
    { label: 'Salary', text: 'Update salary expectations to ', icon: 'pay' },
    { label: 'Countries', text: 'Source opportunities from these countries: ', icon: 'map' },
  ],
};

function landingTitle(name?: string, mode?: PreferenceChatMode): string {
  const n = name?.trim();
  if (mode === 'refine') {
    return n ? `Hi ${n}, what should we update?` : 'What should we update?';
  }
  return n
    ? `Hi ${n}, let's start your opportunity journey`
    : "Let's start your opportunity journey";
}

function ChipIcon({ kind }: { kind: 'doc' | 'map' | 'brief' | 'pay' }) {
  const common = {
    width: 16,
    height: 16,
    viewBox: '0 0 24 24',
    fill: 'none',
    stroke: 'currentColor',
    strokeWidth: 1.75,
    strokeLinecap: 'round' as const,
    strokeLinejoin: 'round' as const,
    'aria-hidden': true as const,
  };
  if (kind === 'doc') {
    return (
      <svg {...common}>
        <path d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z" />
        <path d="M14 2v6h6M8 13h8M8 17h5" />
      </svg>
    );
  }
  if (kind === 'map') {
    return (
      <svg {...common}>
        <path d="M12 21s7-4.5 7-11a7 7 0 1 0-14 0c0 6.5 7 11 7 11z" />
        <circle cx="12" cy="10" r="2.5" />
      </svg>
    );
  }
  if (kind === 'pay') {
    return (
      <svg {...common}>
        <rect x="2" y="5" width="20" height="14" rx="2" />
        <path d="M2 10h20" />
      </svg>
    );
  }
  return (
    <svg {...common}>
      <rect x="3" y="7" width="18" height="13" rx="2" />
      <path d="M8 7V5a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2" />
    </svg>
  );
}

function PetalMark({ size = 'lg' }: { size?: 'sm' | 'lg' }) {
  const px = size === 'sm' ? 36 : 56;
  return (
    <div
      className={`relative flex items-center justify-center ${size === 'sm' ? 'h-9 w-9' : 'mb-6 h-16 w-16'}`}
      aria-hidden
    >
      <div
        className={`absolute inset-0 rounded-full bg-gradient-to-br from-info-soft/40 via-info-soft/30 to-transparent blur-2xl ${size === 'sm' ? 'scale-125' : ''}`}
      />
      <svg width={px} height={px} viewBox="0 0 64 64" className="relative drop-shadow-sm">
        {[0, 45, 90, 135, 180, 225, 270, 315].map((deg) => (
          <ellipse
            key={deg}
            cx="32"
            cy="18"
            rx="7"
            ry="12"
            fill="url(#petalGrad)"
            transform={`rotate(${deg} 32 32)`}
            opacity="0.92"
          />
        ))}
        <defs>
          <linearGradient id="petalGrad" x1="0" y1="0" x2="1" y2="1">
            <stop offset="0%" style={{ stopColor: 'rgb(var(--sw-brand-tint))' }} />
            <stop offset="55%" style={{ stopColor: 'rgb(var(--sw-brand))' }} />
            <stop offset="100%" style={{ stopColor: 'rgb(var(--sw-brand-deep))' }} />
          </linearGradient>
        </defs>
      </svg>
    </div>
  );
}

function SendSpinner({ className = 'h-10 w-10' }: { className?: string }) {
  return (
    <svg className={`animate-spin ${className}`} viewBox="0 0 40 40" fill="none" aria-hidden>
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

function missingPlaceholder(missing: string[], mode: PreferenceChatMode): string {
  if (mode === 'refine' && missing.length === 0) {
    return 'Ask a question…';
  }
  const first = missing[0];
  switch (first) {
    case 'target_job_title':
      return 'What role should we match you to?';
    case 'capabilities':
      return 'Upload your resume, or describe your experience…';
    case 'job_types':
      return 'Full-time, contract, or other job types?';
    case 'salary_expectation':
      return 'What are your salary expectations?';
    case 'preferred_countries':
      return 'Which countries for opportunities?';
    case 'experience_level':
      return 'Entry, junior, mid, senior, lead, or executive?';
    default:
      return 'Ask a question…';
  }
}

/** Detect CV attachment messages for compact filename chips. */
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

function valueForRequired(
  key: (typeof REQUIRED_KEYS)[number],
  fields: OnboardingChatFields,
  status?: OnboardingChatFieldStatus
): string {
  if (status?.value) return status.value;
  switch (key) {
    case 'target_job_title':
      return fields.target_job_title?.trim() || '';
    case 'capabilities': {
      const t = fields.extra_info?.trim() ?? '';
      if (!t) return '';
      const low = t.toLowerCase();
      if (
        t.length >= 80 ||
        low.includes('cv on file') ||
        low.includes('uploaded cv') ||
        low.includes('resume document stored')
      ) {
        return 'CV provided';
      }
      return '';
    }
    case 'job_types':
      return fields.job_types?.join(', ') || '';
    case 'salary_expectation': {
      if (fields.salary_min == null && fields.salary_max == null) return '';
      const cur = fields.currency || 'USD';
      const lo = fields.salary_min ?? fields.salary_max;
      const hi = fields.salary_max ?? fields.salary_min;
      return lo === hi ? `${cur} ${lo}` : `${cur} ${lo}–${hi}`;
    }
    case 'preferred_countries':
      return fields.preferred_countries?.join(', ') || fields.country || '';
    case 'experience_level':
      return fields.experience_level || '';
    default:
      return '';
  }
}

function applyCvOnFile(
  f: OnboardingChatFields,
  onFile: boolean
): { fields: OnboardingChatFields; missing: string[]; ready: boolean } {
  let fields = f;
  if (onFile && !f.extra_info?.trim()) {
    fields = {
      ...f,
      extra_info:
        'Uploaded CV on file. Resume document stored for matching (experience, education, skills).',
    };
  }
  let missing = missingChatFields(fields);
  if (onFile) {
    missing = missing.filter((k) => k !== 'capabilities');
  }
  return { fields, missing, ready: missing.length === 0 };
}

export function PreferenceChat({
  mode = 'intake',
  initialFields = {},
  initialMessages,
  welcome,
  userName,
  className = '',
  minHeightClass: _minHeightClass = 'min-h-[32rem]',
  onFieldsChange,
  onComplete,
  showCompleteAction = true,
  completeLabel,
  cvOnFile = false,
  compact: _compact = false,
}: PreferenceChatProps) {
  void _minHeightClass;
  void _compact;
  const greeting = welcome ?? landingTitle(userName, mode);
  const seed = applyCvOnFile(initialFields, cvOnFile);

  /** Intake starts with an agent-led opening; refine waits for the user. */
  function proactiveIntakeMessages(f: OnboardingChatFields): OnboardingChatMessage[] {
    return [{ role: 'assistant', content: intakeOpeningReply(f) }];
  }

  const [messages, setMessages] = useState<OnboardingChatMessage[]>(() => {
    if (initialMessages?.length) return filterPlacementMessages(initialMessages);
    if (mode === 'intake') return proactiveIntakeMessages(seed.fields);
    return [];
  });
  const [fields, setFields] = useState<OnboardingChatFields>(seed.fields);
  const [missing, setMissing] = useState<string[]>(() => seed.missing);
  const [fieldStatus, setFieldStatus] = useState<
    Record<string, OnboardingChatFieldStatus> | undefined
  >();
  const [ready, setReady] = useState(() => seed.ready);
  const [input, setInput] = useState('');
  const [sending, setSending] = useState(false);
  const [completing, setCompleting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [touched, setTouched] = useState(false);
  const [pendingCV, setPendingCV] = useState<{ name: string; text: string } | null>(null);
  const [cvBusy, setCvBusy] = useState(false);
  const [showDetails, setShowDetails] = useState(false);
  const [waitingText, setWaitingText] = useState<string | null>(null);
  const [placementSummary, setPlacementSummary] = useState<string | null>(null);
  const bottomRef = useRef<HTMLDivElement>(null);
  const textareaRef = useRef<HTMLTextAreaElement>(null);
  const fileRef = useRef<HTMLInputElement>(null);
  const seededRef = useRef(false);
  /** Persist the proactive opening once so refresh resumes the thread. */
  const openingPersistedRef = useRef(false);
  /** Intake: fire onComplete at most once when the profile becomes ready. */
  const autoCompletedRef = useRef(false);

  // Hydrate once from parent (server draft / profile) so past turns resume.
  useEffect(() => {
    if (seededRef.current) return;
    const hasFields = Object.values(initialFields).some((v) =>
      Array.isArray(v) ? v.length > 0 : Boolean(v)
    );
    const hasMsgs = Boolean(initialMessages?.length);
    // Intake is always proactive: no need to wait for a user-first message.
    // Refine still waits for parent draft when both fields and messages are empty.
    if (mode !== 'intake' && !hasFields && !hasMsgs && !cvOnFile) return;
    seededRef.current = true;
    if (hasFields || cvOnFile) {
      const next = applyCvOnFile(initialFields, cvOnFile);
      setFields(next.fields);
      setMissing(next.missing);
      setReady(next.ready);
      // If we only had a cold opening (no server history), re-ground the ask
      // on hydrated fields (e.g. CV already on file → skip capabilities).
      if (mode === 'intake' && !hasMsgs) {
        setMessages(proactiveIntakeMessages(next.fields));
      }
    }
    if (hasMsgs && initialMessages?.length) {
      setMessages(filterPlacementMessages(initialMessages));
    } else if (mode === 'intake' && !hasMsgs) {
      // Ensure thread is agent-led even when fields stay empty.
      setMessages((prev) => (prev.length > 0 ? prev : proactiveIntakeMessages(seed.fields)));
    }
  }, [initialFields, initialMessages, cvOnFile, mode]);

  // If messages arrive after mount (async draft fetch), adopt them when we
  // still have only a local proactive opening — do not clobber real history
  // or an in-progress send.
  useEffect(() => {
    if (sending) return;
    if (!initialMessages?.length) return;
    setMessages((prev) => {
      const onlyLocalOpening =
        prev.length === 1 && prev[0]?.role === 'assistant' && !prev.some((m) => m.role === 'user');
      if (prev.length > 0 && !onlyLocalOpening) return prev;
      return filterPlacementMessages(initialMessages);
    });
  }, [initialMessages, sending]);

  // Persist intake opening so a refresh restores the agent-led thread.
  useEffect(() => {
    if (mode !== 'intake') return;
    if (openingPersistedRef.current) return;
    if (messages.length !== 1 || messages[0]?.role !== 'assistant') return;
    if (initialMessages?.length) {
      openingPersistedRef.current = true;
      return;
    }
    openingPersistedRef.current = true;
    onFieldsChange?.(fields, {
      ready,
      missing,
      messages,
      field_status: fieldStatus,
    });
    // Fire once for empty-thread opening (openingPersistedRef guards re-entry).
  }, [
    mode,
    messages,
    fields,
    ready,
    missing,
    fieldStatus,
    initialMessages?.length,
    onFieldsChange,
  ]);

  useEffect(() => {
    bottomRef.current?.scrollIntoView?.({ behavior: 'smooth' });
  }, [messages, sending]);

  // Any prior transcript (user or assistant) restores the thread — never
  // drop back to the landing screen after the seeker has progressed.
  const hasConversation = messages.length > 0;
  const ctaLabel = completeLabel ?? (mode === 'intake' ? 'Continue to subscribe' : 'Apply updates');

  const doneCount = REQUIRED_KEYS.filter((k) => {
    if (fieldStatus?.[k]) return fieldStatus[k]!.ok;
    return !missing.includes(k) && Boolean(valueForRequired(k, fields));
  }).length;

  async function runTurn(opts: {
    message: string;
    cv_text?: string;
    cv_filename?: string;
    display?: string;
  }) {
    const message = opts.message.trim();
    const hasStructured = Boolean(opts.cv_text?.trim());
    if ((!message && !hasStructured) || sending) return;

    setSending(true);
    setError(null);
    setTouched(true);
    const history = messages.filter((m) => m.role === 'user' || m.role === 'assistant');
    const display = displayUserContent(
      opts.display || message || (opts.cv_filename ? `Attached CV: ${opts.cv_filename}` : '…')
    );
    setWaitingText(display);
    setMessages((prev) => [...prev, { role: 'user', content: display }]);
    setInput('');
    try {
      const res = await sendMeChat({
        message: message || display,
        history,
        draft: fields,
        cv_text: opts.cv_text,
        cv_filename: opts.cv_filename,
        context: 'placement',
      });
      let nextFields = res.fields;
      if (cvOnFile && !nextFields.extra_info?.trim()) {
        nextFields = applyCvOnFile(nextFields, true).fields;
      }
      // Server (chat-agent) owns readiness — do not re-gate with client heuristics.
      const isReady = Boolean(res.ready);
      let miss = Array.isArray(res.missing) ? [...res.missing] : [];
      if (cvOnFile) miss = miss.filter((k) => k !== 'capabilities');
      if (isReady) miss = [];
      setFields(nextFields);
      setMissing(miss);
      setReady(isReady);
      setFieldStatus(res.field_status);
      if (res.placement_summary?.trim()) {
        setPlacementSummary(res.placement_summary.trim());
      }
      // Prefer full server transcript; never shrink history to a single turn
      // (local fallback used to return only the last pair). Always strip any
      // legacy job-view chrome from user bubbles.
      const appended: OnboardingChatMessage[] = [
        ...history,
        { role: 'user', content: display },
        { role: 'assistant', content: res.reply },
      ];
      // Prefer server transcript for history length, but always surface the
      // composed `reply` on the last assistant turn (matching rewrites false
      // "profile complete" claims when required fields are still missing).
      let nextMsgs: OnboardingChatMessage[] =
        res.messages && res.messages.length >= appended.length ? res.messages : appended;
      nextMsgs = filterPlacementMessages(nextMsgs).map((m) =>
        m.role === 'user' ? { ...m, content: displayUserContent(m.content) } : m
      );
      if (res.reply?.trim()) {
        let patched = false;
        for (let i = nextMsgs.length - 1; i >= 0; i--) {
          if (nextMsgs[i]?.role === 'assistant') {
            nextMsgs = nextMsgs.map((m, idx) => (idx === i ? { ...m, content: res.reply } : m));
            patched = true;
            break;
          }
        }
        if (!patched) {
          nextMsgs = [...nextMsgs, { role: 'assistant', content: res.reply }];
        }
      }
      setMessages(nextMsgs);
      onFieldsChange?.(nextFields, {
        ready: isReady,
        missing: miss,
        messages: nextMsgs,
        field_status: res.field_status,
      });

      // Intake: auto-advance to paywall as soon as required fields are complete
      // (button remains as a manual fallback via handleComplete).
      if (mode === 'intake' && isReady && onComplete && !autoCompletedRef.current) {
        autoCompletedRef.current = true;
        await onComplete(nextFields, { messages: nextMsgs });
      }
    } catch (e) {
      const honest = chatErrorMessage(e);
      setError(honest);
      // Honest assistant bubble: do not invent a successful guided reply.
      setMessages((prev) => [
        ...prev,
        {
          role: 'assistant',
          content: honest,
        },
      ]);
    } finally {
      setSending(false);
      setWaitingText(null);
      setPendingCV(null);
      textareaRef.current?.focus();
    }
  }

  function onSubmit(e: FormEvent) {
    e.preventDefault();
    void runTurn({
      message: input,
      cv_text: pendingCV?.text,
      cv_filename: pendingCV?.name,
    });
  }

  function onKeyDown(e: KeyboardEvent<HTMLTextAreaElement>) {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      void runTurn({
        message: input,
        cv_text: pendingCV?.text,
        cv_filename: pendingCV?.name,
      });
    }
  }

  async function onPickCV(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setCvBusy(true);
    setError(null);
    try {
      let text = '';
      if (isPlainTextCV(file)) {
        text = await readTextFile(file);
      } else {
        const up = await uploadCV(file);
        text = up.extracted_text ?? '';
        if (!text.trim()) {
          throw new Error(
            'Could not read text from that file. Try PDF/DOCX/TXT, or paste your CV.'
          );
        }
        if (up.placement_ready) {
          const next = applyCvOnFile(fields, true);
          setFields(next.fields);
          setMissing(next.missing);
          setReady(true);
          setPendingCV(null);
          setPlacementSummary(up.placement_summary ?? null);
          const nextMsgs: OnboardingChatMessage[] = [
            ...messages,
            {
              role: 'assistant',
              content: 'Great — your CV is processed and your profile is ready for matching.',
            },
          ];
          setMessages(nextMsgs);
          onFieldsChange?.(next.fields, {
            ready: true,
            missing: [],
            messages: nextMsgs,
          });
          if (mode === 'intake' && onComplete && !autoCompletedRef.current && next.ready) {
            autoCompletedRef.current = true;
            void onComplete(next.fields, { messages: nextMsgs });
          }
          setCvBusy(false);
          return;
        }
      }
      if (text.trim().length < 40) {
        throw new Error('That file looks empty. Paste your CV or try another file.');
      }
      setPendingCV({ name: file.name, text: text.trim() });
      await runTurn({
        message: input.trim() || `I've attached my CV (${file.name}).`,
        cv_text: text.trim(),
        cv_filename: file.name,
        display: `Attached CV: ${file.name}`,
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : 'CV upload failed');
    } finally {
      setCvBusy(false);
    }
  }

  async function handleComplete() {
    if (!onComplete || completing) return;
    if (mode === 'intake' && !ready) return;
    if (mode === 'refine' && !fields.target_job_title?.trim() && !touched) return;
    setCompleting(true);
    setError(null);
    try {
      await onComplete(fields, { messages });
    } catch (e) {
      setError(e instanceof Error && e.message ? e.message : 'Could not save preferences');
    } finally {
      setCompleting(false);
    }
  }

  const canComplete =
    mode === 'intake'
      ? ready
      : Boolean(fields.target_job_title?.trim()) || (touched && Object.keys(fields).length > 0);

  const canSend = Boolean(input.trim() || pendingCV) && !sending && !completing && !cvBusy;
  const starters = STARTERS[mode];
  const isWaiting = sending || cvBusy;

  const sendControl = isWaiting ? (
    <button
      type="button"
      disabled
      className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-info-soft shadow-sm"
      aria-label="Waiting for response"
      aria-busy="true"
    >
      <SendSpinner />
    </button>
  ) : (
    <button
      type="submit"
      disabled={!canSend}
      className="flex h-10 w-10 shrink-0 items-center justify-center rounded-full bg-brand text-white shadow-sm transition hover:bg-brand-deep disabled:bg-surface-hover disabled:text-secondary"
      aria-label="Send"
    >
      <svg width="18" height="18" viewBox="0 0 24 24" fill="none" aria-hidden>
        <path
          d="M12 19V5M5 12l7-7 7 7"
          stroke="currentColor"
          strokeWidth="2.2"
          strokeLinecap="round"
          strokeLinejoin="round"
        />
      </svg>
    </button>
  );

  /** Landing: Meta-style outlined card — textarea + Upload resume + send as one unit. */
  const landingComposer = (
    <form onSubmit={onSubmit} className="mx-auto w-full max-w-xl">
      {error && (
        <p className="mb-2 text-center text-xs text-danger-ink" role="alert">
          {error}
        </p>
      )}
      <div className="rounded-2xl border-[1.5px] border-muted bg-surface px-4 pb-3 pt-3.5 shadow-pop transition-colors focus-within:border-brand focus-within:ring-[3px] focus-within:ring-brand/20">
        <textarea
          ref={textareaRef}
          value={waitingText ?? input}
          onChange={(e) => {
            if (isWaiting) return;
            setInput(e.target.value);
          }}
          onKeyDown={onKeyDown}
          rows={3}
          placeholder="Share what you are looking for…"
          disabled={isWaiting || completing}
          readOnly={isWaiting}
          className="preference-chat-input w-full resize-none border-0 bg-transparent px-1 text-[16px] leading-relaxed text-main placeholder:text-secondary shadow-none outline-none ring-0 focus:border-transparent focus:outline-none focus:ring-0 focus:shadow-none focus-visible:outline-none focus-visible:ring-0"
          aria-label="Describe what you want"
          aria-busy={isWaiting}
        />
        {pendingCV && !isWaiting && (
          <div className="mb-2 flex items-center gap-2 px-1 text-xs text-brand-ink">
            <span className="truncate">{pendingCV.name}</span>
            <button type="button" className="underline" onClick={() => setPendingCV(null)}>
              Remove
            </button>
          </div>
        )}
        <div className="mt-1 flex items-center justify-between gap-3 border-t border-muted pt-2.5">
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
            disabled={isWaiting}
            className="inline-flex items-center gap-1.5 rounded-full border border-info/30 bg-info-soft px-3.5 py-1.5 text-sm font-medium text-brand-ink transition hover:bg-info-soft disabled:opacity-50"
            aria-label="Upload resume"
          >
            <svg width="15" height="15" viewBox="0 0 24 24" fill="none" aria-hidden>
              <path
                d="M21.44 11.05l-8.49 8.49a5.25 5.25 0 01-7.42-7.42l9.19-9.19a3.5 3.5 0 014.95 4.95l-9.2 9.19a1.75 1.75 0 01-2.47-2.47l8.49-8.48"
                stroke="currentColor"
                strokeWidth="1.75"
                strokeLinecap="round"
                strokeLinejoin="round"
              />
            </svg>
            Upload resume
          </button>
          {sendControl}
        </div>
      </div>
    </form>
  );

  /** Thread: fixed to viewport bottom — paperclip + Ask a question + send. */
  const threadComposer = (
    <form
      onSubmit={onSubmit}
      className="mx-auto w-full max-w-2xl px-4 pb-[max(1.25rem,env(safe-area-inset-bottom))] pt-2"
    >
      {error && (
        <p className="mb-2 text-center text-xs text-danger-ink" role="alert">
          {error}
        </p>
      )}
      <div className="flex items-center gap-2 rounded-full border-[1.5px] border-muted bg-surface px-2 py-1.5 shadow-pop transition-colors focus-within:border-brand focus-within:ring-[3px] focus-within:ring-brand/20">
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
          disabled={isWaiting}
          className="flex h-9 w-9 shrink-0 items-center justify-center rounded-full text-secondary transition hover:bg-surface-hover hover:text-brand-ink disabled:opacity-40"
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
          type="text"
          value={waitingText ?? input}
          onChange={(e) => {
            if (isWaiting) return;
            setInput(e.target.value);
          }}
          onKeyDown={(e) => {
            if (e.key === 'Enter') {
              e.preventDefault();
              void runTurn({
                message: input,
                cv_text: pendingCV?.text,
                cv_filename: pendingCV?.name,
              });
            }
          }}
          placeholder={missingPlaceholder(missing, mode)}
          disabled={isWaiting || completing}
          readOnly={isWaiting}
          className="preference-chat-input min-w-0 flex-1 border-0 bg-transparent py-2 text-[16px] text-main placeholder:text-secondary shadow-none outline-none ring-0 focus:border-transparent focus:outline-none focus:ring-0 focus:shadow-none focus-visible:outline-none focus-visible:ring-0"
          aria-label="Describe what you want"
          aria-busy={isWaiting}
        />
        {sendControl}
      </div>
      {pendingCV && !isWaiting && (
        <p className="mt-1.5 text-center text-xs text-brand-ink">
          Ready: {pendingCV.name}{' '}
          <button type="button" className="underline" onClick={() => setPendingCV(null)}>
            Remove
          </button>
        </p>
      )}
      {showCompleteAction && canComplete && onComplete && (
        <div className="mt-3 flex justify-center">
          <button
            type="button"
            onClick={() => void handleComplete()}
            disabled={completing}
            className="w-full max-w-md rounded-full bg-brand px-5 py-3 text-sm font-semibold text-white shadow-sm hover:bg-brand-deep disabled:opacity-50"
          >
            {completing ? 'Saving…' : `${ctaLabel} →`}
          </button>
        </div>
      )}
    </form>
  );

  // ── Landing: centered card with clear input ───────────────────────────
  if (!hasConversation) {
    return (
      <div
        className={`relative flex h-full min-h-[min(100dvh,40rem)] flex-1 flex-col items-center justify-center overflow-y-auto bg-surface-muted/80 px-4 py-8 sm:px-6 sm:py-10 ${className}`}
      >
        <div
          className="pointer-events-none absolute left-1/2 top-[22%] h-72 w-72 -translate-x-1/2 rounded-full bg-gradient-to-b from-info-soft/45 via-info-soft/35 to-transparent blur-3xl"
          aria-hidden
        />
        {/* Framed chat card: top padding for petal, generous bottom padding under chips */}
        <div className="relative mx-auto w-full max-w-2xl rounded-3xl border border-muted/90 bg-surface px-5 pt-12 pb-14 shadow-pop sm:px-10 sm:pt-14 sm:pb-16">
          <div className="flex w-full flex-col items-center pb-2">
            <PetalMark />
            <h2 className="max-w-lg text-center text-[1.65rem] font-semibold tracking-tight text-main sm:text-[1.85rem]">
              {greeting}
            </h2>
            <p className="mt-2 max-w-md text-center text-sm leading-relaxed text-secondary">
              {mode === 'refine'
                ? 'Update role, CV, salary, or countries — then apply.'
                : 'Share what you are looking for and be exact enough to avoid missing great opportunities out there.'}
            </p>

            <div className="mt-8 w-full">{landingComposer}</div>

            <div className="mt-5 mb-2 grid w-full grid-cols-1 gap-2.5 sm:grid-cols-3">
              {starters.map((s) => (
                <button
                  key={s.label}
                  type="button"
                  onClick={() => {
                    setInput(s.text);
                    textareaRef.current?.focus();
                  }}
                  className="flex items-start gap-2.5 rounded-2xl border border-muted bg-surface-muted/80 px-3.5 py-3 text-left text-sm text-secondary transition hover:border-muted hover:bg-surface hover:shadow-sm"
                >
                  <span className="mt-0.5 shrink-0 text-secondary">
                    <ChipIcon kind={s.icon} />
                  </span>
                  <span className="leading-snug">{s.label}</span>
                </button>
              ))}
            </div>
          </div>
        </div>
      </div>
    );
  }

  // ── Active conversation: scrollable thread + composer (page footer remains below)
  return (
    <div
      className={`relative flex min-h-[32rem] flex-1 flex-col bg-surface outline-none ${className}`}
    >
      {/* Minimal header — no box outline */}
      <div className="mx-auto flex w-full max-w-2xl shrink-0 items-center justify-between gap-3 px-4 pb-2 pt-5">
        <div className="flex min-w-0 items-center gap-2">
          <PetalMark size="sm" />
          <button
            type="button"
            onClick={() => setShowDetails((v) => !v)}
            className="truncate text-left text-xs text-secondary hover:text-main"
            aria-expanded={showDetails}
          >
            Matching profile {doneCount}/{REQUIRED_KEYS.length}
            {!ready && missing[0]
              ? ` · need ${FIELD_LABELS[missing[0]] ?? missing[0]}`
              : ready
                ? ' · ready'
                : ''}
            {showDetails ? ' · hide' : ''}
          </button>
        </div>
        {showCompleteAction && canComplete && onComplete && (
          <button
            type="button"
            onClick={() => void handleComplete()}
            disabled={completing}
            className="shrink-0 text-xs font-semibold text-brand-ink hover:text-brand-ink disabled:opacity-50"
          >
            {completing ? 'Saving…' : ctaLabel}
          </button>
        )}
      </div>
      {showDetails && (
        <div className="mx-auto mb-2 w-full max-w-2xl space-y-2 px-4 text-xs">
          <ul className="space-y-1">
            {REQUIRED_KEYS.map((key) => {
              const st = fieldStatus?.[key];
              const ok = st
                ? st.ok
                : !missing.includes(key) && Boolean(valueForRequired(key, fields));
              const value = valueForRequired(key, fields, st);
              return (
                <li key={key} className="flex items-baseline gap-2">
                  <span className={ok ? 'text-success-ink' : 'text-warning-ink'}>
                    {ok ? '✓' : '○'}
                  </span>
                  <span className="text-secondary">{FIELD_LABELS[key] ?? key}</span>
                  {ok && value ? (
                    <span className="truncate text-main">{value}</span>
                  ) : (
                    <span className="text-secondary">{st?.reason || 'needed'}</span>
                  )}
                </li>
              );
            })}
          </ul>
          {placementSummary && (
            <div className="rounded-xl bg-surface-muted px-3 py-2 text-xs leading-relaxed text-secondary">
              <p className="mb-1 font-semibold uppercase tracking-wide text-secondary">
                Placement summary
              </p>
              <p className="line-clamp-6 whitespace-pre-wrap">{placementSummary}</p>
            </div>
          )}
        </div>
      )}

      <div
        className="mx-auto flex w-full max-w-2xl min-h-0 flex-1 flex-col overflow-y-auto bg-surface px-4 pb-4 pt-4"
        role="log"
        aria-live="polite"
        aria-label="Preference conversation"
      >
        <div className="flex flex-col gap-5">
          {messages.map((m, i) => {
            if (m.role === 'user') {
              const text = displayUserContent(m.content);
              const cvName = cvFilenameFromContent(text);
              return (
                <div key={`u-${i}`} className="flex justify-end">
                  {/* Soft rounded rect — not rounded-full (avoids oval pills). */}
                  <div
                    className={`max-w-[min(85%,28rem)] rounded-xl bg-surface-muted px-3.5 py-2 text-sm leading-relaxed text-main ${
                      text.includes('\n') ? 'whitespace-pre-wrap' : ''
                    } ${cvName ? 'font-medium' : ''}`}
                  >
                    {cvName ? (
                      <span className="inline-flex items-center gap-2">
                        <span className="flex h-6 w-6 items-center justify-center rounded-full bg-surface text-secondary">
                          <svg width="13" height="13" viewBox="0 0 24 24" fill="none" aria-hidden>
                            <path
                              d="M14 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V8z"
                              stroke="currentColor"
                              strokeWidth="1.75"
                            />
                            <path d="M14 2v6h6" stroke="currentColor" strokeWidth="1.75" />
                          </svg>
                        </span>
                        {cvName}
                      </span>
                    ) : (
                      text
                    )}
                  </div>
                </div>
              );
            }
            return (
              <div key={`a-${i}`} className="flex justify-start">
                {/* Meta-style: plain dark prose, no bubble */}
                <div className="max-w-[min(100%,36rem)] whitespace-pre-wrap text-sm leading-[1.65] text-main">
                  {m.content}
                </div>
              </div>
            );
          })}
          {sending && (
            <div className="flex items-center gap-2 text-sm text-secondary" aria-live="polite">
              <SendSpinner className="h-5 w-5" />
              <span>Matching…</span>
            </div>
          )}
          <div ref={bottomRef} />
        </div>
      </div>

      {/* Pinned to bottom of the chat shell (not a framed mid-page box) */}
      <div className="shrink-0 bg-surface/95 px-0 pb-4 pt-2 backdrop-blur-sm">{threadComposer}</div>
    </div>
  );
}
