import { STAGE_LABEL, toRpcError } from "./api";

/**
 * A readable name for a candidate. The ATS API only returns profile ids
 * (prof_jane_doe style in dev, opaque ids in production), so fall back to a
 * short reference rather than showing a raw id.
 */
export function candidateName(profileId: string | null | undefined): string {
  const id = (profileId ?? "").replace(/^prof_/, "");
  if (!id) return "Candidate";
  if (/^[a-z]+(_[a-z]+)+$/i.test(id)) {
    return id
      .split("_")
      .map((w) => w.charAt(0).toUpperCase() + w.slice(1))
      .join(" ");
  }
  return `Candidate ${id.slice(-6).toUpperCase()}`;
}

/** The name shown for an application's candidate. */
export function applicantName(a: { profile_id: string; applicant_deleted?: boolean }): string {
  return a.applicant_deleted ? "Applicant deleted their account" : candidateName(a.profile_id);
}

export function stageLabel(stage: string): string {
  return STAGE_LABEL[stage] || stage.charAt(0).toUpperCase() + stage.slice(1);
}

export function sourceLabel(source: string): string {
  // apps/ats models: SourceManual, SourceUpload, SourceStawiMatch, SourceApplyForm, SourceAgent.
  const map: Record<string, string> = {
    manual: "Added by you",
    upload: "Added from a CV upload",
    stawi_match: "Suggested match",
    apply_form: "Applied on the job board",
    agent: "Added by an agent",
  };
  return map[source] || (source ? source.charAt(0).toUpperCase() + source.slice(1) : "");
}

export function when(iso?: string): string {
  if (!iso) return "Time to be confirmed";
  return new Date(iso).toLocaleString(undefined, {
    weekday: "short",
    day: "numeric",
    month: "short",
    hour: "2-digit",
    minute: "2-digit",
  });
}

/**
 * What to tell the person when a call fails, decided by the Connect error
 * code. Validation and state errors carry the server's own reason (minus the
 * "ats: invalid:" style prefix); internal errors never leak details.
 */
export function errorText(e: unknown): string {
  const err = toRpcError(e);
  switch (err.code) {
    case "unavailable":
    case "deadline_exceeded":
    case "canceled":
      return "We could not reach Hire. Check your connection and try again.";
    case "unauthenticated":
      return "Your session has ended. Sign in again.";
    case "permission_denied":
      return "You do not have access to this. Ask your team admin.";
    case "not_found":
      return "That item no longer exists. Refresh to see the latest.";
    case "invalid_argument":
    case "failed_precondition":
    case "already_exists":
    case "aborted":
    case "out_of_range": {
      const reason = serverReason(err.message);
      return reason || "That change was not accepted. Check the details and try again.";
    }
    case "resource_exhausted":
      return "Too many requests just now. Wait a moment and try again.";
    default:
      return "Something went wrong. Try again in a moment.";
  }
}

/** "ats: invalid: title required" -> "Title required." */
export function serverReason(message: string): string {
  const parts = message.split(/:\s*/).filter(Boolean);
  const tail = parts.filter((p) => !/^(ats|invalid|conflict|forbidden|not found)$/i.test(p.trim())).join(": ");
  const text = tail.trim().slice(0, 200);
  if (!text) return "";
  const sentence = text.charAt(0).toUpperCase() + text.slice(1);
  return /[.!?]$/.test(sentence) ? sentence : `${sentence}.`;
}
