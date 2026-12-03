import { useEffect, useState } from "react";
import { BRAND } from "@design/brand";
import { ensureAuthReady, type AuthMode } from "./auth";
import { useRoute } from "./router";
import { HireHeader, Shell } from "./components/Shell";
import { ErrorState, ToastProvider } from "./components/ui";
import { Landing } from "./pages/Landing";
import { Today } from "./pages/Today";
import { Jobs } from "./pages/Jobs";
import { Pipeline } from "./pages/Pipeline";
import { MyInterviews } from "./pages/MyInterviews";
import { Settings } from "./pages/Settings";
import { CreateWorkspace } from "./pages/CreateWorkspace";
import { InviteAccept } from "./pages/InviteAccept";
import { WorkspaceProvider, useWorkspace } from "./workspace";
import { WorkspaceSwitcher } from "./components/WorkspaceSwitcher";
import { PostsNote } from "./components/PostsNote";
import { isPersonal } from "./api";

type Session = { ready: false } | { ready: true; mode: AuthMode; signedIn: boolean };

export function App() {
  const [session, setSession] = useState<Session>({ ready: false });
  const route = useRoute();

  useEffect(() => {
    void ensureAuthReady().then((a) => setSession({ ready: true, mode: a.mode, signedIn: a.signedIn }));
  }, []);

  useEffect(() => {
    document.title = BRAND.hireName;
  }, []);

  if (!session.ready) {
    return (
      <div className="min-h-dvh">
        <HireHeader />
        <main id="main-content" className="container-page pt-10" aria-busy="true">
          <p className="sr-only" role="status">
            Loading {BRAND.hireName}
          </p>
          <div className="skeleton h-8 w-48" />
          <div className="skeleton mt-6 h-24 w-full max-w-2xl" />
        </main>
      </div>
    );
  }

  if (!session.signedIn) {
    return <Landing available={session.mode === "oidc"} invite={route.invite} inviteToken={route.inviteToken} />;
  }

  return (
    <ToastProvider>
      <WorkspaceProvider>
        <Workspaced
          route={route}
          onSignedOut={() => setSession({ ready: true, mode: session.mode, signedIn: false })}
        />
      </WorkspaceProvider>
    </ToastProvider>
  );
}

/** Signed in: accept an invite, create the first workspace, or work in one. */
function Workspaced({ route, onSignedOut }: { route: ReturnType<typeof useRoute>; onSignedOut: () => void }) {
  const { state, reload } = useWorkspace();
  if (route.invite) {
    return <InviteAccept token={route.inviteToken} />;
  }
  if (route.section === "interviews") {
    // The candidate's own page: no company workspace needed.
    return (
      <div className="min-h-dvh">
        <HireHeader />
        <main id="main-content" className="container-page max-w-2xl pb-16 pt-6">
          <MyInterviews />
        </main>
      </div>
    );
  }
  if (state.status === "loading") {
    return (
      <div className="min-h-dvh">
        <HireHeader />
        <main id="main-content" className="container-page pt-10" aria-busy="true">
          <div className="skeleton h-8 w-48" />
        </main>
      </div>
    );
  }
  if (state.status === "error") {
    return (
      <div className="min-h-dvh">
        <HireHeader />
        <main id="main-content" className="container-page pt-10">
          <ErrorState message={state.message} onRetry={() => void reload()} />
        </main>
      </div>
    );
  }
  if (!state.current) return <CreateWorkspace />;
  // Keyed by workspace: switching reloads every page's data for the new one.
  return (
    <Shell section={route.section} headerExtra={<WorkspaceSwitcher />} key={state.current.id}>
      {isPersonal(state.current) && <PostsNote />}
      {route.section === "today" && <Today />}
      {route.section === "jobs" && <Jobs />}
      {route.section === "pipeline" && <Pipeline jobId={route.jobId} />}
      {route.section === "settings" && <Settings onSignedOut={onSignedOut} />}
    </Shell>
  );
}
