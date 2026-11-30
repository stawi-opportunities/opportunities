import { useEffect, useState } from "react";
import { BRAND } from "@design/brand";
import { HireHeader } from "../components/Shell";
import { login } from "../auth";
import { captureInviteToken, clearInviteToken } from "../invite-token";

const POINTS = [
  ["Post a job in two minutes", `Title, place and what the work is. Share it on ${BRAND.name} job search with one tap.`],
  ["See who fits first", "Suggested candidates are ranked against your job, with a short summary of each."],
  ["Book interviews without email ping-pong", "Set your hours once; candidates pick a free slot and get a calendar invite."],
] as const;

/** Signed-out: what Hire is, in one screen, and one way in. */
export function Landing({
  available,
  invite = false,
  inviteToken = "",
}: {
  available: boolean;
  invite?: boolean;
  inviteToken?: string;
}) {
  // Signed out on an invite link: move the token off the URL before
  // anything else (sign-in returns to the token-free /ats/invite).
  // Leaving the signed-out page drops the stored token. A sign-in
  // redirect unloads the page without unmounting, so the token survives
  // the round trip; an in-page sign-in hands it on through the route.
  // (Stored in the effect, so a remount stores it again.)
  useEffect(() => {
    if (invite) captureInviteToken(inviteToken);
    return () => clearInviteToken();
  }, [invite, inviteToken]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const signIn = async () => {
    setBusy(true);
    setError("");
    try {
      await login();
    } catch {
      setError("We could not start sign-in. Check your connection and try again.");
      setBusy(false);
    }
  };
  return (
    <div className="min-h-dvh">
      <HireHeader />
      <main id="main-content" className="pb-16">
        <section className="block-inset block-brand mt-4">
          <div className="container-page grid gap-10 py-12 sm:py-20 lg:grid-cols-[1.2fr_1fr] lg:items-center">
            <div>
              <span className="inline-flex rounded-full bg-brand-deep px-3 py-1 text-sm font-semibold text-white">For employers · free while in beta</span>
              <h1 className="mt-5 text-5xl text-white">
                {invite ? (
                  "You have been invited to hire with your team."
                ) : (
                  <>
                    <span className="tone-light tone-mint">Hire from people</span> already looking.
                  </>
                )}
              </h1>
              <p className="mt-5 max-w-xl text-lg text-white">
                {BRAND.hireName} is the simple hiring desk behind {BRAND.name}: post a job, see the best-fit candidates and book
                interviews, all in one place.
              </p>
              <div className="mt-8 flex flex-wrap items-center gap-3">
                {available ? (
                  <button type="button" className="btn-light btn-lg" onClick={() => void signIn()} disabled={busy} aria-busy={busy || undefined}>
                    {busy ? "Opening sign-in…" : invite ? "Sign in to accept the invite" : "Sign in to start hiring"}
                  </button>
                ) : (
                  <p className="rounded-xl bg-white/15 px-4 py-3 font-semibold text-white">
                    Sign-in is not available right now. Please try again later.
                  </p>
                )}
                <a href="/" className="btn-outline-light btn-lg">
                  I am looking for a job
                </a>
              </div>
              {error && (
                <p role="alert" className="mt-4 rounded-lg bg-white px-4 py-3 font-semibold text-danger-ink">
                  {error}
                </p>
              )}
            </div>
            <ol className="grid gap-3">
              {POINTS.map(([title, body], i) => (
                <li key={title} className="flex gap-4 rounded-xl bg-brand-deep p-5">
                  <span className="grid h-9 w-9 shrink-0 place-items-center rounded-full bg-white font-bold text-brand-ink">{i + 1}</span>
                  <div>
                    <h2 className="text-lg text-white">{title}</h2>
                    <p className="mt-1 text-white">{body}</p>
                  </div>
                </li>
              ))}
            </ol>
          </div>
        </section>
        <p className="container-page mt-8 text-sm text-secondary">
          Use the same account you use on {BRAND.name}. Questions? <a href={`mailto:${BRAND.supportEmail}`} className="link">{BRAND.supportEmail}</a>
        </p>
      </main>
    </div>
  );
}
