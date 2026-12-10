import { useEffect, useState, type ReactNode } from "react";
import { authRuntime, getRoles } from "@/api/admin-client";
import { isAccessDenied, onAccessDenied } from "@/api/access-denied";
import { Button, LoadingSkeleton } from "@/components/ui";
import { BRAND } from "@design/brand";
import { AccessContext, accessFromRoles, type AdminAccess } from "@/components/access";

export function AppGate({ children }: { children: ReactNode }) {
  const [state, setState] = useState<
    "checking" | "ok" | "denied" | "refused" | "signed-out" | "error"
  >("checking");
  const [attempt, setAttempt] = useState(0);
  const [access, setAccess] = useState<AdminAccess>("admin");
  const [signInError, setSignInError] = useState("");

  useEffect(() => {
    let cancelled = false;
    getRoles()
      .then((roles) => {
        // A 403 already seen is final: the role check must not reopen it.
        if (cancelled || isAccessDenied()) return;
        // Owners and admins get the whole admin; moderators get Posts to
        // review only (the api enforces the same split).
        const granted = accessFromRoles(roles);
        if (granted) setAccess(granted);
        setState(granted ? "ok" : "denied");
      })
      .catch(() => {
        if (cancelled || isAccessDenied()) return;
        // Signed in but the role check failed (network/5xx): offer a retry.
        // No session (or it expired): offer sign-in rather than "denied".
        setState(
          authRuntime().getState() === "authenticated" ? "error" : "signed-out",
        );
      });
    return () => {
      cancelled = true;
    };
  }, [attempt]);

  // The role check passes for any owner or admin, but the api also needs the
  // Stawi CV operator tenancy and the crawl-operator permission. Its 403 is
  // final for this page load: show the no-access page, not broken panels.
  useEffect(() => onAccessDenied(() => setState("refused")), []);

  if (state === "checking")
    return (
      <div className="mx-auto max-w-md p-8">
        <LoadingSkeleton type="card" />
      </div>
    );
  if (state === "ok") return <AccessContext.Provider value={access}>{children}</AccessContext.Provider>;

  return (
    <main id="main-content" className="grid min-h-screen place-items-center bg-surface-muted p-4">
      <div className="w-full max-w-md rounded-xl bg-surface p-8 text-center shadow-pop">
        <img src={BRAND.markSvg} alt="" width={40} height={40} className="mx-auto h-10 w-10" />
        {state === "error" && (
          <>
            <h1 className="mt-4 text-2xl">Could not check your admin access</h1>
            <p className="mt-2 text-secondary">The role check failed. Check your connection and try again.</p>
            <Button
              className="mt-6"
              onClick={() => {
                setState("checking");
                setAttempt((n) => n + 1);
              }}
            >
              Try again
            </Button>
          </>
        )}
        {state === "signed-out" && (
          <>
            <h1 className="mt-4 text-2xl">Sign in to {BRAND.adminName}</h1>
            <p className="mt-2 text-secondary">Admin tools need a signed-in owner, admin or moderator of the Stawi CV partition.</p>
            <Button
              className="mt-6"
              onClick={() => {
                setSignInError("");
                authRuntime()
                  .ensureAuthenticated()
                  .catch((e: unknown) =>
                    setSignInError(e instanceof Error && e.message ? e.message : "Could not start sign-in."),
                  );
              }}
            >
              Sign in
            </Button>
            {signInError && (
              <p role="alert" className="mt-4 text-sm font-medium text-danger-ink">
                {signInError}
              </p>
            )}
          </>
        )}
        {(state === "denied" || state === "refused") && (
          <>
            <h1 className="mt-4 text-2xl">You don&apos;t have access to this admin area</h1>
            <p className="mt-2 text-secondary">
              {state === "denied"
                ? "This account is not an admin or moderator of the Stawi CV partition."
                : "This account is signed in, but it is not an operator of the Stawi CV admin."}{" "}
              Ask an owner of the Stawi CV partition to give you access.
            </p>
            <Button
              variant="outline"
              className="mt-6"
              onClick={() => {
                void authRuntime()
                  .logout({ redirectToIdP: true })
                  .catch(() => undefined);
              }}
            >
              Sign out
            </Button>
          </>
        )}
        <p className="mt-6 text-sm">
          <a href="/" className="link">
            Back to {BRAND.name}
          </a>
        </p>
      </div>
    </main>
  );
}
