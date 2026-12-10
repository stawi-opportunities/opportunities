import type { AuthRuntime } from "@stawi/auth-runtime";

// The admin api answers 403 only from its gate (apps/api/cmd/admin_gate.go):
// the account is signed in but may not use the admin surface (not an owner
// or admin of the operator tenancy, or no crawl-operator permission). The
// console's own role check cannot see the tenancy or Keto parts, so a 403
// from any admin call switches the whole console to the no-access page
// instead of leaving each page with a broken panel.

type Listener = () => void;

const listeners = new Set<Listener>();
let denied = false;

const forbidden = /^API 403\b/;

/** Records a failed admin call; a 403 marks the console as access denied. */
export function noteAdminError(e: unknown): void {
  const msg = e instanceof Error ? e.message : String(e);
  // The runtime's AuthError carries code API_FORBIDDEN; the message check
  // covers an error that lost the code.
  const code = (e as { code?: unknown } | null)?.code;
  if (denied || (code !== "API_FORBIDDEN" && !forbidden.test(msg))) return;
  denied = true;
  for (const fn of [...listeners]) fn();
}

/** Whether an admin call has been refused with 403 on this page load. */
export function isAccessDenied(): boolean {
  return denied;
}

/** Calls fn once the first 403 arrives (at once if it already has). */
export function onAccessDenied(fn: Listener): () => void {
  listeners.add(fn);
  if (denied) fn();
  return () => {
    listeners.delete(fn);
  };
}

/** Test hook: forget a recorded 403. */
export function resetAccessDenied(): void {
  denied = false;
}

/**
 * Wraps the runtime's fetch and upload so every admin call reports a 403,
 * whichever page made it. Errors still reach the caller unchanged.
 */
export function guardAdminRuntime(rt: AuthRuntime): AuthRuntime {
  const fetch = rt.fetch.bind(rt);
  const upload = rt.upload.bind(rt);
  rt.fetch = ((path, init) =>
    fetch(path, init).catch((e: unknown) => {
      noteAdminError(e);
      throw e;
    })) as AuthRuntime["fetch"];
  rt.upload = ((path, file) =>
    upload(path, file).catch((e: unknown) => {
      noteAdminError(e);
      throw e;
    })) as AuthRuntime["upload"];
  return rt;
}
