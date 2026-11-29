import { useEffect, useState, type ReactNode } from "react";
import { authRuntime, getRoles } from "@/api/admin-client";
import { Button, LoadingSkeleton } from "@/components/ui";

export function AppGate({ children }: { children: ReactNode }) {
  const [state, setState] = useState<
    "checking" | "ok" | "denied" | "signed-out" | "error"
  >("checking");
  const [attempt, setAttempt] = useState(0);
  const [signInError, setSignInError] = useState("");

  useEffect(() => {
    let cancelled = false;
    getRoles()
      .then((roles) => {
        if (cancelled) return;
        setState(roles.includes("admin") ? "ok" : "denied");
      })
      .catch(() => {
        if (cancelled) return;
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

  if (state === "checking") return <LoadingSkeleton type="card" />;
  if (state === "error")
    return (
      <main style={{ padding: "2rem", textAlign: "center" }}>
        <h1>Could not check your admin access</h1>
        <p>The role check failed. Check your connection and try again.</p>
        <Button
          onClick={() => {
            setState("checking");
            setAttempt((n) => n + 1);
          }}
        >
          Try again
        </Button>
      </main>
    );
  if (state === "signed-out")
    return (
      <main style={{ padding: "2rem", textAlign: "center" }}>
        <h1>Sign in to Stawi Admin</h1>
        <p>Admin tools need a signed-in account with the admin role.</p>
        <Button
          onClick={() => {
            setSignInError("");
            authRuntime()
              .ensureAuthenticated()
              .catch((e: unknown) =>
                setSignInError(
                  e instanceof Error && e.message
                    ? e.message
                    : "Could not start sign-in.",
                ),
              );
          }}
        >
          Sign in
        </Button>
        {signInError && (
          <p role="alert" style={{ color: "#991b1b", marginTop: "1rem" }}>
            {signInError}
          </p>
        )}
      </main>
    );
  if (state === "denied")
    return (
      <main style={{ padding: "2rem", textAlign: "center" }}>
        <h1>Access denied</h1>
        <p>You do not have admin permissions.</p>
        <p>
          <a href="/">Back to Stawi Jobs</a>
        </p>
      </main>
    );
  return <>{children}</>;
}
