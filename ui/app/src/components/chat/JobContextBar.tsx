/**
 * Shows which listing the assistant will talk about, above the composer, with
 * one-tap questions about it. The listing is page context only: nothing here
 * enters the chat history until the seeker sends a message.
 */

import type { ChatJobRef } from './opportunityChatStorage';

export const JOB_CHAT_ACTIONS = [
  { label: 'Am I a fit?', message: 'Am I a fit for this role?' },
  { label: 'Help me apply', message: 'Help me apply for this role.' },
] as const;

type Props = {
  job: ChatJobRef;
  disabled?: boolean;
  onAction: (message: string) => void;
};

export function JobContextBar({ job, disabled, onAction }: Props) {
  return (
    <div className="mb-2 space-y-2" data-testid="job-context-bar">
      <p className="truncate text-xs text-secondary">
        <span>Asking about </span>
        <span className="font-semibold text-main">{job.title}</span>
        {job.company ? <span> · {job.company}</span> : null}
      </p>
      <div className="flex flex-wrap gap-1.5">
        {JOB_CHAT_ACTIONS.map((a) => (
          <button
            key={a.label}
            type="button"
            disabled={disabled}
            onClick={() => onAction(a.message)}
            className="inline-flex min-h-[40px] items-center rounded-full border border-info/30 bg-info-soft px-3 py-1.5 text-xs font-medium text-brand-ink transition hover:border-brand disabled:opacity-50"
          >
            {a.label}
          </button>
        ))}
      </div>
    </div>
  );
}

/** Marks the user turn where the conversation moved to a job. */
export function JobRefLabel({ job }: { job: ChatJobRef }) {
  return (
    <p
      className="mb-1 max-w-[90%] truncate text-right text-xs text-secondary"
      data-testid="chat-job-ref"
    >
      About <span className="font-medium text-main">{job.title}</span>
      {job.company ? ` · ${job.company}` : ''}
    </p>
  );
}
