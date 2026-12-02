import { useEffect, useState } from "react";
import { BRAND } from "@design/brand";
import { api, toRpcError } from "../api";
import { errorText } from "../format";
import { navigate } from "../router";
import { HireHeader } from "../components/Shell";
import { useWorkspace } from "../workspace";
import { captureInviteToken, clearInviteToken } from "../invite-token";

/** /ats/invite?token=…: join a company workspace (the person is signed in). */
export function InviteAccept({ token: fromUrl }: { token: string }) {
  const { reload } = useWorkspace();
  // The token is a credential: keep it in memory, take it out of the
  // address bar and history at once, and never send it on as a Referer.
  const [token] = useState(() => captureInviteToken(fromUrl));
  useEffect(() => {
    const meta = document.createElement("meta");
    meta.name = "referrer";
    meta.content = "no-referrer";
    document.head.appendChild(meta);
    return () => {
      meta.remove();
      // Leaving the invite page (accepted or abandoned) drops the token.
      clearInviteToken();
    };
  }, []);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState(token ? "" : "This invite link is incomplete. Ask for a new invite.");

  const accept = async () => {
    setBusy(true);
    setError("");
    try {
      const ws = await api.acceptInvite(token);
      clearInviteToken();
      await reload(ws.id);
      navigate("today", "", true);
    } catch (e) {
      const re = toRpcError(e);
      if (re.code === "not_found") clearInviteToken();
      setError(
        re.code === "not_found"
          ? "This invite link is no longer valid: it was already used, revoked or has expired. Ask for a new invite."
          : re.code === "permission_denied"
            ? "This invite was sent to another email address. Sign in with the email the invite was sent to, then open the link again."
            : errorText(e),
      );
      setBusy(false);
    }
  };

  return (
    <div className="min-h-dvh">
      <HireHeader />
      <main id="main-content" className="container-page max-w-xl pb-16 pt-8 sm:pt-14">
        <h1 className="text-3xl">Join your team on {BRAND.hireName}</h1>
        <p className="mt-3 text-secondary">You were invited to a company workspace. Accept to see its jobs and candidates.</p>
        {error && (
          <p role="alert" className="callout-danger mt-5 font-semibold">
            {error}
          </p>
        )}
        {token && (
          <button type="button" className="btn-primary mt-6 w-full sm:w-auto" onClick={() => void accept()} disabled={busy} aria-busy={busy || undefined}>
            {busy ? "Joining…" : "Accept invitation"}
          </button>
        )}
      </main>
    </div>
  );
}
